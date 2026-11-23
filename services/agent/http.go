package agent

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// StreamHandler 供受信网关转发 SSE。X-Principal 必须由网关认证后覆盖写入。
func (s *Service) StreamHandler(secret string) http.Handler {
	sessions := auth.NewSessions(s.Redis, s.Prefix, auth.Buyer)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secret == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
			http.Error(w, "UNAUTHENTICATED", 401)
			return
		}
		if r.Method != "GET" || !strings.HasPrefix(r.URL.Path, "/internal/runs/") || !strings.HasSuffix(r.URL.Path, "/events") {
			http.NotFound(w, r)
			return
		}
		part := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/internal/runs/"), "/events")
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "INVALID_ARGUMENT", 400)
			return
		}
		var p Principal
		if err := json.Unmarshal([]byte(r.Header.Get("X-Principal")), &p); err != nil {
			http.Error(w, "UNAUTHENTICATED", 401)
			return
		}
		after := r.Header.Get("Last-Event-ID")
		started := false
		canSend := func() bool {
			if p.Role != "buyer" {
				return true
			}
			alive, err := sessions.Alive(r.Context(), p.ID, p.BuyerSessionID)
			if err != nil {
				if r.Context().Err() == nil {
					slog.Error("agent SSE 登录会话检查失败", "run_id", id, "err", err)
					if !started {
						http.Error(w, "SESSION_CHECK_FAILED", 503)
					}
				}
				return false
			}
			if !alive && !started {
				http.Error(w, "UNAUTHENTICATED", 401)
			}
			return alive
		}
		if !canSend() {
			return
		}
		for {
			events, done, err := s.Events(r.Context(), p, id, after, time.Second)
			if err != nil {
				if r.Context().Err() != nil {
					return
				}
				if !started {
					status := 500
					if e, ok := errs.As(err); ok {
						status = e.Status
					}
					http.Error(w, "AGENT_EVENT_ERROR", status)
				} else {
					slog.Error("agent SSE 读取失败", "run_id", id, "err", err)
				}
				return
			}
			if !started {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("X-Accel-Buffering", "no")
			}
			if len(events) == 0 {
				if !canSend() {
					return
				}
			}
			if len(events) == 0 && !done {
				if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
					slog.Info("agent SSE 客户端断开", "err", err)
					return
				}
			}
			for _, e := range events {
				var compact bytes.Buffer
				if err := json.Compact(&compact, e.Data); err != nil {
					slog.Error("agent SSE 事件损坏", "err", err)
					return
				}
				if !canSend() {
					return
				}
				if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", e.ID, e.Type, compact.Bytes()); err != nil {
					slog.Info("agent SSE 客户端断开", "err", err)
					return
				}
				started = true
				after = e.ID
			}
			if err := http.NewResponseController(w).Flush(); err != nil {
				slog.Info("agent SSE flush 失败", "err", err)
				return
			}
			started = true
			if done {
				return
			}
		}
	})
}
