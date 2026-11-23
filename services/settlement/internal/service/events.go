package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func (s *Service) HandleEvent(ctx context.Context, event mq.Envelope) error {
	switch event.EventType {
	case "payment.succeeded":
		var data struct {
			PaymentNo   string `json:"payment_no"`
			AmountCents int64  `json:"amount_cents"`
		}
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return fmt.Errorf("%w: %v", mq.ErrPermanent, err)
		}
		if data.PaymentNo == "" || data.AmountCents <= 0 {
			return fmt.Errorf("%w: 到账信息不完整", mq.ErrPermanent)
		}
		_, err := s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: data.PaymentNo, AmountCents: data.AmountCents})
		return err
	case "order.completed":
		// 金额缺失与 0 含义不同（缺佣金快照会多付商家），用指针区分；金额合法性由 SettleOrder 校验。
		// 运费缺失是旧版订单服务产生的事件（发布顺序 settlement 先于 order），按旧口径入账。
		var data struct {
			OrderNo              string `json:"order_no"`
			ShopID               string `json:"shop_id"`
			PayCents             *int64 `json:"pay_cents"`
			PlatformSubsidyCents *int64 `json:"platform_subsidy_cents"`
			CommissionCents      *int64 `json:"commission_cents"`
			ShippingCents        *int64 `json:"shipping_cents"`
		}
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return fmt.Errorf("%w: %v", mq.ErrPermanent, err)
		}
		if data.OrderNo == "" || data.PayCents == nil || data.PlatformSubsidyCents == nil || data.CommissionCents == nil {
			return fmt.Errorf("%w: 订单完成信息不完整", mq.ErrPermanent)
		}
		shopID, err := strconv.ParseInt(data.ShopID, 10, 64)
		if err != nil || shopID <= 0 {
			return fmt.Errorf("%w: 商家ID不合法", mq.ErrPermanent)
		}
		_, err = s.SettleOrder(ctx, &settlement.SettleOrderReq{
			OrderNo: data.OrderNo, ShopId: shopID, PayCents: *data.PayCents,
			PlatformSubsidyCents: *data.PlatformSubsidyCents, CommissionCents: *data.CommissionCents, ShippingCents: data.ShippingCents,
		})
		// 完成和支付为不同主题，支付款可能仍在途；等待到账后用原订单号重试。
		if errs.Is(err, errs.Business("INSUFFICIENT_BALANCE", "")) {
			return errs.AccountingBusy.With("reason", "payment_pending")
		}
		return err
	case "merchant.approved", "merchant.frozen", "merchant.unfrozen":
		var data struct {
			ShopID       string `json:"shop_id"`
			StateVersion int64  `json:"state_version"`
		}
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return fmt.Errorf("%w: %v", mq.ErrPermanent, err)
		}
		shopID, err := strconv.ParseInt(data.ShopID, 10, 64)
		if err != nil || shopID <= 0 {
			return fmt.Errorf("%w: 商家ID不合法", mq.ErrPermanent)
		}
		if data.StateVersion < 0 {
			return fmt.Errorf("%w: 店铺状态版本不合法", mq.ErrPermanent)
		}
		if data.StateVersion != 0 || event.EventType != "merchant.approved" {
			status := "active"
			if event.EventType == "merchant.frozen" {
				status = "frozen"
			}
			if _, err := s.db.ExecContext(ctx, `INSERT INTO shop_status (shop_id, status, state_version, updated_at)
VALUES (?, ?, ?, UTC_TIMESTAMP(3)) AS incoming
ON DUPLICATE KEY UPDATE
	status=IF(incoming.state_version>shop_status.state_version OR shop_status.state_version=0, incoming.status, shop_status.status),
	updated_at=IF(incoming.state_version>shop_status.state_version OR shop_status.state_version=0, incoming.updated_at, shop_status.updated_at),
	state_version=GREATEST(incoming.state_version,shop_status.state_version)`, shopID, status, data.StateVersion); err != nil {
				return err
			}
		}
		if event.EventType != "merchant.approved" {
			return nil
		}
		for _, accountType := range []string{accMerchantPending, accMerchantAvail, accMerchantFrozen} {
			if _, err := s.GetOrCreateAccount(ctx, &settlement.GetAccountReq{OwnerType: ownerMerchant, OwnerId: shopID, Type: accountType}); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("%w: 不支持的结算事件 %s", mq.ErrPermanent, event.EventType)
	}
}
