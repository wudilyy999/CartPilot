package llmgateway

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// Handler 只供已鉴权的内部调用方；不能公开挂载为买家 API。
func (g *Gateway) Handler(secret string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secret == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
			http.Error(w, "UNAUTHENTICATED", 401)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/status" {
			if !g.Available() {
				http.Error(w, "LLM_UNAVAILABLE", 503)
				return
			}
			w.WriteHeader(204)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/routes" {
			v, err := g.Routes(r.Context())
			writeJSON(w, map[string]any{"items": v}, err)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/metering" {
			from, e1 := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
			to, e2 := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
			if e1 != nil || e2 != nil {
				writeJSON(w, nil, errs.Invalid("from、to 须为 RFC3339 时间"))
				return
			}
			v, err := g.Metering(r.Context(), from, to)
			writeJSON(w, map[string]any{"items": v}, err)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/stream" {
			http.NotFound(w, r)
			return
		}
		var req Request
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 600*1024))
		d.DisallowUnknownFields()
		if err := d.Decode(&req); err != nil {
			writeJSON(w, nil, errs.Invalid("模型请求不是合法 JSON"))
			return
		}
		started := false
		_, err := g.Stream(r.Context(), req, func(c Chunk) error {
			if !started {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				started = true
			}
			b, e := json.Marshal(c)
			if e != nil {
				return e
			}
			if _, e = fmt.Fprintf(w, "data: %s\n\n", b); e != nil {
				return e
			}
			return http.NewResponseController(w).Flush()
		})
		if err != nil {
			if !started {
				writeJSON(w, nil, err)
				return
			}
			_, e := fmt.Fprint(w, "data: {\"error\":\"LLM_STREAM_FAILED\"}\n\n")
			if e == nil {
				_ = http.NewResponseController(w).Flush()
			}
			return
		}
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		_, e := fmt.Fprint(w, "data: [DONE]\n\n")
		if e == nil {
			_ = http.NewResponseController(w).Flush()
		}
	})
}

// writeJSON 输出成功结果或 errs.Error 错误体；非 errs.Error 的内部错误统一为 502 LLM_UNAVAILABLE，细节不外泄。
func writeJSON(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	status := 200
	if err != nil {
		e, ok := errs.As(err)
		if !ok {
			e = Unavailable.With("reason", "gateway_error")
			e.Status = 502
		}
		status, v = e.Status, e
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type Client struct {
	BaseURL, Secret string
	HTTP            *http.Client
}

func (c *Client) Stream(ctx context.Context, in Request, emit func(Chunk) error) (*Usage, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.BaseURL, "/")+"/stream", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+c.Secret)
	r.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		// 网关错误体是 errs.Error；无法解析时按网关不可用处理并带上状态码。
		var e errs.Error
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&e); err != nil || e.Code == "" {
			return nil, Unavailable.With("gateway_status", resp.StatusCode)
		}
		e.Status = resp.StatusCode
		return nil, &e
	}
	var usage *Usage
	done := false
	err = ReadSSE(resp.Body, func(data string) error {
		if data == "[DONE]" {
			done = true
			return nil
		}
		var e struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return err
		}
		if e.Error != "" {
			return Unavailable
		}
		var c Chunk
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			return err
		}
		if c.Usage != nil {
			usage = c.Usage
		}
		return emit(c)
	})
	if err != nil {
		return usage, err
	}
	if !done {
		return usage, fmt.Errorf("llm: 网关流中断")
	}
	return usage, ValidateUsage(usage)
}
