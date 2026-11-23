package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const agentCheckoutPrefix = "agent-checkout:"

func (s *Service) ExecuteAgentCheckout(ctx context.Context, req *order.AgentCheckoutReq) (*order.AgentCheckoutReceipt, error) {
	ref := req.GetRef()
	if ref.GetBuyerId() <= 0 || ref.GetProposalId() <= 0 || req.GetSessionId() == "" ||
		req.GetVersion() == "" || len(req.GetFingerprint()) != 64 {
		return nil, errs.Invalid("提交订单预览参数不正确")
	}
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	// 交易请求号只在 order 内生成，公开下单的调用方无法预填同一个键。
	var nonce [16]byte
	rand.Read(nonce[:])
	requestKey := agentCheckoutPrefix + hex.EncodeToString(nonce[:])
	db := s.router.ByBuyer(ref.GetBuyerId()).DB
	_, err := db.ExecContext(ctx, `INSERT INTO order_agent_checkout_receipt(buyer_id,proposal_id,fingerprint,request_key,status) VALUES (?,?,?,?,'processing')`,
		ref.GetBuyerId(), ref.GetProposalId(), req.GetFingerprint(), requestKey)
	if store.IsDuplicate(err) {
		var fingerprint string
		if err := db.QueryRowContext(ctx, `SELECT fingerprint FROM order_agent_checkout_receipt WHERE buyer_id=? AND proposal_id=?`,
			ref.GetBuyerId(), ref.GetProposalId()).Scan(&fingerprint); err != nil {
			return nil, err
		}
		if fingerprint != req.GetFingerprint() {
			return nil, errs.IdempotencyReused
		}
		return s.GetAgentCheckoutReceipt(ctx, ref)
	}
	if err != nil {
		return nil, err
	}
	result, err := s.submitCheckout(ctx, &order.PlaceOrderReq{
		BuyerId: ref.GetBuyerId(), IdempotencyKey: requestKey,
		SessionId: req.GetSessionId(), Version: req.GetVersion(),
	}, checkoutTTL) // 认领覆盖剩余会话寿命，执行期间同一会话没有可被覆盖的窗口。
	if err == nil {
		return &order.AgentCheckoutReceipt{Status: "executed", TradeNo: new(result.GetTrade().GetTradeNo())}, nil
	}
	// 有多重错误时，撤销或释放也可能失败。保留 processing，只有查到交易单才确认执行成功。
	var joined interface{ Unwrap() []error }
	e, ok := errs.As(err)
	if !ok || errors.As(err, &joined) {
		return nil, err
	}
	switch e.Code {
	case "VERSION_MISMATCH", "CHECKOUT_EXPIRED", "CHECKOUT_SUBMITTED", "IDEMPOTENCY_IN_PROGRESS",
		"PRICE_CHANGED", "ADDRESS_CHANGED", "ADDRESS_REQUIRED", "NOT_FOUND",
		"INVENTORY_INSUFFICIENT", "ITEM_UNAVAILABLE", "QUANTITY_EXCEEDED", "REGION_UNDELIVERABLE", "COUPON_UNAVAILABLE":
		// 已确认未成单，仍须留下终态供原请求超时后的只读核对。
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, err := db.ExecContext(saveCtx, `UPDATE order_agent_checkout_receipt SET status='stale',message=? WHERE buyer_id=? AND proposal_id=?`,
			e.Message, ref.GetBuyerId(), ref.GetProposalId())
		if err != nil {
			return nil, err
		}
		return &order.AgentCheckoutReceipt{Status: "stale", Message: &e.Message}, nil
	default:
		return nil, err
	}
}

func (s *Service) GetAgentCheckoutReceipt(ctx context.Context, ref *order.AgentCheckoutRef) (*order.AgentCheckoutReceipt, error) {
	shard := s.router.ByBuyer(ref.GetBuyerId())
	var out order.AgentCheckoutReceipt
	var message, requestKey string
	err := shard.DB.QueryRowContext(ctx, `SELECT status,message,request_key FROM order_agent_checkout_receipt WHERE buyer_id=? AND proposal_id=?`,
		ref.GetBuyerId(), ref.GetProposalId()).Scan(&out.Status, &message, &requestKey)
	if errors.Is(err, sql.ErrNoRows) {
		return &order.AgentCheckoutReceipt{Status: "not_found"}, nil
	}
	if err != nil {
		return nil, err
	}
	if out.Status == "stale" {
		out.Message = &message
		return &out, nil
	}
	// 唯一交易记录和订单、outbox 同一事务提交，查到它才可宣布已下单。
	result, err := s.findByRequest(ctx, shard.DB, shard.Table("trade"), ref.GetBuyerId(), requestKey)
	if err != nil {
		return nil, err
	}
	if result != nil {
		out.Status, out.TradeNo = "executed", new(result.GetTrade().GetTradeNo())
	}
	return &out, nil
}
