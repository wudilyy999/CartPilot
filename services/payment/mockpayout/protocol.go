// Package mockpayout 实现独立于买家收款的模拟提现通道。
package mockpayout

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
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

const Path = "/internal/paymock/payouts/"
const NotifyPath = "/internal/settlement/payouts/notify"

type Order struct {
	ID     int64  `json:"withdrawal_id,string"`
	Shop   int64  `json:"shop_id,string"`
	Amount int64  `json:"amount_cents"`
	Review string `json:"review_request_id"`
}

type Fact struct {
	Order
	Status      string `json:"status"`
	Transaction string `json:"channel_txn_no"`
	FinishedMS  int64  `json:"finished_at_ms"`
}

func transaction(id int64) string { return "mock-payout-" + strconv.FormatInt(id, 10) }

func (f Fact) Valid() bool {
	return f.ID > 0 && f.Shop > 0 && f.Amount > 0 && f.Review != "" &&
		(f.Status == "paid" || f.Status == "failed") && f.Transaction == transaction(f.ID) && f.FinishedMS > 0
}

func NotifyMessage(body []byte) []byte {
	return append([]byte("paymock-payout-notify\n"), body...)
}

var transport = &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Client 由结算服务持有，通道私钥仅在 paymock 进程使用。
type Client struct {
	Base   string
	Key    []byte
	Public ed25519.PublicKey
}

func (c *Client) Lookup(ctx context.Context, id int64) (*Fact, error) {
	path := Path + strconv.FormatInt(id, 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return nil, err
	}
	nonce := rand.Text()
	req.Header.Set("Authorization", "Bearer "+string(c.Key))
	req.Header.Set(mockchannel.NonceHeader, nonce)
	resp, err := transport.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("模拟打款查询 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2049))
	if err != nil {
		return nil, err
	}
	sig, err := hex.DecodeString(resp.Header.Get(mockchannel.SignatureHeader))
	if err != nil || len(body) > 2048 || !ed25519.Verify(c.Public, mockchannel.ReplyMessage(path, nonce, body), sig) {
		return nil, fmt.Errorf("模拟打款查询验签失败")
	}
	var fact *Fact
	if err := json.Unmarshal(body, &fact); err != nil {
		return nil, err
	}
	if fact != nil && (!fact.Valid() || fact.ID != id) {
		return nil, fmt.Errorf("模拟打款原单不符")
	}
	return fact, nil
}

func (c *Client) Submit(ctx context.Context, order Order) error {
	body, err := json.Marshal(order)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+Path+strconv.FormatInt(order.ID, 10), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+string(c.Key))
	req.Header.Set("Content-Type", "application/json")
	resp, err := transport.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("模拟打款提交 HTTP %d，待查原流水", resp.StatusCode)
	}
	return nil
}
