package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("用法：platform-secrets <密钥目录>")
	}
	if err := prepare(os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func prepare(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	seenOperationsKeys := make(map[string]string, 7)
	// 旧版本把该密钥挂载给多个领域，升级时保留原文件但不再把它用作新凭据。
	const legacyName = "operations_rpc_key"
	legacy, err := os.ReadFile(filepath.Join(dir, legacyName))
	if err == nil {
		seenOperationsKeys[strings.ToLower(strings.TrimRight(string(legacy), "\r\n"))] = legacyName
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, name := range []string{"mysql_root_password", "mysql_app_password", "objectstore_secret_key", "pii_key", "pii_mac_key", "agent_internal_key", "paymock_confirm_key", "paymock_api_key", "paymock_reversal_key", "paymock_payout_key", "carriermock_api_key", "settlement_rpc_key", "arbitration_rpc_key", "order_lookup_rpc_key", "order_review_replay_rpc_key", "review_rpc_key", "buyer_item_rpc_key", "buyer_review_rpc_key", "shop_marketing_rpc_key", "flash_operations_rpc_key", "merchant_product_rpc_key", "aftersale_refund_rpc_key", "agent_metrics_rpc_key", "agent_effects_rpc_key", "agent_buyer_write_key", "agent_merchant_write_key", "agent_merchant_effects_rpc_key", "buyer_visit_rpc_key", "shop_stats_rpc_key"} {
		path := filepath.Join(dir, name)
		if entry, err := os.Stat(path); err == nil {
			if entry.Size() == 0 {
				return fmt.Errorf("%s 是空文件，须核对原密钥", path)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		} else {
			var key [32]byte
			rand.Read(key[:])
			if err := writeKey(path, []byte(hex.EncodeToString(key[:])+"\n")); err != nil {
				return err
			}
		}
		if err := os.Chmod(path, 0o644); err != nil {
			return err
		}
		if strings.HasSuffix(name, "_rpc_key") || strings.HasSuffix(name, "_write_key") || name == "agent_internal_key" {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			key := strings.ToLower(strings.TrimRight(string(data), "\r\n"))
			if err := rpc.ValidateOperationsKey([]byte(key)); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if other := seenOperationsKeys[key]; other != "" {
				return fmt.Errorf("%s 与 %s 须使用不同密钥", name, other)
			}
			seenOperationsKeys[key] = name
		}
	}
	adminKey := filepath.Join(dir, "admin_totp_key")
	if _, err := os.Stat(adminKey); errors.Is(err, fs.ErrNotExist) {
		var key [32]byte
		rand.Read(key[:])
		if err := writeKey(adminKey, []byte(base64.StdEncoding.EncodeToString(key[:])+"\n")); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	for _, name := range []string{"buyer_jwt", "merchant_jwt", "admin_jwt", "paymock", "carriermock"} {
		privatePath := filepath.Join(dir, name+"_private.pem")
		private, err := os.ReadFile(privatePath)
		if errors.Is(err, fs.ErrNotExist) {
			_, generated, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				return err
			}
			der, err := x509.MarshalPKCS8PrivateKey(generated)
			if err != nil {
				return err
			}
			private = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
			if err := writeKey(privatePath, private); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		block, _ := pem.Decode(private)
		if block == nil {
			return fmt.Errorf("%s 不是 PEM", privatePath)
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return fmt.Errorf("%s: %w", privatePath, err)
		}
		signer, ok := key.(ed25519.PrivateKey)
		if !ok {
			return fmt.Errorf("%s 不是 Ed25519 密钥", privatePath)
		}
		public, err := x509.MarshalPKIXPublicKey(signer.Public())
		if err != nil {
			return err
		}
		if err := os.Chmod(privatePath, 0o644); err != nil {
			return err
		}
		if err := writeKey(filepath.Join(dir, name+"_public.pem"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public})); err != nil {
			return err
		}
	}
	return nil
}

func writeKey(path string, data []byte) (err error) {
	staged, err := os.CreateTemp(filepath.Dir(path), ".secret-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(staged.Name()))
		}
	}()
	_, writeErr := staged.Write(data)
	if err := errors.Join(writeErr, staged.Close()); err != nil {
		return err
	}
	if err := os.Chmod(staged.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(staged.Name(), path)
}
