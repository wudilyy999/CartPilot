// Package auth 实现访问令牌与登录会话（docs/platform/03 §3）。
//
// 访问令牌：EdDSA(Ed25519) 签名的 JWT，含端（side）、主体（sub）、会话（sid），买家 15 分钟有效。
// 签名私钥只在账号服务；网关只持有公钥，本地验签后再到 Redis 确认会话仍存在（退出、下线设备、
// 改密码、封禁都会删除会话，因此无需等待令牌过期）。
package auth

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Side 区分三个端的令牌，网关只接受本端令牌。
type Side string

const (
	Buyer    Side = "buyer"
	Merchant Side = "merchant"
	Admin    Side = "admin"
)

type Claims struct {
	jwt.RegisteredClaims
	Side Side   `json:"side"`
	SID  string `json:"sid"`
	// 商家令牌：当前店铺与角色；切换店铺重新签发。
	Shop string `json:"shop,omitempty"`
	Role string `json:"role,omitempty"`
}

func (c *Claims) UserID() int64 {
	id, _ := strconv.ParseInt(c.Subject, 10, 64)
	return id
}

const issuer = "voyacart-user"

type Signer struct {
	key ed25519.PrivateKey
	kid string
	now func() time.Time
}

// ParsePrivateKey 读取 PKCS#8 PEM 格式的 Ed25519 私钥（openssl genpkey -algorithm ed25519）。
func ParsePrivateKey(pemBytes []byte, kid string) (*Signer, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("auth: 私钥不是 PEM 格式")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("auth: 解析私钥: %w", err)
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("auth: 私钥不是 Ed25519")
	}
	return &Signer{key: priv, kid: kid, now: time.Now}, nil
}

func (s *Signer) Sign(c Claims, ttl time.Duration) (string, error) {
	now := s.now()
	c.Issuer = issuer
	c.IssuedAt = jwt.NewNumericDate(now)
	c.ExpiresAt = jwt.NewNumericDate(now.Add(ttl))
	t := jwt.NewWithClaims(jwt.SigningMethodEdDSA, &c)
	t.Header["kid"] = s.kid
	return t.SignedString(s.key)
}

// Verifier 按 kid 选择公钥，支持密钥轮换期间新旧公钥并存。
type Verifier struct {
	keys map[string]ed25519.PublicKey
	side Side
}

// ParsePublicKeys 读取 PKIX PEM 格式的 Ed25519 公钥，键为 kid。
func ParsePublicKeys(side Side, pems map[string][]byte) (*Verifier, error) {
	keys := make(map[string]ed25519.PublicKey, len(pems))
	for kid, b := range pems {
		block, _ := pem.Decode(b)
		if block == nil {
			return nil, fmt.Errorf("auth: 公钥 %s 不是 PEM 格式", kid)
		}
		k, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("auth: 解析公钥 %s: %w", kid, err)
		}
		pub, ok := k.(ed25519.PublicKey)
		if !ok {
			return nil, fmt.Errorf("auth: 公钥 %s 不是 Ed25519", kid)
		}
		keys[kid] = pub
	}
	if len(keys) == 0 {
		return nil, errors.New("auth: 没有可用公钥")
	}
	return &Verifier{keys: keys, side: side}, nil
}

var ErrInvalidToken = errors.New("auth: 令牌无效")

func (v *Verifier) Verify(raw string) (*Claims, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		k, ok := v.keys[kid]
		if !ok {
			return nil, fmt.Errorf("未知 kid %q", kid)
		}
		return k, nil
	}, jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithIssuer(issuer), jwt.WithExpirationRequired(), jwt.WithLeeway(5*time.Second))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if c.Side != v.side || c.SID == "" || c.UserID() <= 0 {
		return nil, fmt.Errorf("%w: 端或主体不匹配", ErrInvalidToken)
	}
	return &c, nil
}
