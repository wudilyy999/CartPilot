package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/google/uuid"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
)

func (a *appState) recordProductVisit(ctx context.Context, c *app.RequestContext) {
	id, ok := a.parseID(ctx, c)
	if !ok {
		return
	}
	var body struct {
		Source string `json:"source"`
	}
	if err := c.BindJSON(&body); err != nil || shopmetrics.SourceLabel(body.Source) == "" {
		a.fail(ctx, c, errs.InvalidField("source", "来源无效"))
		return
	}
	subject := "buyer:" + strconv.FormatInt(viewer(c), 10)
	if viewer(c) == 0 {
		const cookie = "vc_guest_visit"
		raw := string(c.Cookie(cookie))
		guest, err := uuid.Parse(raw)
		if err != nil || guest.Version() != 4 {
			guest = uuid.New()
			now := time.Now().In(shopmetrics.Shanghai)
			midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, shopmetrics.Shanghai)
			c.SetCookie(cookie, guest.String(), int(midnight.Unix()-now.Unix()), "/api/buyer/v1/products", "", protocol.CookieSameSiteLaxMode, string(c.URI().Scheme()) == "https", true)
		}
		subject = "guest:" + guest.String()
	}
	mac := hmac.New(sha256.New, []byte(a.buyerVisitKey))
	mac.Write([]byte(subject))
	_, err := a.products.RecordProductVisit(rpc.WithBuyerKey(ctx, a.buyerVisitKey), &shopstats.Visit{SpuId: id, Source: body.Source, VisitorHash: mac.Sum(nil)})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
