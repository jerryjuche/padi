// Package connectors stores third-party MCP credentials on the gateway only.
// Tokens are sealed with AES-256-GCM before they touch Postgres, and a session
// container never receives anything but its existing router token.
package connectors

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// MasterKeyEnv is the environment variable holding the vault key. It accepts
// standard base64, unpadded base64url or hex, and must decode to 32 bytes.
const MasterKeyEnv = "PADI_CONNECTOR_MASTER_KEY"

// ErrKeyMissing means no master key is configured, so the vault must stay
// disabled rather than falling back to plaintext.
var ErrKeyMissing = errors.New("connectors: master key is not configured")

// ParseMasterKey decodes a 32-byte key from its textual form.
func ParseMasterKey(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ErrKeyMissing
	}
	decoders := []func(string) ([]byte, error){
		base64.StdEncoding.DecodeString,
		base64.RawStdEncoding.DecodeString,
		base64.RawURLEncoding.DecodeString,
		base64.URLEncoding.DecodeString,
		hex.DecodeString,
	}
	for _, decode := range decoders {
		if key, err := decode(s); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	return nil, fmt.Errorf("connectors: master key must decode to 32 bytes (base64 or hex)")
}

// Vault seals and opens token bytes. It never logs or formats its key.
type Vault struct {
	aead cipher.AEAD
}

// NewVault builds a vault from a 32-byte key.
func NewVault(key []byte) (*Vault, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("connectors: vault key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("connectors: cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("connectors: gcm: %w", err)
	}
	return &Vault{aead: aead}, nil
}

// Seal returns nonce||ciphertext. An empty plaintext seals to an empty value so
// an absent refresh token stays absent.
func (v *Vault) Seal(plain []byte) ([]byte, error) {
	if v == nil {
		return nil, ErrKeyMissing
	}
	if len(plain) == 0 {
		return nil, nil
	}
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("connectors: nonce: %w", err)
	}
	return v.aead.Seal(nonce, nonce, plain, nil), nil
}

// Open reverses Seal. A tampered or truncated value fails authentication.
func (v *Vault) Open(sealed []byte) ([]byte, error) {
	if v == nil {
		return nil, ErrKeyMissing
	}
	if len(sealed) == 0 {
		return nil, nil
	}
	n := v.aead.NonceSize()
	if len(sealed) <= n {
		return nil, errors.New("connectors: sealed value is truncated")
	}
	plain, err := v.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, errors.New("connectors: sealed value failed authentication")
	}
	return plain, nil
}
