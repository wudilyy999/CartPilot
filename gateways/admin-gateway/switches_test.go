package main

import (
	"github.com/Zesadv7/voyacart-agent/pkg/ratelimit"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"testing"
	"time"
)

func TestOperationalSwitchAndIPLimit(t *testing.T) {
	a := sqlApp(t)
	db, prefix := testkit.Redis(t)
	a.settingsRedis = db
	a.redisPrefix = prefix
	c := webTest{t, a.handler()}
	root := c.session("/auth/sessions", makeEnrollment(t, a, "chief", true)).Access
	c.request("PUT", "/ops/switches/order_index", `{"enabled":false,"reason":"演练"}`, root, "4497d97b-df62-4abf-8b73-24e5ab7cc553", 200)
	c.request("GET", "/orders?from=2026-11-01", "", root, "", 503)
	c.request("PUT", "/ops/rate-limits/sms", `{"limit":1,"reason":"演练"}`, root, "4497d97b-df62-4abf-8b73-24e5ab7cc554", 200)
	lim := ratelimit.New(db, prefix)
	for i := range 2 {
		d, err := lim.BuyerPublicWindow(t.Context(), "sms", "127.0.0.1", time.Hour, 10)
		if err != nil || d.Allowed != (i == 0) {
			t.Fatal(d, err)
		}
	}
}
