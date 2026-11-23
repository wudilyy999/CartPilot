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

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/cloudwego/kitex/client/callopt"
)

// 单独的签名用途防止把正向订单轨迹当作退货签收。
func ReturnMessage(r *aftersale.ReturnDeliveryReq) ([]byte, error) {
	return json.Marshal([]any{"voyacart.carriermock.return-delivery.v1", r.AsNo, r.Carrier, r.WaybillNo, r.DeliveredAtMs, r.TimestampMs})
}

type returnReceiver interface {
	RecordReturnDelivery(context.Context, *aftersale.ReturnDeliveryReq, ...callopt.Option) (*aftersale.Empty, error)
}

func ReturnHandler(client returnReceiver, signer ed25519.PrivateKey, apiKey []byte, log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(token), apiKey) != 1 {
			http.Error(w, "未授权", http.StatusUnauthorized)
			return
		}
		var in struct {
			AsNo          string `json:"as_no"`
			Carrier       string `json:"carrier"`
			WaybillNo     string `json:"waybill_no"`
			DeliveredAtMs int64  `json:"delivered_at_ms"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "签收回执不合法", http.StatusBadRequest)
			return
		}
		req := &aftersale.ReturnDeliveryReq{AsNo: in.AsNo, Carrier: in.Carrier, WaybillNo: in.WaybillNo, DeliveredAtMs: in.DeliveredAtMs, TimestampMs: time.Now().UnixMilli()}
		msg, err := ReturnMessage(req)
		if err == nil {
			req.Signature = hex.EncodeToString(ed25519.Sign(signer, msg))
			_, err = client.RecordReturnDelivery(r.Context(), req)
		}
		if err != nil {
			if e, ok := errs.As(err); ok && e.Status < 500 {
				http.Error(w, e.Message, e.Status)
				return
			}
			log.ErrorContext(r.Context(), "退货签收回调失败", "err", err)
			http.Error(w, "退货签收回调暂不可用", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
