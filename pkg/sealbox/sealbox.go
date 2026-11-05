// Package sealbox шифрует короткие секреты для хранения в базе: AES-256-GCM с
// байтом версии формата и привязкой к владельцу через associated data.
package sealbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// KeySize - длина ключа AES-256 в байтах.
const KeySize = 32

// version - формат запечатанных данных: байт версии, nonce, шифртекст с тегом.
const version byte = 1

// ErrOpen - данные не открываются: чужой ключ, чужой владелец или порча.
var ErrOpen = errors.New("sealbox: cannot open sealed data")

// Box запечатывает и открывает секреты одним ключом.
type Box struct {
	aead cipher.AEAD
}

// New собирает Box из ключа длиной KeySize.
func New(key []byte) (*Box, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("sealbox: key must be %d bytes, got %d", KeySize, len(key))
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("sealbox: failed to create cipher: %w", err)
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("sealbox: failed to create GCM: %w", err)
	}

	return &Box{aead: aead}, nil
}

// Seal шифрует plaintext. owner (логин владельца) входит в проверку целостности:
// шифртекст, переложенный в чужую строку, не откроется.
func (b *Box) Seal(plaintext []byte, owner string) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("sealbox: failed to read nonce: %w", err)
	}

	out := make([]byte, 0, 1+len(nonce)+len(plaintext)+b.aead.Overhead())
	out = append(out, version)
	out = append(out, nonce...)

	return b.aead.Seal(out, nonce, plaintext, associatedData(owner)), nil
}

// Open расшифровывает результат Seal того же владельца.
func (b *Box) Open(sealed []byte, owner string) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < 1+n+b.aead.Overhead() || sealed[0] != version {
		return nil, ErrOpen
	}

	plaintext, err := b.aead.Open(nil, sealed[1:1+n], sealed[1+n:], associatedData(owner))
	if err != nil {
		return nil, ErrOpen
	}

	return plaintext, nil
}

// associatedData связывает шифртекст с версией формата и владельцем.
func associatedData(owner string) []byte {
	return append([]byte{version}, owner...)
}
