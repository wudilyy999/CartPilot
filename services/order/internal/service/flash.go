package service

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
)

// flashReserved 消费 flashsale.reserved（docs/platform/08 §4.4）：以预约号为幂等键建单，秒杀价、活动支付期限，
// 库存从活动池预占（Redis 名额已在营销扣过，这里是数据库闸门）。建单与 flashsale.created 同事务；
// 商品下架、地址失效、活动池不足重试也不会成功，写 flashsale.failed 让营销退回名额。两种结局按预约号只能落一个。
func (s *Service) flashReserved(ctx context.Context, raw json.RawMessage) error {
	var p struct {
		ReservationID  string `json:"reservation_id"`
		ActivitySKUID  int64  `json:"activity_sku_id,string"`
		SKUID          int64  `json:"sku_id,string"`
		UserID         int64  `json:"user_id,string"`
		AddressID      int64  `json:"address_id,string"`
		PriceCents     int64  `json:"flash_price_cents,string"`
		Qty            int32  `json:"qty"`
		StockSource    string `json:"stock_source"`
		TimeoutSeconds int32  `json:"payment_timeout_seconds"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return fmt.Errorf("%w: 秒杀预约载荷: %v", mq.ErrPermanent, err)
	}
	if _, err := hex.DecodeString(p.ReservationID); err != nil || len(p.ReservationID) != 64 || p.ActivitySKUID <= 0 || p.SKUID <= 0 || p.UserID <= 0 ||
		p.AddressID <= 0 || p.PriceCents < 0 || p.Qty <= 0 || p.StockSource != "flash" || p.TimeoutSeconds <= 0 || p.TimeoutSeconds > 1800 {
		return fmt.Errorf("%w: 秒杀预约载荷不合法", mq.ErrPermanent)
	}
	if s.Checkout == nil {
		return errs.Degraded("checkout")
	}
	shard := s.router.ByBuyer(p.UserID)
	var decided bool
	if err := shard.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM consumed_message WHERE consumer_group='cg_order' AND message_key=?)`, p.ReservationID).Scan(&decided); err != nil {
		return fmt.Errorf("order: 查询秒杀预约 %s: %w", p.ReservationID, err)
	}
	if decided {
		return nil
	}
	fail := func(reason string) error {
		_, err := outbox.Consume(ctx, shard.DB, "cg_order", p.ReservationID, func(tx *sql.Tx) error {
			// 失败原因与结局登记同事务落库，供 GetFlashOutcome 回答营销的核实。
			if _, err := tx.ExecContext(ctx, `INSERT INTO flash_failure (reservation_id, reason, created_at) VALUES (?, ?, UTC_TIMESTAMP(3))`, p.ReservationID, reason); err != nil {
				return fmt.Errorf("order: 记录秒杀失败原因 %s: %w", p.ReservationID, err)
			}
			_, err := s.events.Add(ctx, tx, outbox.Event{
				Topic: "vc_flash", Tag: "failed", Type: "flashsale.failed",
				Data: map[string]string{"reservation_id": p.ReservationID, "reason": reason},
			})
			return err
		})
		return err
	}
	snaps, err := s.Checkout.Products.GetSkus(ctx, &product.GetSkusReq{SkuIds: []int64{p.SKUID}})
	if err != nil {
		return err
	}
	if len(snaps.GetItems()) == 0 {
		return fail("ITEM_UNAVAILABLE")
	}
	sk := snaps.GetItems()[0]
	addr, err := s.Checkout.Addresses.GetAddressSnapshot(ctx, &user.AddressRef{UserId: p.UserID, Id: p.AddressID})
	if errs.Is(err, errs.NotFound) {
		return fail("ADDRESS_UNAVAILABLE")
	}
	if err != nil {
		return err
	}
	receiver, err := json.Marshal(map[string]string{"receiver": addr.GetReceiver(), "phone": addr.GetPhone(), "region": addr.GetRegion(), "detail": addr.GetDetail()})
	if err != nil {
		return err
	}
	items := p.PriceCents * int64(p.Qty)
	freight := freightGroup{
		shopID: sk.GetShopId(), templateID: sk.GetShippingTemplateId(), itemCents: items,
		quantity: int64(p.Qty), weightG: int64(sk.GetWeightG()) * int64(p.Qty), missingWeight: sk.GetWeightG() <= 0,
	}
	shipping, err := freight.quote(ctx, s.Checkout.Freight, addr.GetRegion())
	if err != nil {
		if detail, ok := errs.As(err); ok && detail.Status < 500 && (detail.Code == "REGION_UNDELIVERABLE" || detail.Code == "SHIPPING_WEIGHT_REQUIRED" || detail.Code == "SHIPPING_FEE_LIMIT" || detail.Code == "NOT_FOUND") {
			return fail(detail.Code)
		}
		return err
	}
	source, shopName, commission := "flash", sk.GetShopName(), sk.GetCommissionRateBp()
	req := &order.CreateTradeReq{
		BuyerId: p.UserID, IdempotencyKey: p.ReservationID, Source: &source,
		Receiver: s.Checkout.PII.Seal(string(receiver), receiverAAD(p.UserID)),
		Shops: []*order.ShopInput{{ShopId: sk.GetShopId(), ShopName: &shopName, ShippingCents: shipping, Items: []*order.ItemInput{{
			SkuId: p.SKUID, SpuId: sk.GetSpuId(), Title: sk.GetTitle(), Spec: sk.GetSpecLabel(), Image: sk.GetImage(),
			PriceCents: p.PriceCents, Quantity: p.Qty, CommissionRateBp: &commission,
		}}}},
	}
	// 同一预约固定同一交易号（带买家基因，按单号路由回买家分片）：库存预占按交易号去重，上次预占已提交但响应超时、
	// 落单出错保留下的预占、并发投递都命中同一预占，不重复占用活动池。并发投递各自生成的候选号只有先写入的生效。
	id, err := s.ids.Next()
	if err != nil {
		return err
	}
	if _, err := shard.DB.ExecContext(ctx, `INSERT INTO flash_trade (reservation_id, trade_no, created_at) VALUES (?, ?, UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE reservation_id=reservation_id`,
		p.ReservationID, s.tradeNo(id, idgen.Gene(p.UserID))); err != nil {
		return fmt.Errorf("order: 登记秒杀交易号 %s: %w", p.ReservationID, err)
	}
	var tradeNo string
	if err := shard.DB.QueryRowContext(ctx, `SELECT trade_no FROM flash_trade WHERE reservation_id=?`, p.ReservationID).Scan(&tradeNo); err != nil {
		return fmt.Errorf("order: 查询秒杀交易号 %s: %w", p.ReservationID, err)
	}
	_, err = s.createTrade(ctx, req, &flashRef{reservationID: p.ReservationID, tradeNo: tradeNo, actSku: p.ActivitySKUID, window: time.Duration(p.TimeoutSeconds) * time.Second})
	switch {
	case err == nil, errors.Is(err, errFlashDecided):
		return nil
	// 交易号的预占已被释放（超过预占期限未建单，库存兜底反查订单不存在后释放）：同一交易号不能再预占，按活动池不足判定失败。
	case errs.Is(err, errs.Business("INVENTORY_INSUFFICIENT", "")), errs.Is(err, errs.IdempotencyReused):
		return fail("STOCK_POOL")
	default:
		return fmt.Errorf("order: 秒杀建单 %s: %w", p.ReservationID, err)
	}
}

