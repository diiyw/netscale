package wgkey

import "testing"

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
