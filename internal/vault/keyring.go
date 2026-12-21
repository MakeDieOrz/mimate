package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const AlgorithmAES256GCM = "AES-256-GCM"

var (
	ErrNoKeys         = errors.New("vault: no encryption keys configured")
	ErrKeyNotFound    = errors.New("vault: key id not found in keyring")
	ErrInvalidKeySpec = errors.New("vault: invalid key specification")
	ErrInvalidKeySize = errors.New("vault: AES-256 key must be exactly 32 bytes")
	ErrUnsupportedAlg = errors.New("vault: unsupported encryption algorithm")
	ErrDecryptFailed  = errors.New("vault: decryption or authentication failed")
)

// Envelope stores ciphertext alongside the key metadata required for rotation.
type Envelope struct {
	KeyID      string `json:"key_id"`
	Alg        string `json:"alg"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

// KeyRing manages one active encryption key and any number of historical keys
// for seamless decryption and rotation.
type KeyRing struct {
	currentID string
	keys      map[string][]byte
}

// ParseKeyRing parses one or more "key_id:base64key" entries separated by
// commas or newlines. The first entry becomes the active encryption key.
// Blank lines and lines starting with '#' are ignored.
func ParseKeyRing(spec string) (*KeyRing, error) {
	keys := make(map[string][]byte)
	var currentID string

	raw := strings.NewReplacer("\r\n", "\n", ",", "\n").Replace(spec)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		id, b64, ok := strings.Cut(line, ":")
		if !ok {
			return nil, ErrInvalidKeySpec
		}
		id = strings.TrimSpace(id)
		b64 = strings.TrimSpace(b64)
		if id == "" || b64 == "" {
			return nil, ErrInvalidKeySpec
		}
		if _, dup := keys[id]; dup {
			return nil, fmt.Errorf("%w: duplicate key id %q", ErrInvalidKeySpec, id)
		}
		keyBytes, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, fmt.Errorf("%w: base64 decode failed for %q", ErrInvalidKeySpec, id)
		}
		if len(keyBytes) != 32 {
			return nil, fmt.Errorf("%w: key %q got %d bytes", ErrInvalidKeySize, id, len(keyBytes))
		}
		keys[id] = keyBytes
		if currentID == "" {
			currentID = id
		}
	}

	if len(keys) == 0 {
		return nil, ErrNoKeys
	}
	return &KeyRing{currentID: currentID, keys: keys}, nil
}

// LoadKeyRingFromFile loads keyring specifications from a secret file
// (e.g. a Docker secret mounted at /run/secrets/mimate_master_key).
func LoadKeyRingFromFile(path string) (*KeyRing, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("vault: read key file: %w", err)
	}
	return ParseKeyRing(string(data))
}

// LoadKeyRingFromEnv checks fileEnv first (e.g. MIMATE_MASTER_KEY_FILE) and
// falls back to valueEnv (e.g. MIMATE_MASTER_KEY).
func LoadKeyRingFromEnv(fileEnv, valueEnv string) (*KeyRing, error) {
	if fileEnv != "" {
		if path := strings.TrimSpace(os.Getenv(fileEnv)); path != "" {
			return LoadKeyRingFromFile(path)
		}
	}
	if valueEnv != "" {
		if val := strings.TrimSpace(os.Getenv(valueEnv)); val != "" {
			return ParseKeyRing(val)
		}
	}
	return nil, ErrNoKeys
}

// CurrentKeyID returns the active key ID used for new encryptions.
func (kr *KeyRing) CurrentKeyID() string {
	return kr.currentID
}

// Encrypt seals plaintext using the active key and binds it to aad using AES-256-GCM.
func (kr *KeyRing) Encrypt(plaintext, aad []byte) (Envelope, error) {
	key, ok := kr.keys[kr.currentID]
	if !ok {
		return Envelope{}, ErrKeyNotFound
	}
	aead, err := newGCM(key)
	if err != nil {
		return Envelope{}, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return Envelope{}, fmt.Errorf("vault: generate nonce: %w", err)
	}
	ct := aead.Seal(nil, nonce, plaintext, aad)
	return Envelope{
		KeyID:      kr.currentID,
		Alg:        AlgorithmAES256GCM,
		Nonce:      nonce,
		Ciphertext: ct,
	}, nil
}

// Decrypt opens an Envelope using its embedded KeyID and verifies aad.
func (kr *KeyRing) Decrypt(env Envelope, aad []byte) ([]byte, error) {
	if env.Alg != AlgorithmAES256GCM {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedAlg, env.Alg)
	}
	key, ok := kr.keys[env.KeyID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrKeyNotFound, env.KeyID)
	}
	aead, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(env.Nonce) != aead.NonceSize() {
		return nil, ErrDecryptFailed
	}
	plain, err := aead.Open(nil, env.Nonce, env.Ciphertext, aad)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	return plain, nil
}

// Rotate re-encrypts env under the active key if it was encrypted with an older key.
// It returns (updatedEnvelope, rotated, err).
func (kr *KeyRing) Rotate(env Envelope, aad []byte) (Envelope, bool, error) {
	if env.KeyID == kr.currentID && env.Alg == AlgorithmAES256GCM {
		return env, false, nil
	}
	plain, err := kr.Decrypt(env, aad)
	if err != nil {
		return Envelope{}, false, err
	}
	defer zeroBytes(plain)

	updated, err := kr.Encrypt(plain, aad)
	if err != nil {
		return Envelope{}, false, err
	}
	return updated, true, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
