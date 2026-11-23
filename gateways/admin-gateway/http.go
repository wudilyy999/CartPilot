package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/gatewayobserve"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/trace"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sync/singleflight"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentmetricsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm/llmservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderopsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userlookupservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idempotency"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/google/uuid"
)

const prefix = "/api/admin/v1"

type app struct {
	settingsRedis  redis.Cmdable
	redisPrefix    string
	llmOpsAddr     string
	opsServices    map[string]string
	dashboardReads singleflight.Group
	db             *sql.DB
	log            *slog.Logger
	proxies        []netip.Prefix
	identity
	operationsKey   string
	arbitrationKey  string
	orderLookupKey  string
	agentMetricsKey string
	agentMetrics    agentmetricsservice.Client
	reviewReplayKey string
	reviewKey       string
	flashOpsKey     string
	merchant        merchantservice.Client
	product         productmanageservice.Client
	marketing       marketingservice.Client
	order           orderservice.Client
	orderOps        orderopsservice.Client
	buyerLookup     userlookupservice.Client
	payment         paymentservice.Client
	aftersale       aftersaleservice.Client
	settlement      settlementservice.Client
	llm             llmservice.Client
	notify          notifyservice.Client
}

type object = map[string]any

type request struct {
	auditID      int64
	auditAttempt int64
	resultCode   string
	allFailed    bool
	*http.Request
	q                                         store.Querier
	staff                                     staffIdentity
	body                                      []byte
	refs                                      []string
	id, ip, permission, target, route, reason string
}

func (r *request) recordBatch(total, failed int) {
	if failed == 0 {
		return
	}
	r.resultCode = "PARTIAL_FAILURE"
	if failed == total {
		r.resultCode = "BATCH_FAILED"
		r.allFailed = true
	}
}

type action func(*request) (any, error)

type mode uint8

const (
	read mode = iota
	localWrite
	rpcWrite
	replayableRPCWrite
	authWrite
)

type measuredResponse struct {
	http.ResponseWriter
	code int
}

func (w *measuredResponse) WriteHeader(status int) {
	w.code = status
	w.ResponseWriter.WriteHeader(status)
}

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern, permission string, m mode, fn action) {
		method, path, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(method+" "+prefix+path, func(w http.ResponseWriter, r *http.Request) {
			ctx, finish := observe.Begin(r.Context(), "http", pattern, trace.SpanKindServer)
			measured := &measuredResponse{ResponseWriter: w, code: 200}
			a.serve(measured, r.WithContext(ctx), m, permission, pattern, fn)
			finish(gatewayobserve.HTTPResult(measured.code))
		})
	}
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := a.db.PingContext(ctx); err != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	route("POST /auth/sessions", "auth:login", authWrite, a.login)
	route("POST /auth/sessions/refresh", "auth:refresh", authWrite, a.refresh)
	route("DELETE /auth/sessions/current", "auth:logout", localWrite, a.logout)
	route("GET /me", "", read, func(r *request) (any, error) {
		return object{"staff": object{"id": sid(r.staff.id), "name": r.staff.name, "title": r.staff.title}, "permissions": r.staff.permissions}, nil
	})
	route("GET /system/staff", "system:staff:view", read, a.listStaff)
	route("POST /system/staff", "system:staff:edit", localWrite, a.saveStaff)
	route("PUT /system/staff/{id}", "system:staff:edit", localWrite, a.saveStaff)
	route("POST /system/staff/{id}/disable", "system:staff:edit", localWrite, a.setStaffStatus(false))
	route("POST /system/staff/{id}/enable", "system:staff:edit", localWrite, a.setStaffStatus(true))
	route("GET /system/roles", "system:staff:view", read, a.listRoles)
	route("POST /system/roles", "system:role:edit", localWrite, a.saveRole)
	route("PUT /system/roles/{id}", "system:role:edit", localWrite, a.saveRole)
	route("GET /system/permissions", "system:staff:view", read, a.listPermissions)
	route("GET /system/audit-logs", "system:audit:view", read, a.listAudit)
	a.domainRoutes(route)
	a.marketingRoutes(route)
	a.reviewRoutes(route)
	a.messageRoutes(route)
	a.categoryRoutes(route)
	a.switchRoutes(route)
	a.riskRoutes(route)
	a.aiRoutes(route)
	route("GET /dashboard/todos", "dashboard:view", read, a.listTodos)
	route("POST /dashboard/todos", "dashboard:todo:edit", localWrite, a.createTodo)
	route("POST /dashboard/todos/{id}/complete", "dashboard:todo:edit", localWrite, a.completeTodo)
	route("GET /dashboard/realtime", "dashboard:view", read, a.dashboard)
	mux.HandleFunc(prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		a.respond(w, uuid.NewString(), errs.NotFound.Status, nil, errs.NotFound)
	})
	return mux
}