// GetFlashOutcome 供营销核实排队过久的秒杀预约（docs/platform/08 `4.4）。预约的结局与 consumed_message 登记同事务写入：
// 没有登记说明订单服务还没处理过（reserved 消息未到，或重试耗尽进了死信），返回 unknown 由营销重发；
// 有登记时已建单返回交易号，否则返回 flash_failure 里的失败原因。
func (s *Service) GetFlashOutcome(ctx context.Context, req *order.FlashOutcomeReq) (*order.FlashOutcome, error) {
	if _, err := hex.DecodeString(req.GetReservationId()); err != nil || len(req.GetReservationId()) != 64 || req.GetBuyerId() <= 0 {
		return nil, errs.Invalid("秒杀预约号或买家不合法")
	}
	shard := s.router.ByBuyer(req.GetBuyerId())
	var decided bool
	if err := shard.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM consumed_message WHERE consumer_group='cg_order' AND message_key=?)`, req.GetReservationId()).Scan(&decided); err != nil {
		return nil, fmt.Errorf("order: 查询秒杀预约 %s: %w", req.GetReservationId(), err)
	}
	if !decided {
		return &order.FlashOutcome{Status: "unknown"}, nil
	}
	trade, err := s.findByRequest(ctx, shard.DB, shard.Table("trade"), req.GetBuyerId(), req.GetReservationId())
	if err != nil {
		return nil, err
	}
	if trade != nil {
		tradeNo := trade.GetTrade().GetTradeNo()
		return &order.FlashOutcome{Status: "created", TradeNo: &tradeNo}, nil
	}
	var reason string
	if err := shard.DB.QueryRowContext(ctx, `SELECT reason FROM flash_failure WHERE reservation_id=?`, req.GetReservationId()).Scan(&reason); err != nil {
		return nil, fmt.Errorf("order: 查询秒杀失败原因 %s: %w", req.GetReservationId(), err)
	}
	return &order.FlashOutcome{Status: "failed", Reason: &reason}, nil
}
