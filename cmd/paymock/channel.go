package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

type ledger struct{ db *sql.DB }

func (l ledger) charge(ctx context.Context, no string, amount int64) (mockchannel.Fact, error) {
	_, err := l.db.ExecContext(ctx, `INSERT INTO charge (payment_no, amount_cents, paid_at)
VALUES (?, ?, UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE payment_no=payment_no`, no, amount)
	if err != nil {
		return mockchannel.Fact{}, err
	}
	return l.get(ctx, no)
}

func scanCharge(row interface{ Scan(...any) error }) (mockchannel.Fact, error) {
	var fact mockchannel.Fact
	var paid time.Time
	err := row.Scan(&fact.PaymentNo, &fact.AmountCents, &paid, &fact.Reversed)
	fact.Transaction, fact.PaidAtMS = "mock-"+fact.PaymentNo, paid.UnixMilli()
	return fact, err
}

func (l ledger) get(ctx context.Context, no string) (mockchannel.Fact, error) {
	return scanCharge(l.db.QueryRowContext(ctx, `SELECT payment_no, amount_cents, paid_at, reversed_at IS NOT NULL FROM charge WHERE payment_no=?`, no))
}

func channelRoutes(mux *http.ServeMux, l ledger, signer ed25519.PrivateKey, readKey, reversalKey []byte, log *slog.Logger) {
	protected := func(key []byte, handle func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if !mockchannel.Authorized(r, key) {
				http.Error(w, "未授权", http.StatusUnauthorized)
				return
			}
			if err := handle(w, r); err != nil {
				log.ErrorContext(r.Context(), "读取或更新模拟通道失败", "path", r.URL.Path, "err", err)
				http.Error(w, "模拟通道暂不可用", http.StatusServiceUnavailable)
			}
		}
	}
	reply := func(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set(mockchannel.SignatureHeader, hex.EncodeToString(ed25519.Sign(signer, mockchannel.ReplyMessage(r.URL.Path, r.Header.Get(mockchannel.NonceHeader), body))))
		if _, err := w.Write(body); err != nil {
			log.WarnContext(r.Context(), "写入模拟通道响应失败", "err", err)
		}
	}
	mux.HandleFunc("GET /internal/paymock/charges/{no}", protected(readKey, func(w http.ResponseWriter, r *http.Request) error {
		no := r.PathValue("no")
		if !mockchannel.ValidPaymentNo(no) {
			http.NotFound(w, r)
			return nil
		}
		fact, err := l.get(r.Context(), no)
		if errors.Is(err, sql.ErrNoRows) {
			// 缺流水也是通道事实，需签名后才能用于关单。
			reply(w, r, "application/json", []byte("null"))
			return nil
		}
		if err != nil {
			return err
		}
		body, err := json.Marshal(fact)
		if err != nil {
			return err
		}
		reply(w, r, "application/json", body)
		return nil
	}))
	mux.HandleFunc("POST /internal/paymock/reversals/{no}", protected(reversalKey, func(w http.ResponseWriter, r *http.Request) error {
		var fact mockchannel.Fact
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		if decoder.Decode(&fact) != nil || decoder.Decode(new(any)) != io.EOF || !fact.Valid() || fact.PaymentNo != r.PathValue("no") {
			http.Error(w, "冲正流水格式不合法", http.StatusBadRequest)
			return nil
		}
		ctx := r.Context()
		at := time.UnixMilli(fact.PaidAtMS).UTC()
		_, err := l.db.ExecContext(ctx, `UPDATE charge SET reversed_at=COALESCE(reversed_at, UTC_TIMESTAMP(3))
WHERE payment_no=? AND amount_cents=? AND paid_at=?`, fact.PaymentNo, fact.AmountCents, at)
		if err != nil {
			return err
		}
		current, err := l.get(ctx, fact.PaymentNo)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (current.AmountCents != fact.AmountCents || current.PaidAtMS != fact.PaidAtMS)) {
			http.Error(w, "冲正流水与原始扣款不符", http.StatusConflict)
			return nil
		}
		if err != nil {
			return err
		}
		body, err := json.Marshal(current)
		if err != nil {
			return err
		}
		reply(w, r, "application/json", body)
		return nil
	}))
	mux.HandleFunc("GET /internal/paymock/bills/{date}", protected(readKey, func(w http.ResponseWriter, r *http.Request) error {
		day, err := mockchannel.Day(r.PathValue("date"))
		if err != nil || !day.Before(mockchannel.Today(time.Now())) {
			http.Error(w, "仅提供已结束交易日的账单", http.StatusBadRequest)
			return nil
		}
		rows, err := l.db.QueryContext(r.Context(), `SELECT payment_no, amount_cents, paid_at, reversed_at IS NOT NULL FROM charge
WHERE paid_at>=? AND paid_at<? ORDER BY paid_at, payment_no`, day.UTC(), day.AddDate(0, 0, 1).UTC())
		if err != nil {
			return err
		}
		defer rows.Close()
		var body bytes.Buffer
		csvWriter := csv.NewWriter(&body)
		if err := csvWriter.Write(strings.Split(mockchannel.BillHeader, ",")); err != nil {
			return err
		}
		for rows.Next() {
			f, err := scanCharge(rows)
			if err != nil {
				return err
			}
			if err := csvWriter.Write([]string{f.PaymentNo, f.Transaction, strconv.FormatInt(f.AmountCents, 10), strconv.FormatInt(f.PaidAtMS, 10), strconv.FormatBool(f.Reversed)}); err != nil {
				return err
			}
			if body.Len() > mockchannel.MaxBillBytes {
				return errors.New("账单超过本地通道大小限制")
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		csvWriter.Flush()
		if body.Len() > mockchannel.MaxBillBytes {
			return errors.New("账单超过本地通道大小限制")
		}
		if err := csvWriter.Error(); err != nil {
			return err
		}
		reply(w, r, "text/csv; charset=utf-8", body.Bytes())
		return nil
	}))
}
