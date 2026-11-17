package assistant

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

// Cipher encrypts redact_map values before they reach SQLite.
type Cipher interface {
	Seal(plain []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
}

// KeyStore is the part of the OS keychain the cipher needs (core.Secrets satisfies it).
type KeyStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
}

// redactKeyName is the keychain entry holding the AES key of the redaction maps.
const redactKeyName = "vpsmaster:redact-map-key"

// NewKeychainCipher returns an AES-256-GCM cipher whose key lives in the keychain (created on first use).
func NewKeychainCipher(ks KeyStore) (Cipher, error) {
	var key []byte
	if enc, err := ks.Get(redactKeyName); err == nil {
		key, err = base64.StdEncoding.DecodeString(string(enc))
		if err != nil || len(key) != 32 {
			return nil, errors.New("redaction key in keychain is corrupt")
		}
	} else {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := ks.Set(redactKeyName, []byte(base64.StdEncoding.EncodeToString(key))); err != nil {
			return nil, fmt.Errorf("store redaction key: %w", err)
		}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcmCipher{gcm}, nil
}

type gcmCipher struct{ gcm cipher.AEAD }

func (c gcmCipher) Seal(plain []byte) ([]byte, error) {
	nonce := make([]byte, c.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return c.gcm.Seal(nonce, nonce, plain, nil), nil
}

func (c gcmCipher) Open(sealed []byte) ([]byte, error) {
	n := c.gcm.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("sealed value too short")
	}
	return c.gcm.Open(nil, sealed[:n], sealed[n:], nil)
}
