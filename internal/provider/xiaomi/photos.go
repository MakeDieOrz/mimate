package xiaomi

import (
	"context"
	"crypto/aes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mimate/mimate/internal/provider"
)

const maxParkingPhotoBytes = 20 << 20 // 20 MiB

// FetchParkingPhotos returns metadata and ephemeral download parameters for the
// 5 cloud-cached surround-view parking photos (OVERHEAD, FRONT, REAR, LEFT, RIGHT).
// Pure cloud read; does not wake the vehicle.
func (c *Client) FetchParkingPhotos(ctx context.Context, sess provider.ServiceSession, vid string) ([]provider.ParkingPhoto, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["vid"] = vid
	body["pictureTask"] = "ALL"

	var env struct {
		Code int `json:"code"`
		Data struct {
			Pictures []struct {
				PictureType         string      `json:"pictureType"`
				ObjectName          string      `json:"objectName"`
				SecretKey           string      `json:"secretKey"`
				DownloadURI         string      `json:"downloadUri"`
				Timestamp           interface{} `json:"timestamp"`
				PictureStitchStatus int         `json:"pictureStitchStatus"`
				OriginFileSize      int64       `json:"originFileSize"`
				OriginHash          string      `json:"originHash"`
				EncryptedFileSize   int64       `json:"encryptedFileSize"`
				EncryptedHash       string      `json:"encryptedHash"`
			} `json:"pictures"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointPictureQuery, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointPictureQuery, env.Code); err != nil {
		return nil, err
	}

	out := make([]provider.ParkingPhoto, 0, len(env.Data.Pictures))
	for _, p := range env.Data.Pictures {
		out = append(out, provider.ParkingPhoto{
			PictureType:       p.PictureType,
			ObjectName:        p.ObjectName,
			DownloadURI:       p.DownloadURI,
			SecretKey:         p.SecretKey,
			Timestamp:         parseXiaomiTime(p.Timestamp),
			StitchStatus:      p.PictureStitchStatus,
			OriginFileSize:    p.OriginFileSize,
			OriginHash:        p.OriginHash,
			EncryptedFileSize: p.EncryptedFileSize,
			EncryptedHash:     p.EncryptedHash,
		})
	}
	return out, nil
}

// DownloadAndDecryptParkingPhoto downloads an encrypted parking photo from the
// strictly allowlisted *.fds.api.xiaomi.com host, verifies encrypted/origin
// sizes and SHA-256 hashes, decrypts AES-256-ECB + PKCS#7, and verifies JPEG magic.
func (c *Client) DownloadAndDecryptParkingPhoto(ctx context.Context, photo provider.ParkingPhoto) ([]byte, error) {
	u, err := c.validateFDSURL(photo.DownloadURI)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("xiaomi: download parking photo failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: parking photo HTTP %d", ErrInvalidResponse, resp.StatusCode)
	}

	enc, err := io.ReadAll(io.LimitReader(resp.Body, maxParkingPhotoBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read parking photo body", ErrInvalidResponse)
	}
	if len(enc) > maxParkingPhotoBytes {
		return nil, fmt.Errorf("%w: parking photo exceeds size limit", ErrInvalidResponse)
	}
	if photo.EncryptedFileSize > 0 && int64(len(enc)) != photo.EncryptedFileSize {
		return nil, fmt.Errorf("%w: encrypted photo size mismatch", ErrInvalidResponse)
	}
	if photo.EncryptedHash != "" && !strings.EqualFold(sha256Hex(enc), photo.EncryptedHash) {
		return nil, fmt.Errorf("%w: encrypted photo hash mismatch", ErrInvalidResponse)
	}

	plain, err := DecryptParkingPhotoAES256ECB(enc, photo.SecretKey)
	if err != nil {
		return nil, err
	}
	if photo.OriginFileSize > 0 && int64(len(plain)) != photo.OriginFileSize {
		return nil, fmt.Errorf("%w: decrypted photo size mismatch", ErrInvalidResponse)
	}
	if photo.OriginHash != "" && !strings.EqualFold(sha256Hex(plain), photo.OriginHash) {
		return nil, fmt.Errorf("%w: decrypted photo hash mismatch", ErrInvalidResponse)
	}
	if len(plain) < 3 || plain[0] != 0xff || plain[1] != 0xd8 || plain[2] != 0xff {
		return nil, fmt.Errorf("%w: decrypted photo is not a valid JPEG", ErrInvalidResponse)
	}
	return plain, nil
}

// DecryptParkingPhotoAES256ECB decrypts a Xiaomi parking photo encrypted with
// AES-256-ECB and PKCS#7 padding using the 32-byte ASCII secretKey.
func DecryptParkingPhotoAES256ECB(ciphertext []byte, secretKey string) ([]byte, error) {
	if len(secretKey) != 32 {
		return nil, fmt.Errorf("%w: invalid parking photo key length %d", ErrInvalidInput, len(secretKey))
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("%w: invalid parking photo ciphertext length %d", ErrInvalidResponse, len(ciphertext))
	}
	block, err := aes.NewCipher([]byte(secretKey))
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	for off := 0; off < len(ciphertext); off += aes.BlockSize {
		block.Decrypt(plain[off:off+aes.BlockSize], ciphertext[off:off+aes.BlockSize])
	}
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(plain) {
		return nil, fmt.Errorf("%w: invalid PKCS#7 padding", ErrInvalidResponse)
	}
	for i := len(plain) - pad; i < len(plain); i++ {
		if plain[i] != byte(pad) {
			return nil, fmt.Errorf("%w: corrupt PKCS#7 padding", ErrInvalidResponse)
		}
	}
	return plain[:len(plain)-pad], nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
