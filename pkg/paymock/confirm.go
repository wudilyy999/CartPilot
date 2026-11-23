// Package paymock 签发绑定模拟支付单和交易单的短时确认凭证。
package paymock

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
)

func ConfirmToken(key []byte, payment, trade string, deadline time.Time) string {
	claims := trade + "." + strconv.FormatInt(deadline.Unix(), 10)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payment + "." + claims))
	return claims + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func ConfirmTrade(key []byte, payment, token string, now time.Time) (string, bool) {
	trade, rest, ok := strings.Cut(token, ".")
	expires, _, signed := strings.Cut(rest, ".")
	if trade == "" || !ok || !signed {
		return "", false
	}
	deadline, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || deadline <= now.Unix() {
		return "", false
	}
	if !hmac.Equal([]byte(token), []byte(ConfirmToken(key, payment, trade, time.Unix(deadline, 0)))) {
		return "", false
	}
	return trade, true
}
