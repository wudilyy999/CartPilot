package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/google/uuid"
)

// 空 Service 没有订单库。无效审计必须在接触分片或持有死信锁以前返回。
func TestReviewReplayRejectsAuditBeforeStorage(t *testing.T) {
	valid := metainfo.WithValue(t.Context(), "ops-review-actor", "42")
	valid = metainfo.WithValue(valid, "ops-review-request", uuid.NewString())
	valid = metainfo.WithValue(valid, "ops-review-reason", base64.RawStdEncoding.EncodeToString([]byte("复核")))
	for _, tt := range []struct{ name, key, value string }{
		{"actor-missing", "ops-review-actor", ""},
		{"actor-invalid", "ops-review-actor", "-1"},
		{"request-missing", "ops-review-request", ""},
		{"request-invalid", "ops-review-request", "x"},
		{"reason-malformed", "ops-review-reason", "%%%"},
		{"reason-empty", "ops-review-reason", ""},
		{"reason-blank", "ops-review-reason", base64.RawStdEncoding.EncodeToString([]byte("  "))},
		{"reason-too-long", "ops-review-reason", base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat("字", 501)))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := metainfo.DelValue(valid, tt.key)
			if tt.value != "" {
				ctx = metainfo.WithValue(ctx, tt.key, tt.value)
			}
			_, err := (&Service{}).ReplayReviewProjection(ctx, &order.ReviewReplayReq{EventId: "123", MessageId: "original"})
			if !errs.Is(err, errs.Invalid("")) {
				t.Fatalf("期望审计校验错误：%v", err)
			}
		})
	}
}

