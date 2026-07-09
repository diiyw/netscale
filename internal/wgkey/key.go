package wgkey

import (
	"crypto/rand"
	"encoding/hex"

	"golang.org/x/crypto/curve25519"
)

func GeneratePrivateKeyHex() (string, error) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	clamp(&key)
	return hex.EncodeToString(key[:]), nil
}

func PublicHexFromPrivateHex(privateHex string) (string, error) {
	keyBytes, err := decode32(privateHex)
	if err != nil {
		return "", err
	}

	privateKey := [32]byte(keyBytes)
	clamp(&privateKey)

	var publicKey [32]byte
	curve25519.ScalarBaseMult(&publicKey, &privateKey)
	return hex.EncodeToString(publicKey[:]), nil
}

func IsPrivateKeyHex(value string) bool {
	keyBytes, err := decode32(value)
	if err != nil {
		return false
	}

	key := [32]byte(keyBytes)
	clamp(&key)
	return true
}

func IsPublicKeyHex(value string) bool {
	_, err := decode32(value)
	return err == nil
}

func clamp(key *[32]byte) {
	key[0] &= 248
	key[31] = (key[31] & 127) | 64
}

func decode32(value string) ([32]byte, error) {
	var out [32]byte
	raw, err := hex.DecodeString(value)
	if err != nil {
		return out, err
	}
	if len(raw) != 32 {
		return out, hex.ErrLength
	}
	copy(out[:], raw)
	return out, nil
}
