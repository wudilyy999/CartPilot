package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

type MockChannel struct {
	base                 string
	readKey, reversalKey []byte
	pub                  ed25519.PublicKey
	http                 *http.Client
}

func (s *Service) ConfigureMockChannel(base string, readKey, reversalKey []byte) (*MockChannel, error) {
	target, err := url.Parse(base)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" ||
		target.User != nil || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" ||
		(target.Path != "" && target.Path != "/") || !mockchannel.SeparateKeys(readKey, reversalKey) {
		return nil, fmt.Errorf("payment: 模拟通道地址不合法或查询与冲正密钥未分离")
	}
	channel := &MockChannel{base: strings.TrimRight(base, "/"), readKey: readKey, reversalKey: reversalKey, pub: s.pub, http: &http.Client{
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	s.channel = channel
	return channel, nil
}

func (c *MockChannel) Authorized(r *http.Request) bool { return mockchannel.Authorized(r, c.readKey) }

func (c *MockChannel) request(ctx context.Context, method, path string, key, payload []byte, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	nonce := rand.Text()
	req.Header.Set("Authorization", "Bearer "+string(key))
	req.Header.Set(mockchannel.NonceHeader, nonce)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("payment: 请求模拟通道: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("payment: 模拟通道 %s 返回 %d", path, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	sig, err := hex.DecodeString(resp.Header.Get(mockchannel.SignatureHeader))
	if err != nil || len(body) > int(maxBytes) || !ed25519.Verify(c.pub, mockchannel.ReplyMessage(path, nonce, body), sig) {
		return nil, fmt.Errorf("payment: 模拟通道 %s 响应验签失败或超过大小限制", path)
	}
	return body, nil
}

func (c *MockChannel) lookup(ctx context.Context, no string) (*mockchannel.Fact, error) {
	body, err := c.request(ctx, http.MethodGet, "/internal/paymock/charges/"+url.PathEscape(no), c.readKey, nil, 2048)
	if err != nil {
		return nil, err
	}
	var fact *mockchannel.Fact
	if err := json.Unmarshal(body, &fact); err != nil {
		return nil, err
	}
	if fact != nil && (!fact.Valid() || fact.PaymentNo != no || fact.PaidAtMS > time.Now().Add(replayWindow).UnixMilli()) {
		return nil, fmt.Errorf("payment: 模拟通道查询返回无效流水")
	}
	return fact, nil
}

func (c *MockChannel) reverse(ctx context.Context, fact mockchannel.Fact) error {
	payload, err := json.Marshal(fact)
	if err != nil {
		return err
	}
	body, err := c.request(ctx, http.MethodPost, "/internal/paymock/reversals/"+url.PathEscape(fact.PaymentNo), c.reversalKey, payload, 2048)
	if err != nil {
		return err
	}
	var result mockchannel.Fact
	if err := json.Unmarshal(body, &result); err != nil {
		return err
	}
	fact.Reversed = true
	if result != fact {
		return fmt.Errorf("payment: 模拟通道冲正结果与原流水不符")
	}
	return nil
}

func (s *Service) refreshCharge(ctx context.Context, no string) error {
	fact, err := s.channel.lookup(ctx, no)
	if err != nil || fact == nil {
		return err
	}
	_, err = s.applyCharge(ctx, *fact, true)
	return err
}
