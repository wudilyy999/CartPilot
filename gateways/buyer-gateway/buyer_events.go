package main

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/sse"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/pkg/buyerevents"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func parseStreamID(s string) ([2]uint64, error) {
	var id [2]uint64
	first, second, _ := strings.Cut(s, "-")
	for i, raw := range []string{first, second} {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || strconv.FormatUint(n, 10) != raw {
			return id, errs.InvalidField("Last-Event-ID", "通知游标不合法")
		}
		id[i] = n
	}
	return id, nil
}

func (a *appState) buyerEvents(ctx context.Context, c *app.RequestContext) {
	saved := string(c.GetHeader("Last-Event-ID"))
	var cursor [2]uint64
	if saved != "" {
		id, err := parseStreamID(saved)
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		cursor = id
	}
	if a.eventsRDB == nil {
		a.fail(ctx, c, errs.Degraded("buyer_events"))
		return
	}
	if a.eventCount.Add(1) > a.eventLimit {
		a.eventCount.Add(-1)
		c.Header("Retry-After", "5")
		a.fail(ctx, c, errs.RateLimited)
		return
	}
	defer a.eventCount.Add(-1)

	who := current(c)
	key := buyerevents.Key(a.prefix, who.uid)
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(a.streamCtx, cancel)
	defer stop()
	defer cancel()
	checkSession := func() error {
		alive, err := a.sessions.Alive(ctx, who.uid, who.sid)
		if err != nil {
			return err
		}
		if !alive {
			return errs.Unauthenticated
		}
		return nil
	}
	after, reset, err := a.buyerEventsStart(ctx, key, saved, cursor)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if err := checkSession(); err != nil {
		a.fail(ctx, c, err)
		return
	}
	setSSEHeaders(c)
	w := sse.NewWriter(c)
	if reset {
		if err := w.WriteEvent(after, "reset", []byte(`{"type":"reset"}`)); err != nil {
			return
		}
	} else if err := w.WriteComment(" ping"); err != nil {
		return
	}
	for ctx.Err() == nil {
		streams, err := a.eventsRDB.XRead(ctx, &redis.XReadArgs{
			Streams: []string{key, after}, Count: 100, Block: 15 * time.Second,
		}).Result()
		if ctx.Err() != nil {
			return
		}
		if err != nil && !errors.Is(err, redis.Nil) {
			a.log.WarnContext(ctx, "买家通知流读失败", "err", err)
			return
		}
		if errors.Is(err, redis.Nil) {
			if err := checkSession(); err != nil {
				if !errors.Is(err, errs.Unauthenticated) {
					a.log.WarnContext(ctx, "通知流会话检查失败", "err", err)
				}
				return
			}
			if err := w.WriteComment(" ping"); err != nil {
				return
			}
			continue
		}
		for _, stream := range streams {
			for _, m := range stream.Messages {
				after = m.ID
				id, err := parseStreamID(m.ID)
				if err != nil {
					a.log.ErrorContext(ctx, "买家通知流返回错误游标", "err", err)
					return
				}
				if id[0] < uint64(time.Now().UnixMilli()-buyerevents.RetentionMS) {
					continue
				}
				typ, _ := m.Values["type"].(string)
				if typ != "message.created" && typ != "message.read" && typ != "proposal.updated" {
					a.log.ErrorContext(ctx, "买家通知流事件类型不正确", "event_id", m.ID)
					return
				}
				if err := checkSession(); err != nil {
					if !errors.Is(err, errs.Unauthenticated) {
						a.log.WarnContext(ctx, "通知流会话检查失败", "err", err)
					}
					return
				}
				if err := w.WriteEvent(m.ID, typ, []byte(`{"type":`+strconv.Quote(typ)+`}`)); err != nil {
					return
				}
			}
		}
	}
}

// 启动时记录最后一条有效事件。刷新手势和历史游标过期都重新读取本人数据，不重放历史正文。
func (a *appState) buyerEventsStart(ctx context.Context, key, saved string, cursor [2]uint64) (string, bool, error) {
	oldest := strconv.FormatInt(time.Now().UnixMilli()-buyerevents.RetentionMS, 10) + "-0"
	first, err := a.eventsRDB.XRangeN(ctx, key, oldest, "+", 1).Result()
	if err != nil {
		return "", false, err
	}
	last, err := a.eventsRDB.XRevRangeN(ctx, key, "+", oldest, 1).Result()
	if err != nil {
		return "", false, err
	}
	if len(last) == 0 {
		return "0-0", saved != "0-0", nil
	}
	if saved == "" || len(first) == 0 {
		return last[0].ID, true, nil
	}
	minID, err := parseStreamID(first[0].ID)
	if err != nil {
		return "", false, err
	}
	maxID, err := parseStreamID(last[0].ID)
	if err != nil {
		return "", false, err
	}
	if slices.Compare(cursor[:], maxID[:]) > 0 || (saved != "0-0" && slices.Compare(cursor[:], minID[:]) < 0) {
		return last[0].ID, true, nil
	}
	return saved, false, nil
}
