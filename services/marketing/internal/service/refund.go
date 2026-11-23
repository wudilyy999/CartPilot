package service

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

// 券锁定在交易上，比较全部店铺单累计成功退款和交易实付。消息携带累计值，乱序或重投不会重复累加。
func (s *Service) returnCoupons(ctx context.Context, e mq.Envelope) error {
	var d struct {
		Trade    string `json:"trade_no"`
		Buyer    int64  `json:"buyer_id,string"`
		Refunded int64  `json:"refunded_cents"`
	}
	if err := json.Unmarshal(e.Data, &d); err != nil {
		return fmt.Errorf("%w: 退券事件: %v", mq.ErrPermanent, err)
	}
	if d.Trade == "" || len(d.Trade) > 32 || d.Buyer <= 0 || d.Refunded <= 0 {
		return fmt.Errorf("%w: 退券载荷不合法", mq.ErrPermanent)
	}
	var eligible bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_coupon WHERE user_id=? AND lock_trade_no=? AND status IN ('locked','used') AND expires_at>UTC_TIMESTAMP(3))`, d.Buyer, d.Trade).Scan(&eligible); err != nil || !eligible {
		return err
	}
	trade, err := s.ReadTrade(ctx, &order.GetTradeReq{BuyerId: d.Buyer, TradeNo: d.Trade})
	if err != nil {
		return err
	}
	if trade.TradeNo != d.Trade || d.Refunded > trade.PayCents {
		return fmt.Errorf("%w: 退款累计与交易实付不符", mq.ErrPermanent)
	}
	if d.Refunded < trade.PayCents {
		return nil
	}
	// 退款可能先于核销消息到达。原交易归属同时限定重放不能解开买家此后的新交易。
	_, err = s.db.ExecContext(ctx, `UPDATE user_coupon SET status='unused',lock_trade_no='',used_order_no='',lock_expires_at=NULL,updated_at=UTC_TIMESTAMP(3)
 WHERE user_id=? AND lock_trade_no=? AND (status='locked' OR (status='used' AND used_order_no=?)) AND expires_at>UTC_TIMESTAMP(3)`, d.Buyer, d.Trade, d.Trade)
	return err
}
