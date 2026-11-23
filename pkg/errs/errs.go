// Package errs 定义对外统一的错误体（docs/platform/03 §4）。
// 领域服务返回 *Error，网关原样转换为 HTTP 响应；其他 error 一律视为 500。
package errs

import (
	"errors"
	"fmt"
	"net/http"
)

type Error struct {
	Status    int            `json:"-"`
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Details   map[string]any `json:"details,omitempty"`
	Retryable bool           `json:"retryable"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// With 返回附带 details 的副本，避免修改共享的哨兵错误。
func (e *Error) With(key string, value any) *Error {
	out := *e
	out.Details = make(map[string]any, len(e.Details)+1)
	for k, v := range e.Details {
		out.Details[k] = v
	}
	out.Details[key] = value
	return &out
}

func New(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// Business 构造 422 业务规则拒绝。
func Business(code, message string) *Error { return New(http.StatusUnprocessableEntity, code, message) }

func Invalid(message string) *Error { return New(http.StatusBadRequest, "INVALID_ARGUMENT", message) }

func InvalidField(field, reason string) *Error {
	return Invalid("参数不正确").With("fields", map[string]string{field: reason})
}

func Conflict(currentStatus string) *Error {
	return New(http.StatusConflict, "CONFLICT", "状态已变化，请刷新后重试").With("current_status", currentStatus)
}

var (
	Unauthenticated     = New(http.StatusUnauthorized, "UNAUTHENTICATED", "请先登录")
	PermissionDenied    = New(http.StatusForbidden, "PERMISSION_DENIED", "没有权限执行该操作")
	AgentScopeDenied    = New(http.StatusForbidden, "AGENT_SCOPE_DENIED", "助手无权执行该操作")
	NotFound            = New(http.StatusNotFound, "NOT_FOUND", "内容不存在")
	IdempotencyReused   = New(http.StatusConflict, "IDEMPOTENCY_KEY_REUSED", "同一请求号对应了不同的内容")
	IdempotencyInFlight = &Error{Status: http.StatusConflict, Code: "IDEMPOTENCY_IN_PROGRESS", Message: "同一请求仍在处理中", Retryable: true}
	VersionMismatch     = New(http.StatusPreconditionFailed, "VERSION_MISMATCH", "内容已被修改，请刷新后重试")
	RateLimited         = &Error{Status: http.StatusTooManyRequests, Code: "RATE_LIMITED", Message: "操作太频繁，请稍后再试", Retryable: true}
	AccountingBusy      = &Error{Status: http.StatusServiceUnavailable, Code: "ACCOUNTING_BUSY", Message: "账务繁忙，本次写入已回滚，请用原请求重试", Retryable: true}
	OutcomeUnknown      = &Error{Status: http.StatusGatewayTimeout, Code: "OUTCOME_UNKNOWN", Message: "结果确认中，请用同一请求查询", Retryable: true}
	MissingIdempotency  = Invalid("缺少 Idempotency-Key 请求头")
)

func Degraded(feature string) *Error {
	return (&Error{Status: http.StatusServiceUnavailable, Code: "DEGRADED", Message: "该功能暂时不可用", Retryable: true}).With("feature", feature)
}

// As 取出错误链中的 *Error。
func As(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}

// Is 按错误码比较，哨兵错误经 With 复制后仍可识别。
func Is(err error, target *Error) bool {
	e, ok := As(err)
	return ok && e.Code == target.Code
}
