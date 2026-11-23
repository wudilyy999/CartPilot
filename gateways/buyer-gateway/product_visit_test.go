package main

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/common/ut"
)

func TestProductVisitUsesFirstPartyIdentity(t *testing.T) {
	h, p := newCatalogTest(t)
	post := func(body, cookie string, want int) string {
		t.Helper()
		headers := []ut.Header{{Key: "Content-Type", Value: "application/json"}}
		if cookie != "" {
			headers = append(headers, ut.Header{Key: "Cookie", Value: cookie})
		}
		r := ut.PerformRequest(h.Engine, "POST", routePrefix+"/products/101/views", &ut.Body{Body: strings.NewReader(body), Len: len(body)}, headers...)
		if r.Code != want {
			t.Fatalf("访问状态 %d %s", r.Code, r.Body.String())
		}
		return string(r.Result().Header.Peek("Set-Cookie"))
	}
	post(`{"source":"untrusted"}`, "", 400)
	issued := post(`{"source":"search"}`, "", 204)
	cookie, err := http.ParseSetCookie(issued)
	if err != nil || !cookie.HttpOnly || cookie.MaxAge <= 0 || cookie.MaxAge > 86400 {
		t.Fatalf("访客 Cookie 属性 %v", err)
	}
	post(`{"source":"shop","visitor_hash":"forged","shop_id":555}`, cookie.Name+"="+cookie.Value, 204)
	post(`{"source":"direct"}`, "", 204)
	if len(p.visits) != 3 || p.visits[0].SpuId != 101 || p.visits[0].Source != "search" || len(p.visits[0].VisitorHash) != 32 || !bytes.Equal(p.visits[0].VisitorHash, p.visits[1].VisitorHash) || bytes.Equal(p.visits[0].VisitorHash, p.visits[2].VisitorHash) {
		t.Fatal("访客标记或来源未按有效身份派生")
	}
}
