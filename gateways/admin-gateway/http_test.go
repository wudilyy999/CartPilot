package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/google/uuid"
)

func TestDecodeRejectsAmbiguousJSONFields(t *testing.T) {
	var input struct {
		Decision string           `json:"decision"`
		Items    []map[string]int `json:"items"`
	}
	for _, body := range []string{
		`{"decision":"approve","decision":"reject"}`,
		`{"Decision":"approve","deci\u0073ion":"reject"}`,
		`{"items":[{"key":1,"KEY":2}]}`,
		`{"items":[{"key":1,"KEY":2}]}`,
		`{"items":[{"key":1} {"key":2}]}`,
		`{"decision":"approve"} {"decision":"reject"}`,
		`{"unexpected":true}`,
	} {
		if err := decode(&request{body: []byte(body)}, &input); !errs.Is(err, errs.Invalid("")) {
			t.Errorf("接受了不合法的请求体 %s：%v", body, err)
		}
	}
	if err := decode(&request{body: []byte(`{"Decision":"approve","items":[{"key":1},{"KEY":2}]}`)}, &input); err != nil || input.Decision != "approve" || len(input.Items) != 2 {
		t.Fatalf("跨对象同名或单个大小写别名错误：%+v / %v", input, err)
	}
}

func TestAuditRetryRenewsClaimAndDoesNotReplaceUnknownOutcome(t *testing.T) {
	for _, cause := range []*errs.Error{rpc.ErrOperationsKey, errs.AccountingBusy} {
		t.Run(cause.Code, func(t *testing.T) {
			a := sqlApp(t)
			key := uuid.NewString()
			newRequest := func() *request {
				raw := httptest.NewRequest(http.MethodPost, "/finance/withdrawals/1/decision", nil)
				return &request{Request: raw, staff: staffIdentity{id: 1, name: "测试"}, id: uuid.NewString()}
			}
			original := newRequest()
			if _, _, err := a.write(original, key, rpcWrite, func(*request) (any, error) {
				return nil, cause
			}); !errs.Is(err, cause) {
				t.Fatalf("未保留可重试的请求：%v", err)
			}
			if _, err := a.db.ExecContext(t.Context(), `UPDATE admin_audit_log SET created_at=UTC_TIMESTAMP(3)-INTERVAL 10 MINUTE WHERE id=?`, original.auditID); err != nil {
				t.Fatal(err)
			}
			started, resume, done := make(chan *request, 1), make(chan struct{}), make(chan error, 1)
			t.Cleanup(func() { close(resume) })
			go func() {
				_, _, err := a.write(newRequest(), key, rpcWrite, func(current *request) (any, error) {
					started <- current
					<-resume
					return nil, context.DeadlineExceeded
				})
				done <- err
			}()
			select {
			case claimed := <-started:
				if claimed.id != original.id || claimed.auditAttempt != original.auditAttempt+1 {
					t.Fatal("重试没有沿用原操作号并认领新尝试")
				}
			case err := <-done:
				t.Fatalf("重试没有进入处理器：%v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("等待重试进入处理器超时")
			}
			if _, _, err := a.write(newRequest(), key, replayableRPCWrite, func(*request) (any, error) {
				t.Error("并发重试覆盖了已认领的尝试")
				return nil, nil
			}); !errs.Is(err, errs.IdempotencyInFlight) {
				t.Fatalf("认领时间应从本次开始计：%v", err)
			}
			if err := original.finishAudit(t.Context(), a.db, original.auditID, "unknown", "OUTCOME_UNKNOWN", 0, nil); !errs.Is(err, errs.IdempotencyInFlight) {
				t.Fatalf("旧尝试不应覆盖新审计：%v", err)
			}
			resume <- struct{}{}
			if err := <-done; !errs.Is(err, errs.OutcomeUnknown) {
				t.Fatalf("下游超时应保留未知结果：%v", err)
			}
			if _, _, err := a.write(newRequest(), key, rpcWrite, func(*request) (any, error) {
				t.Error("已有真正未知结果的审核仍调用了下游")
				return nil, nil
			}); !errs.Is(err, errs.OutcomeUnknown) {
				t.Fatalf("未知结果不应被已回滚的初始尝试覆盖：%v", err)
			}
		})
	}
}

func TestAdminWriteValidatesNewJSONAndReplaysLegacyMySQL(t *testing.T) {
	a := sqlApp(t)
	key := uuid.NewString()
	newRequest := func(body string) *request {
		raw := httptest.NewRequest(http.MethodPost, "/legacy", nil)
		return &request{Request: raw, staff: staffIdentity{id: 1, name: "测试"}, id: uuid.NewString(), body: []byte(body)}
	}
	// 旧请求以最后读到的字段为准。排序后的规范化指纹相同，即使大小写别名的顺序改变。
	old := newRequest(`{"Decision":"approve","decision":"reject"}`)
	status, payload, err := a.write(old, key, rpcWrite, func(r *request) (any, error) {
		var in struct{ Decision string }
		err := json.Unmarshal(r.body, &in)
		return object{"decision": in.Decision}, err
	})
	if status != 200 || string(payload) != `{"decision":"reject"}` || err != nil {
		t.Fatalf("模拟旧请求失败：%d %s %v", status, payload, err)
	}
	replay := newRequest(`{"decision":"reject","Decision":"approve"}`)
	status, payload, err = a.write(replay, key, rpcWrite, func(*request) (any, error) {
		t.Fatal("历史请求重放重新执行了操作")
		return nil, nil
	})
	var replayed struct{ Decision string }
	decodeErr := json.Unmarshal(payload, &replayed)
	if status != 200 || decodeErr != nil || replayed.Decision != "reject" || err != nil || replay.id != old.id {
		t.Fatalf("旧指纹或原审计号发生变化：%d %s %v %s", status, payload, err, replay.id)
	}
	_, _, err = a.write(newRequest(string(replay.body)), uuid.NewString(), rpcWrite, func(r *request) (any, error) {
		var in struct{ Decision string }
		return nil, decode(r, &in)
	})
	if !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("新请求未拒绝重复字段：%v", err)
	}
}
