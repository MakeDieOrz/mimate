package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func genKeyB64(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestKeyRingEncryptDecryptAndAAD(t *testing.T) {
	k1 := genKeyB64(t)
	kr, err := ParseKeyRing("k1:" + k1)
	if err != nil {
		t.Fatalf("ParseKeyRing: %v", err)
	}
	secret := []byte("super-secret-pass-token")
	aad := []byte("account:1:pass_token")

	env, err := kr.Encrypt(secret, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if env.KeyID != "k1" || env.Alg != AlgorithmAES256GCM {
		t.Fatalf("unexpected envelope metadata: %+v", env)
	}

	got, err := kr.Decrypt(env, aad)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, secret) {
		t.Fatalf("got %q want %q", got, secret)
	}

	// Wrong AAD must fail authentication.
	if _, err := kr.Decrypt(env, []byte("account:2:pass_token")); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for wrong AAD, got %v", err)
	}

	// Tampered ciphertext must fail authentication.
	tampered := env
	tampered.Ciphertext = append([]byte(nil), env.Ciphertext...)
	tampered.Ciphertext[0] ^= 0xff
	if _, err := kr.Decrypt(tampered, aad); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for tampered ciphertext, got %v", err)
	}
}

func TestKeyRingRotation(t *testing.T) {
	k1 := genKeyB64(t)
	k2 := genKeyB64(t)
	aad := []byte("account:7:service_token")
	secret := []byte("token-value-v1")

	oldRing, err := ParseKeyRing("k1:" + k1)
	if err != nil {
		t.Fatalf("ParseKeyRing old: %v", err)
	}
	env1, err := oldRing.Encrypt(secret, aad)
	if err != nil {
		t.Fatalf("Encrypt old: %v", err)
	}

	// Rotate: k2 is first (active), k1 remains available for decryption.
	newRing, err := ParseKeyRing("# rotated keyring\nk2:" + k2 + "\nk1:" + k1 + "\n")
	if err != nil {
		t.Fatalf("ParseKeyRing new: %v", err)
	}
	if newRing.CurrentKeyID() != "k2" {
		t.Fatalf("expected active key k2, got %q", newRing.CurrentKeyID())
	}

	env2, rotated, err := newRing.Rotate(env1, aad)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if !rotated || env2.KeyID != "k2" {
		t.Fatalf("expected rotation to k2, got rotated=%v key=%q", rotated, env2.KeyID)
	}

	// Rotating again is a no-op.
	_, rotatedAgain, err := newRing.Rotate(env2, aad)
	if err != nil || rotatedAgain {
		t.Fatalf("expected no-op second rotate, got rotated=%v err=%v", rotatedAgain, err)
	}

	// Decryption with newRing works and oldRing cannot read k2.
	plain, err := newRing.Decrypt(env2, aad)
	if err != nil || !bytes.Equal(plain, secret) {
		t.Fatalf("Decrypt rotated failed: %v %q", err, plain)
	}
	if _, err := oldRing.Decrypt(env2, aad); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound on old ring, got %v", err)
	}
}

func TestLoadKeyRingFromFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "master_key")
	k := genKeyB64(t)
	if err := os.WriteFile(p, []byte("main:"+k+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	kr, err := LoadKeyRingFromFile(p)
	if err != nil {
		t.Fatalf("LoadKeyRingFromFile: %v", err)
	}
	if kr.CurrentKeyID() != "main" {
		t.Fatalf("got %q want main", kr.CurrentKeyID())
	}
}

func TestAccountLockerMutualExclusion(t *testing.T) {
	locker := NewAccountLocker()
	var active atomic.Int32
	var maxActive atomic.Int32

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = locker.WithLock(42, func() error {
				cur := active.Add(1)
				for {
					prev := maxActive.Load()
					if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(5 * time.Millisecond)
				active.Add(-1)
				return nil
			})
		}()
	}
	wg.Wait()
	if maxActive.Load() != 1 {
		t.Fatalf("expected strict mutual exclusion (maxActive=1), got %d", maxActive.Load())
	}
}
