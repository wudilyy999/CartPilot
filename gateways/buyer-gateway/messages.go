package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/cloudwego/hertz/pkg/app"
)

const messagePageSize = 20

type messageView struct {
	ID        string  `json:"id"`
	Type      string  `json:"type"`
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	Link      *string `json:"link"`
	CreatedAt string  `json:"created_at"`
	Read      bool    `json:"read"`
}

// listMessages 对应 B-MSG-01：对外游标是 notify 内部消息 ID 的 base64url，响应附带全部未读数供页头展示。
func (a *appState) listMessages(ctx context.Context, c *app.RequestContext) {
	uid := current(c).uid
	req := &notify.ListReq{UserType: "buyer", UserId: uid, Limit: messagePageSize}
	if raw := c.Query("type"); raw != "" && raw != "all" {
		req.Type = &raw
	}
	if raw := c.Query("cursor"); raw != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			a.fail(ctx, c, errs.Invalid("游标不合法"))
			return
		}
		cursor := string(decoded)
		req.Cursor = &cursor
	}
	result, err := a.notices.List(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	count, err := a.notices.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: uid})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]messageView, 0, len(result.GetItems()))
	for _, item := range result.GetItems() {
		// 无跳转链接（缺省或空串）统一输出 null，前端据此不渲染跳转。
		link := item.Link
		if item.GetLink() == "" {
			link = nil
		}
		items = append(items, messageView{
			ID: strconv.FormatInt(item.GetId(), 10), Type: item.GetType(), Title: item.GetTitle(), Body: item.GetBody(), Link: link,
			CreatedAt: time.UnixMilli(item.GetCreatedAtMs()).UTC().Format("2006-01-02T15:04:05.000Z"), Read: item.ReadAtMs != nil,
		})
	}
	page := map[string]any{"items": items, "has_more": result.GetHasMore(), "unread": count.GetUnread()}
	if result.NextCursor != nil {
		page["next_cursor"] = base64.RawURLEncoding.EncodeToString([]byte(result.GetNextCursor()))
	}
	c.JSON(http.StatusOK, page)
}

// readMessages 对应 B-MSG-02：all=true 全部已读（可按 type 限定），否则必须给出 1–200 条消息 ID。
func (a *appState) readMessages(ctx context.Context, c *app.RequestContext) {
	var input struct {
		IDs  *[]string `json:"ids"`
		All  bool      `json:"all"`
		Type string    `json:"type"`
	}
	if err := c.BindJSON(&input); err != nil {
		a.fail(ctx, c, errs.Invalid("已读参数不合法"))
		return
	}
	uid := current(c).uid
	req := &notify.MarkReadReq{UserType: "buyer", UserId: uid}
	switch {
	case input.All && input.IDs == nil:
		if input.Type != "" && input.Type != "all" {
			req.Type = &input.Type
		}
	case !input.All && input.IDs != nil && len(*input.IDs) > 0 && len(*input.IDs) <= 200 && input.Type == "":
		req.Ids = make([]int64, 0, len(*input.IDs))
		for _, raw := range *input.IDs {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || id <= 0 {
				a.fail(ctx, c, errs.Invalid("消息 ID 不合法"))
				return
			}
			req.Ids = append(req.Ids, id)
		}
	default:
		a.fail(ctx, c, errs.Invalid("请指定 1–200 条消息，或选择全部已读"))
		return
	}
	if _, err := a.notices.MarkRead(ctx, req); err != nil {
		a.fail(ctx, c, err)
		return
	}
	count, err := a.notices.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: uid})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]int32{"unread": count.GetUnread()})
}
