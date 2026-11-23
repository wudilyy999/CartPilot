package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

const (
	CheckoutSubmitKind = "checkout_submit"
	CartRemoveMode     = "remove_only_v1"
	AftersaleApplyMode = "application_v1"
	CouponClaimsMode   = "coupon_claim_v1"
	CartWriteMode      = "cart_write_v1"
)

var ApprovalUnavailable = errs.New(http.StatusUnprocessableEntity, "PROPOSAL_APPROVAL_UNAVAILABLE", "暂不支持在助手中确认这类操作")

// PreviewCheckoutSubmit 由买家主动从自己的助手会话发起，沿用已有结算会话的版本。
func (s *Service) PreviewCheckoutSubmit(ctx context.Context, p Principal, credential string, runID int64, sessionID string) (Proposal, error) {
	if p.Role != "buyer" || p.Act != "user" || !p.Has("checkout.write") {
		return Proposal{}, errs.AgentScopeDenied
	}
	if p.BuyerSessionID == "" || credential == "" {
		return Proposal{}, errs.Unauthenticated
	}
	if runID <= 0 || sessionID == "" {
		return Proposal{}, errs.Invalid("缺少会话或结算信息")
	}
	run, err := s.GetRun(ctx, p, runID)
	if err != nil {
		return Proposal{}, err
	}
	if run.Principal.BuyerSessionID != p.BuyerSessionID {
		return Proposal{}, errs.AgentScopeDenied
	}
	if run.Status != "succeeded" {
		return Proposal{}, errs.Conflict(run.Status)
	}
	args, err := json.Marshal(map[string]string{"checkout_session_id": sessionID})
	if err != nil {
		return Proposal{}, err
	}
	a := Authority{Principal: p, RunID: strconv.FormatInt(run.ID, 10), Token: credential}
	v, err := s.Commerce.Preview(ctx, a, CheckoutSubmitKind, args)
	if err != nil {
		return Proposal{}, err
	}
	return s.saveProposal(ctx, run, CheckoutSubmitKind, "checkout.write", v, "买家发起订单提交预览", false)
}
