// Package rpc 统一 Kitex 服务端与客户端的公共配置（docs/platform/01 §4.2）：
// 业务错误在服务间以 Kitex 业务状态错误传递，code 为 HTTP 状态码，extra 携带稳定的错误码与 details；
// 客户端还原为 *errs.Error，网关可直接输出。其他错误（超时、连接失败）原样上抛。
package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"go.opentelemetry.io/otel/trace"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/kitex/client"
	"github.com/cloudwego/kitex/pkg/connpool"
	"github.com/cloudwego/kitex/pkg/endpoint"
	"github.com/cloudwego/kitex/pkg/kerrors"
	"github.com/cloudwego/kitex/pkg/rpcinfo"
	"github.com/cloudwego/kitex/pkg/transmeta"
	"github.com/cloudwego/kitex/server"
	"github.com/cloudwego/kitex/transport"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func toBiz(e *errs.Error) error {
	extra := map[string]string{"code": e.Code, "retryable": strconv.FormatBool(e.Retryable)}
	if len(e.Details) > 0 {
		b, err := json.Marshal(e.Details)
		if err != nil {
			return err
		}
		extra["details"] = string(b)
	}
	return kerrors.NewBizStatusErrorWithExtra(int32(e.Status), e.Message, extra)
}

func fromBiz(b kerrors.BizStatusErrorIface) error {
	extra := b.BizExtra()
	if b.BizStatusCode() == 504 && extra["rpc_cause"] == "deadline" {
		return errors.Join(kerrors.ErrRPCTimeout, context.DeadlineExceeded)
	}
	e := &errs.Error{Status: int(b.BizStatusCode()), Code: extra["code"], Message: b.BizMessage(), Retryable: extra["retryable"] == "true"}
	if d := extra["details"]; d != "" {
		// 数字保留为 json.Number：按 float64 解码会让超过 2^53 的整数丢精度。
		dec := json.NewDecoder(strings.NewReader(d))
		dec.UseNumber()
		if err := dec.Decode(&e.Details); err != nil {
			return errors.Join(e, err)
		}
	}
	return e
}

// ServerErrors 是服务端中间件：处理器返回的 *errs.Error 转为业务状态错误。
func ServerErrors(next endpoint.Endpoint) endpoint.Endpoint {
	return func(ctx context.Context, req, resp any) error {
		err := next(ctx, req, resp)
		// 服务端定时器可能略早于客户端触发。经 TTHeader 传递稳定的超时语义。
		if errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return kerrors.NewBizStatusErrorWithExtra(504, "上游请求超时", map[string]string{"rpc_cause": "deadline"})
		}
		if e, ok := errs.As(err); ok {
			return toBiz(e)
		}
		return err
	}
}

// serverBizStatus 只随 ServerOptions 挂在带 ServerTTHeaderHandler 的服务端：TTHeader 请求的业务状态错误
// 与 Kitex 处理器直接返回业务错误时一致，挂到 RPCInfo 由响应头回传，调用方据此还原。
// 其他传输没有响应头可携带业务状态，仍按错误返回；未挂 MetaHandler 的服务端不能用它，否则业务错误会变成空结果的成功。
func serverBizStatus(next endpoint.Endpoint) endpoint.Endpoint {
	return func(ctx context.Context, req, resp any) error {
		err := next(ctx, req, resp)
		biz, ok := kerrors.FromBizStatusError(err)
		ri := rpcinfo.GetRPCInfo(ctx)
		if !ok || ri.Config().TransportProtocol()&transport.TTHeader == 0 {
			return err
		}
		ri.Invocation().(rpcinfo.InvocationSetter).SetBizStatusErr(biz)
		return nil
	}
}

// ClientErrors 是客户端中间件：业务状态错误还原为 *errs.Error。
// TTHeader 传回的业务错误挂在 RPCInfo 上，Kitex 在中间件链之后才把它转成返回值，因此调用成功时还要读 RPCInfo。
func ClientErrors(next endpoint.Endpoint) endpoint.Endpoint {
	return func(ctx context.Context, req, resp any) error {
		err := next(ctx, req, resp)
		if err == nil {
			if b := rpcinfo.GetRPCInfo(ctx).Invocation().BizStatusErr(); b != nil {
				return fromBiz(b)
			}
			return nil
		}
		if b, ok := kerrors.FromBizStatusError(err); ok {
			return fromBiz(b)
		}
		return err
	}
}

// ServerOptions 是 Kitex 服务端的公共选项：从 TTHeader 读取调用方超时并据此给处理器 ctx 设截止时间，
// 业务错误经 TTHeader 回传。不带 TTHeader 的旧客户端仍可调用，只是没有超时传递。
func ServerOptions(listener net.Listener) []server.Option {
	return []server.Option{
		server.WithListener(listener),
		server.WithMetaHandler(transmeta.ServerTTHeaderHandler),
		server.WithEnableContextTimeout(true),
		server.WithMiddleware(serverBizStatus),
		server.WithMiddleware(ServerErrors),
		server.WithMiddleware(instrument(trace.SpanKindServer)),
	}
}

// ClientOptions 是 Kitex 客户端的公共选项：TTHeader 传输携带 timeout，本端到时即返回超时错误，
// 服务端处理器同时被取消；业务错误还原为 *errs.Error。
func ClientOptions(hostPort string, timeout time.Duration) []client.Option {
	return []client.Option{
		client.WithHostPorts(hostPort),
		client.WithLongConnection(connpool.IdleConfig{MinIdlePerAddress: 2, MaxIdlePerAddress: 64, MaxIdleGlobal: 128, MaxIdleTimeout: 30 * time.Second}),
		client.WithConnectTimeout(300 * time.Millisecond),
		client.WithTransportProtocol(transport.TTHeader),
		client.WithMetaHandler(transmeta.ClientTTHeaderHandler),
		client.WithRPCTimeout(timeout),
		client.WithMiddleware(instrument(trace.SpanKindClient)),
		client.WithMiddleware(ClientErrors),
	}
}
