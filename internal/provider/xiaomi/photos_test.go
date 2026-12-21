package xiaomi

import (
	"bytes"
	"context"
	"crypto/aes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mimate/mimate/internal/provider"
)

func encryptAES256ECBForTest(plain []byte, key string) []byte {
	pad := aes.BlockSize - (len(plain) % aes.BlockSize)
	buf := make([]byte, len(plain)+pad)
	copy(buf, plain)
	for i := len(plain); i < len(buf); i++ {
		buf[i] = byte(pad)
	}
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		panic(err)
	}
	out := make([]byte, len(buf))
	for off := 0; off < len(buf); off += aes.BlockSize {
		block.Encrypt(out[off:off+aes.BlockSize], buf[off:off+aes.BlockSize])
	}
	return out
}

func TestDecryptParkingPhotoAES256ECB(t *testing.T) {
	key := "0123456789abcdef0123456789abcdef"
	jpegSample := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xff, 0xd9}
	enc := encryptAES256ECBForTest(jpegSample, key)

	got, err := DecryptParkingPhotoAES256ECB(enc, key)
	if err != nil {
		t.Fatalf("unexpected decrypt error: %v", err)
	}
	if !bytes.Equal(got, jpegSample) {
		t.Fatalf("round-trip mismatch: got %x want %x", got, jpegSample)
	}
	if _, err := DecryptParkingPhotoAES256ECB(enc, "short"); err == nil {
		t.Fatal("expected error for invalid key length")
	}
	tampered := append([]byte(nil), enc...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := DecryptParkingPhotoAES256ECB(tampered, key); err == nil {
		t.Fatal("expected error for corrupt PKCS#7 padding")
	}
}

func TestFetchAndDownloadParkingPhotos(t *testing.T) {
	key := "abcdef0123456789abcdef0123456789"
	jpegSample := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xff, 0xd9}
	enc := encryptAES256ECBForTest(jpegSample, key)
	origHash := sha256Hex(jpegSample)
	encHash := sha256Hex(enc)

	fdsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(enc)
	}))
	defer fdsSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != EndpointPictureQuery {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code": 200,
			"data": map[string]interface{}{
				"pictures": []map[string]interface{}{
					{
						"pictureType":         "OVERHEAD",
						"objectName":          "test_0.jpg",
						"secretKey":           key,
						"downloadUri":         fdsSrv.URL + "/pic.jpg",
						"timestamp":           1700000000000,
						"pictureStitchStatus": 1,
						"originFileSize":      len(jpegSample),
						"originHash":          origHash,
						"encryptedFileSize":   len(enc),
						"encryptedHash":       encHash,
					},
				},
			},
		})
	}))
	defer apiSrv.Close()

	c := NewClient(WithBaseURLs(apiSrv.URL, apiSrv.URL), WithFDSTestURL(fdsSrv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "cu", MobileID: "mob-1"}

	photos, err := c.FetchParkingPhotos(context.Background(), sess, "VID1")
	if err != nil || len(photos) != 1 {
		t.Fatalf("FetchParkingPhotos failed: %+v err=%v", photos, err)
	}
	// SecretKey must NEVER be serialized to JSON.
	rawJSON, _ := json.Marshal(photos[0])
	if strings.Contains(string(rawJSON), key) || strings.Contains(string(rawJSON), "secretKey") {
		t.Fatalf("SecretKey leaked in JSON: %s", string(rawJSON))
	}

	got, err := c.DownloadAndDecryptParkingPhoto(context.Background(), photos[0])
	if err != nil {
		t.Fatalf("DownloadAndDecryptParkingPhoto failed: %v", err)
	}
	if !bytes.Equal(got, jpegSample) {
		t.Fatalf("decrypted photo mismatch")
	}

	// Tampered encrypted hash must fail.
	bad := photos[0]
	bad.EncryptedHash = strings.Repeat("0", 64)
	if _, err := c.DownloadAndDecryptParkingPhoto(context.Background(), bad); err == nil {
		t.Fatal("expected hash mismatch error")
	}

	// Untrusted host must be rejected.
	untrusted := photos[0]
	untrusted.DownloadURI = "https://evil.example.com/pic.jpg"
	if _, err := c.DownloadAndDecryptParkingPhoto(context.Background(), untrusted); !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("expected ErrUntrustedHost, got %v", err)
	}
}
