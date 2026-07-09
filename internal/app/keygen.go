package app

import "github.com/zhuoh/netscale/internal/wgkey"

type Keypair struct {
	PrivateHex string
	PublicHex  string
}

func GenerateKeypair() (Keypair, error) {
	privateKey, err := wgkey.GeneratePrivateKeyHex()
	if err != nil {
		return Keypair{}, err
	}

	publicKey, err := wgkey.PublicHexFromPrivateHex(privateKey)
	if err != nil {
		return Keypair{}, err
	}

	return Keypair{
		PrivateHex: privateKey,
		PublicHex:  publicKey,
	}, nil
}
