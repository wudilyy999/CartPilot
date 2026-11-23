package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/aftersalepolicy"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

var errAgentOrderUnavailable = errors.New("售后复核订单失败")

func (s *Service) verifyAgentOrder(ctx context.Context, req *aftersale.CreateReq, expectedStatus string) error {
	sum, err := s.ReadAgentOrder(ctx, &order.OrderItemRef{BuyerId: req.GetBuyerId(), OrderItemId: req.GetOrderItemId()})
	if errs.Is(err, errs.NotFound) {
		return errs.VersionMismatch
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errAgentOrderUnavailable, err)
	}
	line := sum.GetLines()[0]
	start := sum.GetCreatedAtMs()
	if sum.CompletedAtMs != nil {
		start = sum.GetCompletedAtMs()
	}
	deadline := time.UnixMilli(start).Add(aftersalepolicy.ApplicationWindow).UnixMilli()
	if sum.GetStatus() != expectedStatus || sum.GetOrderNo() != req.GetOrderNo() || sum.GetTradeNo() != req.GetTradeNo() ||
		sum.GetShopId() != req.GetShopId() || line.GetId() != req.GetOrderItemId() || line.GetPayCents() != req.Line.GetPayCents() ||
		line.GetQuantity() != req.Line.GetQuantity() || line.GetPayCents()-line.GetRefundedCents() != req.GetMaxAmountCents() ||
		deadline != req.GetApplyDeadlineAtMs() ||
		(sum.GetStatus() != "paid" && sum.GetStatus() != "shipped" && sum.GetStatus() != "completed") ||
		(sum.GetStatus() == "paid" && req.GetType() != "refund_only") {
		return errs.VersionMismatch
	}
	return nil
}

func (s *Service) ApplyFromAgent(ctx context.Context, req *aftersale.AgentApplyReq) (*aftersale.AgentApplyReceipt, error) {
	ref := req.GetRef()
	if ref == nil || ref.GetBuyerId() <= 0 || ref.GetProposalId() <= 0 || len(req.GetFingerprint()) != 64 ||
		(req.Application != nil && (req.Application.GetBuyerId() != ref.GetBuyerId() || req.GetExpectedRefundedCents() < 0 || req.GetExpectedOrderStatus() == "")) ||
		(req.Application == nil && req.GetTerminalStatus() != "failed" && req.GetTerminalStatus() != "stale") {
		return nil, errs.Invalid("售后提案参数不正确")
	}
	prior, err := s.GetAgentApplyReceipt(ctx, ref)
	if err != nil {
		return nil, err
	}
	if prior.Status != "not_found" {
		if prior.GetFingerprint() != req.GetFingerprint() {
			return nil, errs.IdempotencyReused
		}
		return prior, nil
	}
	status := req.GetTerminalStatus()
	if req.Application != nil {
		a, noCommit, err := s.create(ctx, req.Application, req)
		if err == nil {
			return &aftersale.AgentApplyReceipt{Status: "executed", AsNo: &a.AsNo, Fingerprint: &req.Fingerprint}, nil
		}
		// 确定的业务变化才登记陈旧回执；数据库与网络错误继续让助手核对原结果。
		if !noCommit {
			return nil, err
		}
		if e, ok := errs.As(err); ok && !errors.Is(err, errAgentOrderUnavailable) && !e.Retryable && e.Status < 500 && e.Code != "INVALID_ARGUMENT" {
			status = "stale"
		} else {
			s.log.WarnContext(ctx, "助手售后申请已回滚", "proposal_id", ref.GetProposalId(), "err", err)
			status = "failed"
		}
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, err = s.db.ExecContext(saveCtx, `INSERT INTO aftersale_agent_receipt(buyer_id,proposal_id,fingerprint,status) VALUES (?,?,?,?)`, ref.GetBuyerId(), ref.GetProposalId(), req.GetFingerprint(), status)
	if err != nil && !store.IsDuplicate(err) {
		return nil, err
	}
	// 陈旧回执与并发申请竞争同一唯一键，胜者决定最终结果。
	prior, err = s.GetAgentApplyReceipt(saveCtx, ref)
	if err == nil && prior.GetFingerprint() != req.GetFingerprint() {
		return nil, errs.IdempotencyReused
	}
	return prior, err
}

func (s *Service) GetAgentApplyReceipt(ctx context.Context, ref *aftersale.AgentApplyRef) (*aftersale.AgentApplyReceipt, error) {
	var status, no, fingerprint string
	err := s.db.QueryRowContext(ctx, `SELECT status,as_no,fingerprint FROM aftersale_agent_receipt WHERE buyer_id=? AND proposal_id=?`, ref.GetBuyerId(), ref.GetProposalId()).Scan(&status, &no, &fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return &aftersale.AgentApplyReceipt{Status: "not_found"}, nil
	}
	if err != nil {
		return nil, err
	}
	return &aftersale.AgentApplyReceipt{Status: status, AsNo: &no, Fingerprint: &fingerprint}, nil
}
