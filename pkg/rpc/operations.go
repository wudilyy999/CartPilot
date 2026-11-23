package rpc

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/kitex/pkg/endpoint"
	"github.com/cloudwego/kitex/pkg/rpcinfo"
	"github.com/cloudwego/kitex/server"

	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

const (
	operationsKeyMeta   = "voyacart-operations-key"
	buyerKeyMeta        = "voyacart-buyer-service-key"
	agentEffectsKeyMeta = "voyacart-agent-effects-key"
)

var ErrOperationsKey = &errs.Error{
	Status: http.StatusServiceUnavailable, Code: "OPERATIONS_RPC_UNAVAILABLE",
	Message: "运营服务暂时不可用，请用原请求重试", Retryable: true,
}

var ErrBuyerKey = &errs.Error{
	Status: http.StatusServiceUnavailable, Code: "BUYER_RPC_UNAVAILABLE",
	Message: "订单与评价服务暂时不可用，请用原请求重试", Retryable: true,
}

func ValidateOperationsKey(key []byte) error {
	decoded, err := hex.DecodeString(string(key))
	if err != nil || len(decoded) != 32 {
		return errors.New("内部密钥须包含 32 字节的十六进制值")
	}
	return nil
}

// DistinctKeys 检查同一进程中的用途隔离，空值表示可选能力未启用。
func DistinctKeys(keys ...string) bool {
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		normalized := strings.ToLower(key)
		if seen[normalized] {
			return false
		}
		seen[normalized] = true
	}
	return true
}

func LoadOperationsKey(env *config.Env, name string) (string, error) {
	key := env.Secret(name)
	if err := env.Err(); err != nil {
		return "", err
	}
	if err := ValidateOperationsKey(key); err != nil {
		return "", fmt.Errorf("VC_%s_FILE: %w", name, err)
	}
	return string(key), nil
}

func WithOperationsKey(ctx context.Context, key string) context.Context {
	return metainfo.WithValue(ctx, operationsKeyMeta, key)
}

// RequireOperationsKey 放在 ServerOptions 的错误映射之后，保护仅允许运营网关调用的方法。
func RequireOperationsKey(key string, methods ...string) server.Option {
	return requireMethodKey(operationsKeyMeta, key, ErrOperationsKey, methods)
}

// WithBuyerKey 仅用于买家网关和商品服务代已验证买家读取订单行或提交评价。
func WithBuyerKey(ctx context.Context, key string) context.Context {
	return metainfo.WithValue(ctx, buyerKeyMeta, key)
}

func RequireBuyerKey(key string, methods ...string) server.Option {
	return requireMethodKey(buyerKeyMeta, key, ErrBuyerKey, methods)
}

var ErrAgentEffectsKey = &errs.Error{
	Status: http.StatusServiceUnavailable, Code: "AGENT_EFFECTS_RPC_UNAVAILABLE",
	Message: "助手交易服务暂时不可用", Retryable: true,
}

func WithAgentEffectsKey(ctx context.Context, key string) context.Context {
	return metainfo.WithValue(ctx, agentEffectsKeyMeta, key)
}

func RequireAgentEffectsKey(key string, methods ...string) server.Option {
	return requireMethodKey(agentEffectsKeyMeta, key, ErrAgentEffectsKey, methods)
}

func requireMethodKey(meta, key string, denied error, methods []string) server.Option {
	return server.WithMiddleware(func(next endpoint.Endpoint) endpoint.Endpoint {
		return func(ctx context.Context, req, resp any) error {
			if slices.Contains(methods, rpcinfo.GetRPCInfo(ctx).Invocation().MethodName()) {
				provided, _ := metainfo.GetValue(ctx, meta)
				if key == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(key)) != 1 {
					return denied
				}
			}
			return next(ctx, req, resp)
		}
	})
}

func WithMerchantKey(ctx context.Context, key string) context.Context {
	return metainfo.WithValue(ctx, "voyacart-merchant-service-key", key)
}

var ErrMerchantKey = errs.Degraded("merchant_rpc")

func RequireMerchantKey(key string, methods ...string) server.Option {
	return requireMethodKey("voyacart-merchant-service-key", key, ErrMerchantKey, methods)
}

func OrderReviewReplayAccess(key string) server.Option {
	return RequireOperationsKey(key, "ReplayReviewProjection")
}

func MerchantProductAccess(key string) server.Option {
	return RequireMerchantKey(key, "ListShopReviews", "WriteShopReview", "ListFlashCandidates")
}
func FlashOperationsAccess(key string) server.Option {
	return RequireOperationsKey(key, "ListSessionRegistrations", "DecideFlash")
}
