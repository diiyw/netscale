package wgkey

import (
	"strings"
	"testing"
)

func TestGenerateAndDerive(t *testing.T) {
	privateHex, err := GeneratePrivateKeyHex()
	if err != nil {
		t.Fatalf("GeneratePrivateKeyHex() error = %v", err)
	}
	if !IsPrivateKeyHex(privateHex) {
		t.Fatalf("expected valid private key")
	}

	publicHex, err := PublicHexFromPrivateHex(privateHex)
	if err != nil {
		t.Fatalf("PublicHexFromPrivateHex() error = %v", err)
	}
	if !IsPublicKeyHex(publicHex) {
		t.Fatalf("expected valid public key")
	}
}

func TestRejectsZeroKeys(t *testing.T) {
	zero := strings.Repeat("0", 64)
	if IsPrivateKeyHex(zero) {
		t.Fatal("expected zero private key to be rejected")
	}
	if IsPublicKeyHex(zero) {
		t.Fatal("expected zero public key to be rejected")
	}
}

func TestSharedSecretHexIsSymmetric(t *testing.T) {
	privateA, err := GeneratePrivateKeyHex()
	if err != nil {
		t.Fatalf("GeneratePrivateKeyHex(A) error = %v", err)
	}
	privateB, err := GeneratePrivateKeyHex()
	if err != nil {
		t.Fatalf("GeneratePrivateKeyHex(B) error = %v", err)
	}
	publicA, _ := PublicHexFromPrivateHex(privateA)
	publicB, _ := PublicHexFromPrivateHex(privateB)
	secretA, err := SharedSecretHex(privateA, publicB)
	if err != nil {
		t.Fatalf("SharedSecretHex(A) error = %v", err)
	}
	secretB, err := SharedSecretHex(privateB, publicA)
	if err != nil {
		t.Fatalf("SharedSecretHex(B) error = %v", err)
	}
	if secretA != secretB {
		t.Fatalf("shared secrets differ: %s != %s", secretA, secretB)
	}
}