func (a *app) serve(w http.ResponseWriter, raw *http.Request, m mode, permission, route string, fn action) {
	ctx, cancel := context.WithTimeout(raw.Context(), 15*time.Second)
	defer cancel()
	raw = raw.WithContext(ctx)
	r := &request{Request: raw, q: a.db, id: uuid.NewString(), permission: permission, route: route, target: strings.TrimPrefix(raw.URL.EscapedPath(), prefix)}
	r.ip = a.clientIP(raw)
	if len(r.target) > 255 || urlTargetInvalid.MatchString(r.target) {
		r.target = strings.SplitN(route, " ", 2)[1]
	}
	var opErr error
	if m != authWrite {
		r.staff, opErr = a.authenticate(r.Context(), raw.Header.Get("Authorization"))
		if opErr == nil && permission != "" && permission != "auth:logout" && !r.staff.allows(permission) {
			opErr = errs.PermissionDenied
		}
	}
	var key string
	if opErr == nil && m != read {
		k, err := uuid.Parse(raw.Header.Get("Idempotency-Key"))
		if err != nil || k.Variant() != uuid.RFC4122 || (k.Version() != 4 && k.Version() != 7) || len(raw.Header.Get("Idempotency-Key")) != 36 {
			opErr = errs.InvalidField("Idempotency-Key", "需要 UUIDv7 或前端生成的 UUIDv4")
		} else {
			key = k.String()
			r.body, err = io.ReadAll(http.MaxBytesReader(w, raw.Body, 32<<10))
			if err != nil {
				opErr = errs.Invalid("请求体超过大小限制或无法读取")
			}
		}
	}
	if opErr != nil {
		if m != read {
			ctx, cancel := auditContext(r.Context())
			defer cancel()
			if _, err := r.insertAudit(ctx, a.db, "failed", errorCode(opErr), "", ""); err != nil {
				a.log.Error("无法记录拒绝的运营请求", "request_id", r.id, "err", err)
				if !errs.Is(opErr, errs.Unauthenticated) && !errs.Is(opErr, errs.PermissionDenied) {
					opErr = err
				}
			}
		}
		a.respond(w, r.id, 0, nil, opErr)
		return
	}
	if m == read || m == authWrite {
		out, err := fn(r)
		if m == authWrite && err != nil {
			if _, business := errs.As(err); !business {
				ctx, cancel := auditContext(r.Context())
				defer cancel()
				if auditErr := r.auditAuth(ctx, a.db, err); auditErr != nil {
					a.log.Error("无法记录认证内部错误", "request_id", r.id, "err", auditErr)
				}
			}
		}
		a.respond(w, r.id, 0, out, err)
		return
	}

	status, payload, err := a.write(r, key, m, fn)
	if err != nil {
		a.respond(w, r.id, 0, nil, err)
		return
	}
	a.respond(w, r.id, status, json.RawMessage(payload), nil)
}

// 仅在 TCP 对端是已配置代理时使用代理链，并从右往左选择第一个不可信置入方。
func (a *app) clientIP(r *http.Request) string {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	client := peer.Addr().Unmap().WithZone("")
	chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(chain) - 1; i >= 0; i-- {
		trusted := false
		for _, p := range a.proxies {
			if p.Contains(client) {
				trusted = true
				break
			}
		}
		if !trusted {
			break
		}
		hop, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
		if err != nil || hop.Zone() != "" {
			break
		}
		client = hop.Unmap()
	}
	return client.String()
}

var urlTargetInvalid = regexp.MustCompile(`[^/a-zA-Z0-9_.:-]`)

func (a *app) respond(w http.ResponseWriter, requestID string, status int, out any, err error) {
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		e, ok := errs.As(err)
		if !ok {
			a.log.Error("运营请求失败", "request_id", requestID, "err", err)
			e = errs.New(500, "INTERNAL", "服务暂不可用")
		}
		status = e.Status
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "900")
		}
		out = errorPayload(e, requestID)
	} else if status == 0 {
		status = http.StatusOK
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(out); err != nil {
		a.log.Error("写入运营响应失败", "request_id", requestID, "err", err)
	}
}

func errorPayload(e *errs.Error, id string) any {
	return struct {
		*errs.Error
		RequestID string `json:"request_id"`
	}{e, id}
}

func decode(r *request, v any) error {
	// 只在实际解码新操作时检查原始对象，重放仍使用已保存的指纹与结果。
	raw := json.NewDecoder(bytes.NewReader(r.body))
	raw.UseNumber()
	if err := validateJSONFields(raw); err != nil {
		return errs.Invalid("请求体格式不正确或含重复字段")
	}
	d := json.NewDecoder(bytes.NewReader(r.body))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil || d.Decode(new(any)) != io.EOF {
		return errs.Invalid("请求体格式不正确")
	}
	return nil
}