func TestBuyerReviewEventMatchesOrderAndSurvivesReplay(t *testing.T) {
	f := newCheckout(t)
	ctx := t.Context()
	trade := f.place(t, "buyer-review")
	if err := f.s.markPaid(ctx, trade.TradeNo, "payment-review", trade.PayCents, time.Now()); err != nil {
		t.Fatal(err)
	}
	no := trade.OrderNos[0]
	ref := &order.OrderRef{BuyerId: buyer, OrderNo: no}
	if _, err := f.s.ShipOrder(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ConfirmReceipt(ctx, ref); err != nil {
		t.Fatal(err)
	}
	pending := listAll(t, f.s, "to_review", 50)
	if len(pending) != 1 || pending[0].GetKey() != no {
		t.Fatalf("完成的店铺单应在待评价：%v", pending)
	}
	sum := pending[0].Orders[0]
	line := sum.Lines[0]
	accepted := time.UnixMilli(sum.GetCompletedAtMs()).UTC().Add(time.Minute)
	data := func(uid, item, sku, spu, shop int64, orderNo string, at time.Time) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"buyer_id":"%d","order_item_id":"%d","sku_id":"%d","spu_id":"%d","shop_id":"%d","order_no":%q,"accepted_at_ms":%d}`,
			uid, item, sku, spu, shop, orderNo, at.UnixMilli()))
	}
	event := mq.Envelope{EventID: "1001", EventType: "review.submitted", Producer: "product", SchemaVersion: 1, OccurredAt: accepted,
		Data: data(buyer, line.Id, line.SkuId, line.SpuId, sum.ShopId, no, accepted)}
	for _, invalid := range []json.RawMessage{
		data(buyer+1, line.Id, line.SkuId, line.SpuId, sum.ShopId, no, accepted),
		data(buyer+64, line.Id, line.SkuId, line.SpuId, sum.ShopId, no, accepted),
		data(buyer, line.Id, line.SkuId, line.SpuId, sum.ShopId, trade.OrderNos[1], accepted),
		data(buyer, line.Id+1, line.SkuId, line.SpuId, sum.ShopId, no, accepted),
		data(buyer, line.Id, line.SkuId+1, line.SpuId, sum.ShopId, no, accepted),
		data(buyer, line.Id, line.SkuId, line.SpuId+1, sum.ShopId, no, accepted),
		data(buyer, line.Id, line.SkuId, line.SpuId, sum.ShopId+1, no, accepted),
		data(buyer, line.Id, line.SkuId, line.SpuId, sum.ShopId, no, time.UnixMilli(sum.GetCompletedAtMs()).Add(reviewWindow)),
	} {
		bad := event
		bad.Data = invalid
		if err := f.s.HandleEvent(ctx, bad); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("错配评价事件应进死信：%s，%v", invalid, err)
		}
	}
	shard := f.s.router.ByBuyer(buyer)
	var marked sql.NullTime
	selectMark := shard.SQL(`SELECT reviewed_at FROM {order_item} WHERE id=?`, "order_item")
	if err := shard.DB.QueryRowContext(ctx, selectMark, line.Id).Scan(&marked); err != nil || marked.Valid {
		t.Fatalf("错配事件不能写入订单行：%+v，%v", marked, err)
	}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	db := f.s.router.ByShard(0).DB
	if _, err := db.ExecContext(ctx, `INSERT INTO mq_dead_letter
(consumer_group, message_id, message_key, topic, tag, payload, cause, created_at) VALUES
('cg_order','different-topic',?,'vc_order','submitted',?,'fixture',UTC_TIMESTAMP(3))`, event.EventID, raw); err != nil {
		t.Fatal(err)
	}
	requestID := uuid.NewString()
	audit := metainfo.WithValue(ctx, "ops-review-request", requestID)
	audit = metainfo.WithValue(audit, "ops-review-actor", "42")
	encoded := base64.RawStdEncoding.EncodeToString([]byte("实库复核"))
	audit = metainfo.WithValue(audit, "ops-review-reason", encoded)
	replay := &order.ReviewReplayReq{EventId: event.EventID, MessageId: "different-topic"}
	if _, err := f.s.ReplayReviewProjection(audit, replay); !errs.Is(err, errs.NotFound) {
		t.Fatalf("其他主题记录不能触发评价投影：%v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO mq_dead_letter
(consumer_group, message_id, message_key, topic, tag, payload, cause, created_at) VALUES
('cg_order','review-failed',?,'vc_review','submitted',?,'fixture',UTC_TIMESTAMP(3))`, event.EventID, raw); err != nil {
		t.Fatal(err)
	}
	failures, err := f.s.ListReviewProjectionFailures(ctx, &order.ReviewFailureQuery{EventId: event.EventID})
	if err != nil || len(failures) != 1 || failures[0].MessageId != "review-failed" || len(failures[0].ContentFingerprint) != 64 {
		t.Fatalf("运营只能查询指定事件的投递元数据和内容指纹：%+v / %v", failures, err)
	}
	replay.MessageId = "review-failed"
	if _, err := f.s.ReplayReviewProjection(ctx, replay); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("缺失审计仍重放：%v", err)
	}
	var open bool
	if err := db.QueryRowContext(ctx, "SELECT status='open' AND handled_by IS NULL FROM mq_dead_letter WHERE message_id='review-failed'").Scan(&open); err != nil || !open {
		t.Fatal("审计失败改动了死信", err)
	}
	if err := shard.DB.QueryRowContext(ctx, selectMark, line.Id).Scan(&marked); err != nil || marked.Valid {
		t.Fatal("审计失败改动了订单投影", err)
	}
	t.Run("cross-topic-payload", func(t *testing.T) {
		// 不同主题、已弃置的投递也是该组原键的载荷证据。
		if _, err := db.ExecContext(ctx, `UPDATE mq_dead_letter SET payload=?,status='discarded' WHERE message_id='different-topic'`, append(raw, ' ')); err != nil {
			t.Fatal(err)
		}
		result, err := f.s.ReplayReviewProjection(audit, replay)
		if result != nil || !errs.Is(err, errs.New(409, "REVIEW_EVENT_PAYLOAD_MISMATCH", "")) {
			t.Fatalf("跨主题冲突仍执行了重放: %v / %v", result, err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE mq_dead_letter SET payload=? WHERE message_id='different-topic'", raw); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("rollback-status-write", func(t *testing.T) {
		if _, err := db.ExecContext(ctx, `CREATE TRIGGER reject_review_status BEFORE UPDATE ON mq_dead_letter FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture: reject review status'`); err != nil {
			t.Fatal(err)
		}
		result, err := f.s.ReplayReviewProjection(audit, replay)
		if _, dropErr := db.ExecContext(ctx, "DROP TRIGGER reject_review_status"); dropErr != nil {
			t.Fatal(dropErr)
		}
		if result != nil || err == nil || !strings.Contains(err.Error(), "fixture: reject review status") {
			t.Fatalf("未触发末次写故障: %v / %v", result, err)
		}
		var clean bool
		if err := db.QueryRowContext(ctx, `SELECT status='open' AND handled_by IS NULL
AND NOT EXISTS(SELECT 1 FROM review_projection_receipt WHERE event_id=?)
AND NOT EXISTS(SELECT 1 FROM consumed_message WHERE consumer_group='cg_order' AND message_key=?)
FROM mq_dead_letter WHERE message_id=?`, event.EventID, event.EventID, replay.MessageId).Scan(&clean); err != nil || !clean {
			t.Fatal("死信、消费或回执未回滚", err)
		}
		if err := db.QueryRowContext(ctx, selectMark, line.Id).Scan(&marked); err != nil || marked.Valid {
			t.Fatal("末次写失败后仍有投影", err)
		}
	})
	for range 2 {
		if result, err := f.s.ReplayReviewProjection(audit, replay); err != nil || result.GetContentFingerprint() != failures[0].GetContentFingerprint() {
			t.Fatalf("应能用原事件恢复订单投影：%+v / %v", result, err)
		}
		if err := f.s.HandleEvent(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("legacy-receipt-discard", func(t *testing.T) {
		// 构造旧版投影已提交、处理状态写失败的存量行。
		if _, err := db.ExecContext(ctx, "UPDATE mq_dead_letter SET status='open',handled_by=NULL,handle_request='' WHERE message_id=?", replay.MessageId); err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := db.QueryRowContext(ctx, "SELECT record_id FROM mq_dead_letter WHERE message_id=?", replay.MessageId).Scan(&id); err != nil {
			t.Fatal(err)
		}
		var console runtime.QueueConsole
		console.RegisterConsumer(db, "cg_order", map[string]string{"vc_review": "submitted"}, f.s.HandleEvent)
		input, err := json.Marshal(opsapi.QueueRequest{ID: id, RequestID: uuid.NewString(), Reason: "复核旧单", Review: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := console.Handle(ctx, "discard", 43, input); !errs.Is(err, errs.Conflict("replayed")) {
			t.Fatalf("已投影记录可被弃置: %v", err)
		}
		// 只剩一个可借连接时，已有凭据的重放也要完成并补记原审计。
		db.SetMaxOpenConns(2)
		occupied, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer occupied.Close()
		retry, cancel := context.WithTimeout(audit, 3*time.Second)
		defer cancel()
		if _, err := f.s.ReplayReviewProjection(retry, replay); err != nil {
			t.Fatal(err)
		}
	})
	var tracked bool
	if err := db.QueryRowContext(ctx, "SELECT handled_by=42 AND handle_request=? AND handle_reason='实库复核' FROM mq_dead_letter WHERE message_id='review-failed'", requestID).Scan(&tracked); err != nil || !tracked {
		t.Fatal("重放回执未关联原审计", err)
	}
	t.Run("concurrent-discard-replay", func(t *testing.T) {
		e := event
		e.EventID = "1003"
		payload, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		res, err := db.ExecContext(ctx, `INSERT INTO mq_dead_letter
(consumer_group,message_id,message_key,topic,tag,payload,cause,created_at) VALUES
('cg_order','race',?,'vc_review','submitted',?,'fixture',UTC_TIMESTAMP(3))`, e.EventID, payload)
		if err != nil {
			t.Fatal(err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		var console runtime.QueueConsole
		console.RegisterConsumer(db, "cg_order", map[string]string{"vc_review": "submitted"}, f.s.HandleEvent)
		discardID := uuid.NewString()
		input, err := json.Marshal(opsapi.QueueRequest{ID: id, RequestID: discardID, Reason: "并发弃置", Review: true})
		if err != nil {
			t.Fatal(err)
		}
		race, cancel := context.WithTimeout(audit, 5*time.Second)
		defer cancel()
		target := &order.ReviewReplayReq{EventId: e.EventID, MessageId: "race"}
		start := make(chan struct{})
		replayed, discarded := make(chan error, 1), make(chan error, 1)
		go func() { <-start; _, err := f.s.ReplayReviewProjection(race, target); replayed <- err }()
		go func() { <-start; _, err := console.Handle(race, "discard", 43, input); discarded <- err }()
		close(start)
		replayErr, discardErr := <-replayed, <-discarded
		var status, handled string
		var receipts, consumed int
		if err := db.QueryRowContext(ctx, `SELECT status,handle_request,
(SELECT COUNT(*) FROM review_projection_receipt WHERE event_id=?),
(SELECT COUNT(*) FROM consumed_message WHERE consumer_group='cg_order' AND message_key=?)
FROM mq_dead_letter WHERE record_id=?`, e.EventID, e.EventID, id).Scan(&status, &handled, &receipts, &consumed); err != nil {
			t.Fatal(err)
		}
		switch status {
		case "replayed":
			if replayErr != nil || !errs.Is(discardErr, errs.Conflict(status)) || receipts != 1 || consumed != 1 || handled != requestID {
				t.Fatalf("重放胜出但状态不一致: %v / %v / %d / %d / %s", replayErr, discardErr, receipts, consumed, handled)
			}
		case "discarded":
			if discardErr != nil || !errs.Is(replayErr, errs.Conflict(status)) || receipts != 0 || consumed != 0 || handled != discardID {
				t.Fatalf("弃置胜出但状态不一致: %v / %v / %d / %d / %s", replayErr, discardErr, receipts, consumed, handled)
			}
		default:
			t.Fatalf("并发处理未完成: %s / %v / %v", status, replayErr, discardErr)
		}
	})
	var original int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mq_dead_letter WHERE consumer_group='cg_order' AND message_id='review-failed'`).Scan(&original); err != nil || original != 1 {
		t.Fatalf("重放保留原死信证据：%d / %v", original, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO mq_dead_letter
(consumer_group, message_id, message_key, topic, tag, payload, cause, created_at) VALUES
('cg_order','review-other',?,'vc_review','submitted',?,'fixture',UTC_TIMESTAMP(3))`, event.EventID, append(raw, ' ')); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReplayReviewProjection(audit, replay); !errs.Is(err, errs.New(409, "REVIEW_EVENT_PAYLOAD_MISMATCH", "")) {
		t.Fatalf("同事件号出现不同原载荷时必须拒绝：%v", err)
	}
	consumed := event
	consumed.EventID = "1002"
	if err := f.s.HandleEvent(ctx, consumed); err != nil {
		t.Fatal(err)
	}
	mismatched := consumed
	mismatched.Data = data(buyer, line.Id, line.SkuId+1, line.SpuId, sum.ShopId, no, accepted)
	mismatchedRaw, err := json.Marshal(mismatched)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO mq_dead_letter
(consumer_group, message_id, message_key, topic, tag, payload, cause, created_at) VALUES
('cg_order','wrong-body',?,'vc_review','submitted',?,'fixture',UTC_TIMESTAMP(3))`, mismatched.EventID, mismatchedRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReplayReviewProjection(audit, &order.ReviewReplayReq{EventId: mismatched.EventID, MessageId: "wrong-body"}); !errs.Is(err, errs.Business("REVIEW_EVENT_NOT_REPLAYABLE", "")) {
		t.Fatalf("已消费编号不能为另一个内容签发成功回执：%v", err)
	}
	event.EventID = "review-duplicate"
	event.Data = data(buyer, line.Id, line.SkuId, line.SpuId, sum.ShopId, no, accepted.Add(time.Minute))
	if err := f.s.HandleEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	if err := shard.DB.QueryRowContext(ctx, selectMark, line.Id).Scan(&marked); err != nil || !marked.Valid || !marked.Time.Equal(accepted) {
		t.Fatalf("应当保留第一次受理时间：%+v，%v", marked, err)
	}
	detail, err := f.s.GetOrder(ctx, ref)
	if err != nil || !detail.GetSummary().GetLines()[0].GetReviewed() {
		t.Fatalf("买家订单详情应显示已评价：%+v，%v", detail, err)
	}
	if got := listAll(t, f.s, "to_review", 50); len(got) != 0 {
		t.Fatalf("所有行评价后应退出待评价列表：%v", got)
	}
}
