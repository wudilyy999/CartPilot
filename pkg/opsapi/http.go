// Package opsapi 在服务内部探针端口接收由运营网关签名、绑定服务与内容的调用。
package opsapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/golang-jwt/jwt/v5"
)

const side auth.Side = "ops-internal"
const path = "/internal/ops/"

type Handler func(context.Context, string, int64, []byte) (any, error)

func Dispatch(prefix string, domain, other Handler) Handler {
	return func(ctx context.Context, op string, actor int64, raw []byte) (any, error) {
		if strings.HasPrefix(op, prefix) {
			return domain(ctx, op, actor, raw)
		}
		return other(ctx, op, actor, raw)
	}
}

func fingerprint(operation string, body []byte) string {
	return fmt.Sprintf("%s:%x", operation, sha256.Sum256(body))
}

func Mount(env *config.Env, service string, probes http.Handler, handle Handler) http.Handler {
	if env.String("OPS_PUBLIC_KEY_FILE", "") == "" {
		return probes
	}
	key := env.Secret("OPS_PUBLIC_KEY")
	if err := env.Err(); err != nil {
		panic(err)
	}
	verifier, err := auth.ParsePublicKeys(side, map[string][]byte{"admin": key})
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", probes)
	mux.HandleFunc("POST "+path+"{operation}", func(w http.ResponseWriter, r *http.Request) {
		op := r.PathValue("operation")
		claims, err := verifier.Verify(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil || len(claims.Audience) != 1 || claims.Audience[0] != service {
			http.Error(w, "forbidden", 403)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil || claims.SID != fingerprint(op, body) {
			http.Error(w, "invalid request", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		result, err := handle(ctx, op, claims.UserID(), body)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			e, ok := errs.As(err)
			if !ok {
				slog.ErrorContext(ctx, "运营服务调用失败", "service", service, "operation", op, "err", err)
				e = errs.Degraded(service)
			}
			w.WriteHeader(e.Status)
			result = e
		}
		if err := json.NewEncoder(w).Encode(result); err != nil {
			slog.WarnContext(ctx, "运营响应写入失败", "err", err)
		}
	})
	return mux
}

var client = http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func Call(ctx context.Context, signer *auth.Signer, actor int64, service, addr, op string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	claims := auth.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: strconv.FormatInt(actor, 10), Audience: jwt.ClaimStrings{service}}, Side: side, SID: fingerprint(op, body)}
	token, err := signer.Sign(claims, 20*time.Second)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+path+op, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e errs.Error
		if err := json.NewDecoder(resp.Body).Decode(&e); err != nil || e.Code == "" {
			return errs.Degraded(service)
		}
		e.Status = resp.StatusCode
		return &e
	}
	d := json.NewDecoder(resp.Body)
	d.UseNumber()
	return d.Decode(output)
}
