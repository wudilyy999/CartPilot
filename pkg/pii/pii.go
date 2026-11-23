// Package pii 加密存储个人信息（docs/platform/09 §1）：手机号、地址用 AES-256-GCM 加密，
// 密文带密钥版本号以支持轮换；手机号另存 HMAC-SHA256 内容指纹用于等值检索与唯一索引。
package pii

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

type Box struct {
	current uint16
	aeads   map[uint16]cipher.AEAD
	macKey  []byte
}

// New 接收各版本的 32 字节数据密钥与当前版本号，以及独立的指纹密钥。
func New(keys map[uint16][]byte, current uint16, macKey []byte) (*Box, error) {
	if _, ok := keys[current]; !ok {
		return nil, fmt.Errorf("pii: 缺少当前版本 %d 的密钥", current)
	}
	if len(macKey) < 32 {
		return nil, errors.New("pii: 指纹密钥至少 32 字节")
	}
	b := &Box{current: current, aeads: make(map[uint16]cipher.AEAD, len(keys)), macKey: macKey}
	for v, k := range keys {
		if len(k) != 32 {
			return nil, fmt.Errorf("pii: 版本 %d 的密钥不是 32 字节", v)
		}
		block, err := aes.NewCipher(k)
		if err != nil {
			return nil, err
		}
		if b.aeads[v], err = cipher.NewGCM(block); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// Seal 输出：版本(2 字节) ‖ nonce(12) ‖ 密文。aad 绑定用途（如 "user.phone"），防止密文被挪作他用。
func (b *Box) Seal(plain, aad string) []byte {
	a := b.aeads[b.current]
	out := make([]byte, 2, 2+a.NonceSize()+len(plain)+a.Overhead())
	binary.BigEndian.PutUint16(out, b.current)
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err) // crypto/rand 在受支持平台上不会失败
	}
	out = append(out, nonce...)
	return a.Seal(out, nonce, []byte(plain), []byte(aad))
}

func (b *Box) Open(sealed []byte, aad string) (string, error) {
	if len(sealed) < 2 {
		return "", errors.New("pii: 密文过短")
	}
	a, ok := b.aeads[binary.BigEndian.Uint16(sealed)]
	if !ok {
		return "", fmt.Errorf("pii: 未知密钥版本 %d", binary.BigEndian.Uint16(sealed))
	}
	body := sealed[2:]
	if len(body) < a.NonceSize() {
		return "", errors.New("pii: 密文过短")
	}
	plain, err := a.Open(nil, body[:a.NonceSize()], body[a.NonceSize():], []byte(aad))
	if err != nil {
		return "", fmt.Errorf("pii: 解密: %w", err)
	}
	return string(plain), nil
}

// Digest 计算等值检索用的内容指纹（32 字节）。
func (b *Box) Digest(value string) []byte {
	m := hmac.New(sha256.New, b.macKey)
	m.Write([]byte(value))
	return m.Sum(nil)
}

// MaskPhone 138****5678。
func MaskPhone(phone string) string {
	if len(phone) != 11 {
		return "***"
	}
	return phone[:3] + "****" + phone[7:]
}