func validateJSONFields(d *json.Decoder) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			name, err := d.Token()
			if err != nil {
				return err
			}
			// encoding/json 匹配结构体字段时使用 Unicode 简单折叠。
			key := strings.Map(func(r rune) rune {
				for {
					next := unicode.SimpleFold(r)
					if next <= r {
						return next
					}
					r = next
				}
			}, name.(string))
			if seen[key] {
				return errs.Invalid("请求体含重复字段")
			}
			seen[key] = true
			if err := validateJSONFields(d); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for d.More() {
			if err := validateJSONFields(d); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = d.Token()
	return err
}

func sid(id int64) string { return strconv.FormatInt(id, 10) }

func parseID(value, field string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 || sid(id) != value {
		return 0, errs.InvalidField(field, "需要正整数 ID 字符串")
	}
	return id, nil
}

func listIDs(values []string, field string, min, max int) ([]int64, error) {
	if len(values) < min || len(values) > max {
		return nil, errs.InvalidField(field, fmt.Sprintf("需要 %d 到 %d 个 ID", min, max))
	}
	out := make([]int64, 0, len(values))
	seen := make(map[int64]bool, len(values))
	for _, raw := range values {
		id, err := parseID(raw, field)
		if err != nil || seen[id] {
			return nil, errs.InvalidField(field, "含无效或重复 ID")
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
func stampMS(ms int64) string  { return stamp(time.UnixMilli(ms)) }

type page struct{ number, size int }

func paging(r *request) (page, error) {
	p := page{1, 20}
	for name, dest := range map[string]*int{"page": &p.number, "page_size": &p.size} {
		raw := r.URL.Query().Get(name)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 10000 {
			return p, errs.InvalidField(name, "分页值不合法")
		}
		*dest = n
	}
	if p.size > 100 || p.number*p.size > 10000 {
		return p, errs.Invalid("分页超出范围，请缩小查询条件")
	}
	return p, nil
}

func (p page) offset() int { return (p.number - 1) * p.size }
func (p page) result(items []object, total int64) object {
	return object{"items": items, "total": total, "page": p.number, "page_size": p.size}
}

func unavailable(feature string) action {
	return func(*request) (any, error) { return nil, errs.Degraded(feature) }
}

// 跨服务写入遇到非业务错误时，不能判断远端是否已提交；保留同键记录，防止重复发券、重复审核等。
func (a *app) write(r *request, key string, m mode, fn action) (int, []byte, error) {
	fingerprint := idempotency.Fingerprint(r.Method, r.URL.Path+"?"+r.URL.Query().Encode(), r.body)
	id, err := r.insertAudit(r.Context(), a.db, "pending", "", key, fingerprint)
	r.auditAttempt = 1
	unconfirmed := false
	if store.IsDuplicate(err) {
		var existing, result, originalID, code string
		var stale bool
		var attempt int64
		var status sql.NullInt16
		var response []byte
		err = a.db.QueryRowContext(r.Context(), `SELECT id,fingerprint,result,request_id,code,http_status,response,attempt,
TIMESTAMPDIFF(SECOND,COALESCE(attempt_at,created_at),UTC_TIMESTAMP(3))>45 FROM admin_audit_log WHERE actor_id=? AND idem_key=?`,
			r.staff.id, key).Scan(&id, &existing, &result, &originalID, &code, &status, &response, &attempt, &stale)
		if err != nil {
			return 0, nil, err
		}
		if fingerprint != existing {
			return 0, nil, errs.IdempotencyReused
		}
		r.id = originalID
		switch {
		case result == "pending" && !stale:
			return 0, nil, errs.IdempotencyInFlight
		case result == "unknown" || result == "pending":
			// 下游明确拒绝或回滚时可沿用原操作号，其他不确定结果沿用各接口恢复策略。
			unconfirmed = result != "unknown" || !knownNotApplied(code)
			if m != replayableRPCWrite && unconfirmed {
				return 0, nil, unknownWrite()
			}
			n, err := store.Affected(a.db.ExecContext(r.Context(), `UPDATE admin_audit_log
SET result='pending',attempt=attempt+1,attempt_at=UTC_TIMESTAMP(3) WHERE id=? AND result=? AND code=? AND attempt=?`, id, result, code, attempt))
			if err != nil {
				return 0, nil, err
			}
			if n != 1 {
				return 0, nil, errs.IdempotencyInFlight
			}
			r.auditAttempt = attempt + 1
		default:
			if status.Int16 >= 400 {
				var body struct{ errs.Error }
				if err := json.Unmarshal(response, &body); err != nil {
					return 0, nil, err
				}
				body.Status = int(status.Int16)
				return 0, nil, &body.Error
			}
			return int(status.Int16), response, nil
		}
	}
	if err != nil {
		return 0, nil, err
	}
	r.auditID = id
	var payload []byte
	execute := func(q store.Querier) error {
		r.q = q
		out, err := fn(r)
		if err != nil {
			return err
		}
		payload, err = json.Marshal(out)
		if err != nil {
			return err
		}
		ctx, cancel := auditContext(r.Context())
		defer cancel()
		result := "succeeded"
		if r.allFailed {
			result = "failed"
		}
		return r.finishAudit(ctx, q, id, result, r.resultCode, http.StatusOK, payload)
	}
	if m == localWrite {
		err = store.Tx(r.Context(), a.db, func(tx *sql.Tx) error { return execute(tx) })
	} else {
		err = execute(a.db)
	}
	if err == nil {
		return http.StatusOK, payload, nil
	}
	ctx, cancel := auditContext(r.Context())
	defer cancel()
	if e, ok := errs.As(err); ok && !unconfirmed && knownNotApplied(e.Code) {
		if auditErr := r.finishAudit(ctx, a.db, id, "unknown", e.Code, 0, nil); auditErr == nil {
			return 0, nil, err
		} else {
			err = errors.Join(err, auditErr)
		}
	}
	if e, ok := errs.As(err); ok && e.Status < 500 {
		payload, marshalErr := json.Marshal(errorPayload(e, r.id))
		if marshalErr == nil {
			if auditErr := r.finishAudit(ctx, a.db, id, "failed", e.Code, e.Status, payload); auditErr == nil {
				return 0, nil, e
			} else {
				err = errors.Join(err, auditErr)
			}
		} else {
			err = errors.Join(err, marshalErr)
		}
	}
	a.log.Error("运营写入结果待核实", "request_id", r.id, "audit_id", id, "err", err)
	if finishErr := r.finishAudit(ctx, a.db, id, "unknown", "OUTCOME_UNKNOWN", 0, nil); finishErr != nil {
		a.log.Error("无法更新运营审计", "request_id", r.id, "err", finishErr)
	}
	return 0, nil, unknownWrite()
}

func knownNotApplied(code string) bool {
	return code == rpc.ErrOperationsKey.Code || code == errs.AccountingBusy.Code
}

func unknownWrite() *errs.Error {
	return errs.New(504, "OUTCOME_UNKNOWN", "操作结果待核实，请勿另换请求号重试")
}
func errorCode(err error) string {
	if e, ok := errs.As(err); ok {
		return e.Code
	}
	return "INTERNAL"
}

func auditContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
}

func (r *request) insertAudit(ctx context.Context, q store.Querier, result, code, key, fingerprint string) (int64, error) {
	res, err := q.ExecContext(ctx, `INSERT INTO admin_audit_log(actor_id,actor,permission,target,summary,ip,request_id,result,code,idem_key,fingerprint)
VALUES(?,?,?,?,?,?,?,?,?,NULLIF(?,''),NULLIF(?,''))`, r.staff.id, r.staff.name, r.permission, r.target, r.route, r.ip, r.id, result, code, key, fingerprint)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *request) finishAudit(ctx context.Context, q store.Querier, id int64, result, code string, status int, body []byte) error {
	var refs []byte
	if len(r.refs) > 0 {
		var err error
		refs, err = json.Marshal(r.refs)
		if err != nil {
			return err
		}
	}
	n, err := store.Affected(q.ExecContext(ctx, `UPDATE admin_audit_log SET result=?,code=?,reason=?,target_refs=?,http_status=NULLIF(?,0),response=?
WHERE id=? AND result='pending' AND attempt=?`, result, code, r.reason, refs, status, body, id, r.auditAttempt))
	if err != nil {
		return err
	}
	if n != 1 {
		return errs.IdempotencyInFlight
	}
	return nil
}

// persistIntent 先登记变更原因和全部目标，以便中断后按审计请求号核对。
func (r *request) persistIntent() error {
	refs, err := json.Marshal(r.refs)
	if err != nil {
		return err
	}
	n, err := store.Affected(r.q.ExecContext(r.Context(), `UPDATE admin_audit_log SET reason=?,target_refs=? WHERE id=? AND result='pending' AND attempt=?`,
		r.reason, refs, r.auditID, r.auditAttempt))
	if err != nil || n != 0 {
		return err
	}
	// 同一原请求重试时意图可能完全相同，MySQL 会报告零变更。
	var owned bool
	if err := r.q.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM admin_audit_log WHERE id=? AND result='pending' AND attempt=?)`, r.auditID, r.auditAttempt).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return errs.IdempotencyInFlight
	}
	return nil
}
