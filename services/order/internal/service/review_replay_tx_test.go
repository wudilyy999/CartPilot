package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/bytedance/gopkg/cloud/metainfo"
)

// 在短测中使用真实 database/sql 连接池，固定第二条连接已被其他工作占用。
func TestReviewReplayTransaction(t *testing.T) {
	for _, scenario := range []string{"pool-two", "cross-topic-conflict", "status-write-fails", "discard-won"} {
		t.Run(scenario, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				mock.ExpectClose() // 被占用的连接和事务连接各关闭一次。
				mock.ExpectClose()
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			db.SetMaxOpenConns(2)
			occupied, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer occupied.Close()
			router, err := sharding.New([]*sql.DB{db}, 64)
			if err != nil {
				t.Fatal(err)
			}
			s := &Service{router: router}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			ctx = metainfo.WithValue(ctx, "ops-review-actor", "42")
			ctx = metainfo.WithValue(ctx, "ops-review-request", "11f10d67-cb61-4020-8b19-48538cc8d505")
			ctx = metainfo.WithValue(ctx, "ops-review-reason", "b3Bz")
			req := &order.ReviewReplayReq{EventId: "1001", MessageId: "delivery"}
			at := time.UnixMilli(1600000000000).UTC()
			raw, err := json.Marshal(mq.Envelope{EventID: req.EventId, EventType: "review.submitted", OccurredAt: at, Producer: "product", SchemaVersion: 1,
				Data: json.RawMessage(`{"buyer_id":"7","order_no":"O202611130632011230007001207","order_item_id":"1","sku_id":"1","spu_id":"2","shop_id":"3","accepted_at_ms":1600000000000}`)})
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectBegin()
			status := "open"
			if scenario == "discard-won" {
				status = "discarded"
			}
			mock.ExpectQuery("SELECT status,payload FROM mq_dead_letter .* FOR UPDATE").WithArgs("delivery", "1001").
				WillReturnRows(sqlmock.NewRows([]string{"status", "payload"}).AddRow(status, raw))
			if status == "open" {
				// 匹配完整 WHERE：主题、标签或处理状态均不能缩小冲突检查范围。
				mock.ExpectQuery(`WHERE consumer_group='cg_order' AND message_key=BINARY \? AND payload<>BINARY \?\)\z`).WithArgs("1001", raw).
					WillReturnRows(sqlmock.NewRows([]string{"conflict"}).AddRow(scenario == "cross-topic-conflict"))
			}
			writeFailure := errors.New("fixture: dead-letter update rejected")
			if scenario == "pool-two" || scenario == "status-write-fails" {
				ok := sqlmock.NewResult(0, 1)
				mock.ExpectExec("INSERT INTO consumed_message").WillReturnResult(ok)
				mock.ExpectQuery("SELECT i.reviewed_at,o.completed_at .* FOR UPDATE").
					WillReturnRows(sqlmock.NewRows([]string{"reviewed_at", "completed_at"}).AddRow(nil, at))
				mock.ExpectExec("UPDATE order_item_07 SET reviewed_at=").WillReturnResult(ok)
				mock.ExpectExec("INSERT INTO review_projection_receipt").WillReturnResult(ok)
				stateWrite := mock.ExpectExec("UPDATE mq_dead_letter SET status='replayed'")
				if scenario == "pool-two" {
					stateWrite.WillReturnResult(ok)
				} else {
					stateWrite.WillReturnError(writeFailure)
				}
			}
			if scenario == "pool-two" {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			got, err := s.ReplayReviewProjection(ctx, req)
			switch scenario {
			case "pool-two":
				if err != nil || len(got.GetContentFingerprint()) != 64 || db.Stats().WaitCount != 0 {
					t.Fatalf("单个空闲连接应能完成重放，等待次数 %d: %v / %v", db.Stats().WaitCount, got, err)
				}
			case "cross-topic-conflict":
				if got != nil || !errs.Is(err, errs.New(409, "REVIEW_EVENT_PAYLOAD_MISMATCH", "")) {
					t.Fatalf("应在投影前拒绝: %v / %v", got, err)
				}
			case "status-write-fails":
				if got != nil || !errors.Is(err, writeFailure) {
					t.Fatalf("末次写失败应回滚且无成功回执: %v / %v", got, err)
				}
			case "discard-won":
				if got != nil || !errs.Is(err, errs.Conflict("discarded")) {
					t.Fatalf("已弃置应拒绝重放: %v / %v", got, err)
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// 旧版故障可以留下 open 死信和已提交的领域回执；弃置入口必须核对内容。
func TestReviewDiscardHonorsProjectionReceipt(t *testing.T) {
	event := mq.Envelope{EventID: "1001", EventType: "review.submitted", SchemaVersion: 1, OccurredAt: time.Unix(1, 0).UTC(), Data: json.RawMessage(`{}`)}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := sha256.Sum256(raw)
	for _, same := range []bool{true, false} {
		t.Run(fmt.Sprintf("same-content-%t", same), func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				mock.ExpectClose()
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			var console runtime.QueueConsole
			console.RegisterConsumer(db, "cg_order", map[string]string{"vc_review": "submitted"}, nil)
			in, err := json.Marshal(opsapi.QueueRequest{ID: 1, RequestID: "discard-request", Reason: "复核", Review: true})
			if err != nil {
				t.Fatal(err)
			}
			stored := fingerprint
			if !same {
				stored[0] ^= 1
			}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT consumer_group,message_id,.*FOR UPDATE").WithArgs(int64(1)).
				WillReturnRows(sqlmock.NewRows([]string{"consumer_group", "message_id", "message_key", "topic", "tag", "status", "handle_request"}).
					AddRow("cg_order", "delivery", "1001", "vc_review", "submitted", "open", ""))
			mock.ExpectQuery("FROM mq_dead_letter d JOIN review_projection_receipt .*FOR SHARE").WithArgs(int64(1)).
				WillReturnRows(sqlmock.NewRows([]string{"payload", "content_fingerprint"}).AddRow(append(raw, ' '), stored[:]))
			if same {
				mock.ExpectRollback()
			} else {
				mock.ExpectExec("UPDATE mq_dead_letter SET status=").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			_, err = console.Handle(t.Context(), "discard", 42, in)
			if (same && !errs.Is(err, errs.Conflict("replayed"))) || (!same && err != nil) {
				t.Fatalf("回执比对结果错误: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
