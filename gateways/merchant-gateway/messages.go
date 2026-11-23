package main

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (g *gateway) registerMessages(r *route.RouterGroup) {
	r.GET("/messages", g.require("messages.view", g.messages))
	r.POST("/messages/read", g.require("messages.view", g.idempotent(staffSubject, g.readMessages)))
}

func (g *gateway) messages(ctx context.Context, c *app.RequestContext) {
	shop := current(c).shop
	req := &notify.ListReq{UserType: "merchant", UserId: shop, Limit: 20}
	if v := c.Query("type"); v != "" && v != "all" {
		req.Type = &v
	}
	if v := c.Query("cursor"); v != "" {
		req.Cursor = &v
	}
	out, err := g.notify.List(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	count, err := g.notify.UnreadCount(ctx, &notify.CountReq{UserType: "merchant", UserId: shop})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(out.GetItems()))
	for _, m := range out.GetItems() {
		item := map[string]any{"id": id(m.GetId()), "type": m.GetType(), "title": m.GetTitle(), "body": m.GetBody(),
			"created_at": timestamp(m.GetCreatedAtMs()), "read": m.IsSetReadAtMs()}
		if m.IsSetLink() {
			item["link"] = m.GetLink()
		}
		items = append(items, item)
	}
	result := map[string]any{"items": items, "unread": count.GetUnread(), "has_more": out.GetHasMore()}
	if out.IsSetNextCursor() {
		result["next_cursor"] = out.GetNextCursor()
	}
	c.JSON(http.StatusOK, result)
}

func (g *gateway) readMessages(ctx context.Context, c *app.RequestContext) {
	var in struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	if in.All == (in.IDs != nil) {
		g.fail(ctx, c, errs.Invalid("请指定消息或全部标为已读"))
		return
	}
	shop := current(c).shop
	req := &notify.MarkReadReq{UserType: "merchant", UserId: shop}
	if in.IDs != nil {
		ids, err := parseIDs("ids", in.IDs)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		req.Ids = ids
	}
	if _, err := g.notify.MarkRead(ctx, req); err != nil {
		g.fail(ctx, c, err)
		return
	}
	count, err := g.notify.UnreadCount(ctx, &notify.CountReq{UserType: "merchant", UserId: shop})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]int32{"unread": count.GetUnread()})
}
