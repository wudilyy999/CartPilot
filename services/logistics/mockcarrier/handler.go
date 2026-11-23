package mockcarrier

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/cloudwego/kitex/client/callopt"
)

type receiver interface {
	ReportEvents(context.Context, *logistics.ReportEventsReq, ...callopt.Option) (*logistics.Empty, error)
}

func TrackingHandler(client receiver, signer ed25519.PrivateKey, apiKey []byte, log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(token), apiKey) != 1 {
			http.Error(w, "未授权", http.StatusUnauthorized)
			return
		}
		var input struct {
			Carrier   string                       `json:"carrier"`
			WaybillNo string                       `json:"waybill_no"`
			Events    []*logistics.TrackEventInput `json:"events"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "轨迹载荷不合法", http.StatusBadRequest)
			return
		}
		now := time.Now().UnixMilli()
		req := &logistics.ReportEventsReq{Carrier: input.Carrier, WaybillNo: input.WaybillNo, Events: input.Events, TimestampMs: &now}
		message, err := Message(req)
		if err != nil {
			log.ErrorContext(r.Context(), "编码模拟轨迹签名载荷失败", "err", err)
			http.Error(w, "模拟轨迹编码失败", http.StatusInternalServerError)
			return
		}
		signature := hex.EncodeToString(ed25519.Sign(signer, message))
		req.Signature = &signature
		if _, err := client.ReportEvents(r.Context(), req); err != nil {
			if e, ok := errs.As(err); ok && e.Status < 500 {
				http.Error(w, e.Message, e.Status)
				return
			}
			log.ErrorContext(r.Context(), "模拟轨迹回调失败", "err", err)
			http.Error(w, "模拟轨迹回调暂不可用", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
