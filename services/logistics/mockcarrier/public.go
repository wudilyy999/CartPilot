package mockcarrier

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
)

func PublicKey(env *config.Env) (ed25519.PublicKey, error) {
	if env.String("CARRIERMOCK_PUBLIC_FILE", "") == "" {
		return nil, nil
	}
	data := env.Secret("CARRIERMOCK_PUBLIC")
	if err := env.Err(); err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("模拟承运商公钥不是 PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("模拟承运商公钥不是 Ed25519")
	}
	return key, nil
}
