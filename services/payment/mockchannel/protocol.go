// Package mockchannel 定义本地模拟支付通道协议。
package mockchannel

import (
	"bytes"
	"crypto/subtle"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
)

const SignatureHeader = "X-Paymock-Signature"
const NonceHeader = "X-Paymock-Nonce"
const MaxBillBytes = 16 << 20
const BillHeader = "payment_no,channel_txn_no,amount_cents,paid_at_ms,reversed"

var paymentNumber = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
var China = time.FixedZone("Asia/Shanghai", 8*60*60)

type Fact struct {
	PaymentNo   string `json:"payment_no"`
	AmountCents int64  `json:"amount_cents"`
	Transaction string `json:"channel_txn_no"`
	PaidAtMS    int64  `json:"paid_at_ms"`
	Reversed    bool   `json:"reversed"`
}

func ValidPaymentNo(no string) bool { return paymentNumber.MatchString(no) }

func (f Fact) Valid() bool {
	return ValidPaymentNo(f.PaymentNo) && f.AmountCents > 0 && f.Transaction == "mock-"+f.PaymentNo &&
		f.PaidAtMS > 0
}

func NotifyMessage(req *payment.NotifyReq) []byte {
	content := fmt.Sprintf("%s|%d|%s|%d", req.PaymentNo, req.AmountCents, req.ChannelTxnNo, req.TimestampMs)
	if req.IsSetPaidAtMs() {
		content += "|" + strconv.FormatInt(req.GetPaidAtMs(), 10)
	}
	return []byte(content)
}

func ReplyMessage(path, nonce string, body []byte) []byte {
	return append([]byte("paymock-reply\n"+path+"\n"+nonce+"\n"), body...)
}

func SeparateKeys(readKey, reversalKey []byte) bool {
	return len(readKey) >= 32 && len(reversalKey) >= 32 && !bytes.Equal(readKey, reversalKey)
}

func Authorized(r *http.Request, key []byte) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(token), key) == 1
}

func Day(date string) (time.Time, error) { return time.ParseInLocation(time.DateOnly, date, China) }

func Today(now time.Time) time.Time {
	y, m, d := now.In(China).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, China)
}
