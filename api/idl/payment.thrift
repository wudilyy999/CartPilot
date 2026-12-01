// payment 服务：支付单状态机与模拟通道回调（docs/platform/08 §3）。ID i64，金额分，时间 UTC 毫秒。
namespace java dev.cartpilot.contract.payment

struct CreatePaymentReq {
  1: required string trade_no
  2: required i64 buyer_id
  3: required i64 amount_cents
  4: required string channel        // mockpay_wallet / mockpay_card
}
struct CreatedPayment {
  1: required string payment_no
  2: required string redirect_url
}
struct PaymentView {
  1: required string payment_no
  2: required string trade_no
  3: required string status        // created / paying / succeeded / failed / closed
  4: required i64 amount_cents
  5: optional i64 paid_at_ms
}
// 仅在支付先成功时返回支付单；否则 payment 已持久化关单栅栏。
struct TradeCloseResult { 1: optional PaymentView paid_payment }
struct NotifyReq {
  1: required string payment_no
  2: required i64 amount_cents
  3: required string channel_txn_no
  4: required i64 timestamp_ms
  5: required string signature     // Ed25519 签名（对规范串）
  6: optional i64 paid_at_ms       // 独立模拟通道记录的到账时间，一并签名
}
struct NotifyResult { 1: required bool accepted; 2: optional string reason }
struct Empty {}
// 原路退款（docs/platform/08 §5）：refund_no 唯一，同号重复请求返回原结果；累计退款不超过实付。
struct RefundReq {
  1: required string trade_no
  2: required string refund_no
  3: required i64 amount_cents
  4: required string aftersale_no
}
struct RefundView {
  1: required string refund_no
  2: required string payment_no
  3: required string trade_no
  4: required string aftersale_no
  5: required i64 amount_cents
  6: required string status          // succeeded（模拟通道同步成功）
  7: required string channel_refund_no
}

service PaymentService {
  CreatedPayment CreatePayment(1: CreatePaymentReq req)
  PaymentView GetPayment(1: ByNoReq req)
  PaymentView GetActiveByTrade(1: ByNoReq req)
  NotifyResult Notify(1: NotifyReq req)
  Empty MarkLateCredit(1: ByNoReq req)
  Empty ClosePayment(1: ByNoReq req)       // paying → closed，关单释放 uk_trade_active
  TradeCloseResult FenceTradeClose(1: ByNoReq req)  // no 为交易单号
  RefundView Refund(1: RefundReq req)
}
struct ByNoReq { 1: required string no }
