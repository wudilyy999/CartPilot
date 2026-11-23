package mockpayout

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

type Channel struct {
	DB             *sql.DB
	MerchantSchema string
	Key            []byte
	Signer         ed25519.PrivateKey
	CallbackURL    string
	DeclineShop    int64
	Log            *slog.Logger
}

func (c *Channel) lookup(ctx context.Context, id int64) (*Fact, error) {
	var f Fact
	var at time.Time
	err := c.DB.QueryRowContext(ctx, `SELECT withdrawal_id,shop_id,amount_cents,review_request_id,status,finished_at FROM payout WHERE withdrawal_id=?`, id).
		Scan(&f.ID, &f.Shop, &f.Amount, &f.Review, &f.Status, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.Transaction, f.FinishedMS = transaction(id), at.UnixMilli()
	return &f, nil
}

// 首笔流水与店铺冻结争用同一商家主表行锁，事务提交后才允许发送回调。
func (c *Channel) recordIfActive(ctx context.Context, order Order) error {
	return store.Tx(ctx, c.DB, func(tx *sql.Tx) error {
		var active bool
		err := tx.QueryRowContext(ctx, "SELECT status='active' AND state_version>0 FROM "+c.MerchantSchema+".shop WHERE id=? FOR SHARE", order.Shop).Scan(&active)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !active {
			// 店铺缺失或不营业时只允许查回已落库的原单。
			return nil
		}
		status := "paid"
		if c.DeclineShop == order.Shop {
			status = "failed"
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO payout (withdrawal_id,shop_id,amount_cents,review_request_id,status,finished_at)
VALUES (?,?,?,?,?,UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE withdrawal_id=withdrawal_id`, order.ID, order.Shop, order.Amount, order.Review, status)
		return err
	})
}

func (c *Channel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !mockchannel.Authorized(r, c.Key) {
		http.Error(w, "未授权", 401)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "提现单号无效", 400)
		return
	}
	var order Order
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		if dec.Decode(&order) != nil || dec.Decode(new(any)) != io.EOF || order.ID != id || order.Shop <= 0 || order.Amount <= 0 || len(order.Review) != 36 {
			http.Error(w, "打款指令无效", 400)
			return
		}
		err = c.recordIfActive(r.Context(), order)
		if err != nil {
			c.Log.Error("记录模拟打款失败", "err", err)
			http.Error(w, "通道暂不可用", 503)
			return
		}
	}
	fact, err := c.lookup(r.Context(), id)
	if err != nil {
		c.Log.Error("读取模拟打款失败", "err", err)
		http.Error(w, "通道暂不可用", 503)
		return
	}
	body, err := json.Marshal(fact)
	if err != nil {
		http.Error(w, "流水编码失败", 500)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		w.Header().Set(mockchannel.SignatureHeader, hex.EncodeToString(ed25519.Sign(c.Signer, mockchannel.ReplyMessage(r.URL.Path, r.Header.Get(mockchannel.NonceHeader), body))))
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(body); err != nil {
			c.Log.Warn("写入打款查询响应失败", "err", err)
		}
		return
	}
	if fact == nil {
		http.Error(w, "店铺未处于可打款状态", http.StatusConflict)
		return
	}
	if fact.Order != order {
		http.Error(w, "打款指令与通道原单不符", 409)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, c.CallbackURL, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "打款回调配置无效", 500)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(mockchannel.SignatureHeader, hex.EncodeToString(ed25519.Sign(c.Signer, NotifyMessage(body))))
	resp, err := transport.Do(req)
	if err != nil {
		c.Log.Warn("打款回调未确认", "err", err)
		http.Error(w, "打款回调未确认", 502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		http.Error(w, "打款回调未确认", 502)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
