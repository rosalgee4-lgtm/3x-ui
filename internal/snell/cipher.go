// Ported from mihomo (GPL-3.0) transport/snell/cipher.go, commit 52edebd.
package snell

import (
	"crypto/aes"
	"crypto/cipher"
	"fmt"

	"golang.org/x/crypto/argon2"
)

const (
	saltSize = 16
	keySize  = 16
)

// newAEAD derives the per-direction AES-128-GCM key from the PSK and that direction's salt.
func newAEAD(psk, salt []byte) (cipher.AEAD, error) {
	key := argon2.IDKey(psk, salt, 3, 8, 1, 32)[:keySize]
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("snell: session key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("snell: session cipher: %w", err)
	}
	return aead, nil
}
