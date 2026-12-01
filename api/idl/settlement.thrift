// settlement 服务：复式记账、佣金、结算与提现（docs/platform/08 §6、09 §11）。ID i64，金额分。
namespace java dev.cartpilot.contract.settlement

struct ByIdReq { 1: required i64 id }
struct Empty { }

struct Account {
  1: required i64 id
  2: required string owner_type     // platform / merchant / buyer
  3: required i64 owner_id
  4: required string type           // buyer_paid_clearing / merchant_pending / merchant_available / ...
  5: required i64 balance_cents
}
struct GetAccountReq {
  1: required string owner_type
  2: required i64 owner_id
  3: required string type
}
struct PostEntriesReq {
  1: required string biz_type       // order_completed / refund / settlement / withdrawal ...
  2: required string biz_no         // 幂等键
  3: required list<EntryInput> entries
}
struct EntryInput {
  1: required string debit_owner_type
  2: required i64 debit_owner_id
  3: required string debit_type     // 借方账户 type
  4: required string credit_owner_type
  5: required i64 credit_owner_id
  6: required string credit_type
  7: required i64 amount_cents
}
struct PostEntriesResp { 1: required bool applied }
struct PaidReq { 1: required string biz_no; 2: required i64 amount_cents }  // false=重复消费，已幂等

// 订单完成：平台收款清算 → 商家待结算(实付+补贴-佣金) + 平台佣金；入账前已从平台收款清算退款的金额从商家部分扣除
struct SettleOrderReq {
  1: required string order_no
  2: required i64 shop_id
  3: required i64 pay_cents              // 含运费
  4: required i64 platform_subsidy_cents
  5: required i64 commission_cents
  6: optional i64 shipping_cents         // 运费；平台券补贴按商品实付（实付 − 运费）比例收回。缺省为旧版订单服务的事件，按实付比例（旧口径）
}
// 待结算 → 可提现
struct MoveToAvailableReq {
  1: required i64 shop_id
  2: required string biz_no
  3: required i64 amount_cents
}
// 提现：可提现 → 冻结
struct WithdrawReq {
  1: required string biz_no
  2: required i64 shop_id
  3: required i64 amount_cents
}
struct Withdrawal {
  1: required i64 id
  2: required i64 amount_cents
  3: required string status
  4: required i64 created_at_ms
}
struct ShopWithdrawalsReq { 1: required i64 shop_id; 2: required i32 page; 3: required i32 page_size }
struct ShopWithdrawals {
  1: required list<Withdrawal> items
  2: required i64 total
  3: optional i64 pending_review_count
}
// 售后退款资金：按 as_no 幂等，同一售后单内容不一致返回 PAYLOAD_MISMATCH；订单号与店铺必须和该订单的入账一致
struct AftersaleRefundReq {
  1: required string as_no
  2: required string order_no
  3: required i64 shop_id
  4: required i64 amount_cents
}

// 运营审核只处理已受理的 frozen 单；approved 表示通过但还未打款。
struct OpsWithdrawal {
  1: required i64 id
  2: required i64 shop_id
  3: required i64 amount_cents
  4: required string status
  5: required i64 created_at_ms
  6: optional string review_request_id   // 原运营审计请求号
  7: optional i64 reviewer_id
  8: optional i64 reviewed_at_ms
  9: optional string reject_reason
}
struct OpsWithdrawalsReq { 1: required i32 page; 2: required i32 page_size; 3: optional string status; 4: optional i64 shop_id }
struct OpsWithdrawals { 1: required list<OpsWithdrawal> items; 2: required i64 total }
struct WithdrawalDecisionReq {
  1: required i64 id
  2: required i64 shop_id
  3: required string decision          // approve / reject
  4: required string review_request_id
  5: required i64 reviewer_id
  6: optional string reject_reason
}
struct WithdrawalReviewReq { 1: required string review_request_id }

// 仅运营。金额固定于窗口，审批以原请求号幂等。
struct CycleShopReq { 1: required i64 shop_id }
struct SettlementCycle {
  1: required i64 id
  2: required i64 shop_id
  3: required i64 cutoff_at_ms
  4: required string status
  5: required i64 amount_cents
  6: optional string review_request_id
  7: optional i64 reviewer_id
  8: optional i64 reviewed_at_ms
}
struct SettlementCyclesReq {
  1: required i32 page
  2: required i32 page_size
  3: optional i64 shop_id
  4: optional string status
}
struct SettlementCycles { 1: required list<SettlementCycle> items; 2: required i64 total }
struct CycleDetailReq {
  1: required i64 id
  2: required i64 shop_id
  3: required i32 page_size
  4: optional string after_order_no
}
struct SettlementCycleItem {
  1: required string order_no
  2: required i64 amount_cents
  3: optional string hold_reason
}
struct SettlementCycleDetail {
  1: required SettlementCycle batch
  2: required list<SettlementCycleItem> items
  3: optional string next_order_no
}
struct CycleDecisionReq {
  1: required i64 id
  2: required i64 shop_id
  3: required string decision          // approve / reject
  4: required string review_request_id // 运营原审计请求号
  5: required i64 reviewer_id
}
struct CycleReviewReq { 1: required string review_request_id }

// 核对整日支付成功账单。调用方提供已取得的通道账单；该接口只报告差异。
struct PaymentBillRow {
  1: required string payment_no
  2: required string channel_txn_no
  3: required i64 amount_cents
}
struct PaymentBillReq {
  1: required string business_day  // 北京时间 YYYY-MM-DD
  2: required string channel
  3: required list<PaymentBillRow> rows
}
struct PaymentBillDifference {
  1: required string payment_no
  2: required string kind // platform_only / channel_only / amount_mismatch / channel_txn_mismatch / ledger_mismatch
  3: optional i64 platform_amount_cents
  4: optional i64 channel_amount_cents
}
struct PaymentBillReport {
  1: required i32 platform_count
  2: required i32 channel_count
  3: required list<PaymentBillDifference> differences
}

// 商家财务只读取指定店铺的账户分录和本店结算单。
struct ShopLedgerReq {
  1: required i64 shop_id
  2: required i32 page_size
  3: optional string entry_type
  4: optional string cursor
}
struct ShopLedgerEntry {
  1: required string id
  2: required i64 time_ms
  3: required string entry_type
  4: required string biz_no
  5: required i64 amount_cents
  6: required i64 balance_after_cents
  7: required string account
}
struct ShopLedger { 1: required list<ShopLedgerEntry> items; 2: optional string next_cursor }
struct ShopStatementsReq {
  1: required i64 shop_id
  2: required i32 page
  3: required i32 page_size
  4: optional i64 id
}
struct ShopStatement {
  1: required i64 id
  2: required i64 cutoff_at_ms
  3: required string status
  4: required i64 net_cents
  5: required i64 order_count
  6: required i64 gross_cents
  7: required i64 commission_cents
  8: required i64 refund_cents
  9: required i64 subsidy_cents
  10: optional i64 settled_at_ms
}
struct ShopStatements { 1: required list<ShopStatement> items; 2: required i64 total }
struct StatementLine {
  1: required string order_no
  2: required i64 pay_cents
  3: required i64 commission_cents
  4: required i64 refund_cents
  5: required i64 subsidy_cents
  6: required i64 settle_cents
}
struct StatementLines { 1: required list<StatementLine> items; 2: optional string next_order_no }

service SettlementService {
  ShopLedger ListShopLedger(1: ShopLedgerReq req)
  ShopStatements ListShopStatements(1: ShopStatementsReq req)
  StatementLines ListShopStatementLines(1: CycleDetailReq req)
  Account GetOrCreateAccount(1: GetAccountReq req)
  Account GetAccount(1: GetAccountReq req)
  PostEntriesResp PostEntries(1: PostEntriesReq req)
  PostEntriesResp RecordPaymentReceived(1: PaidReq req)  // 消费 payment.succeeded，通道清算入账
  PostEntriesResp SettleOrder(1: SettleOrderReq req)
  PostEntriesResp MoveToAvailable(1: MoveToAvailableReq req)
  PostEntriesResp Withdraw(1: WithdrawReq req)
  // 锁定退款资金来源：订单未入账时记为从平台收款清算退款（不动商家账户，入账时扣除）；已入账时冻结商家待结算、不足部分冻结可提现
  PostEntriesResp FreezeAftersaleRefund(1: AftersaleRefundReq req)
  // 退款成功后出账：按冻结时确定的来源（平台收款清算 / 商家冻结）→ 退款清算 → 通道清算；未冻结返回 REFUND_NOT_FROZEN
  PostEntriesResp PostAftersaleRefund(1: AftersaleRefundReq req)
  Withdrawal GetWithdrawalByRequest(1: WithdrawReq req)
  ShopWithdrawals ListShopWithdrawals(1: ShopWithdrawalsReq req)
  OpsWithdrawals ListOpsWithdrawals(1: OpsWithdrawalsReq req)
  OpsWithdrawal DecideWithdrawal(1: WithdrawalDecisionReq req)
  OpsWithdrawal GetWithdrawalByReview(1: WithdrawalReviewReq req)
  SettlementCycle GenerateSettlementCycle(1: CycleShopReq req)
  SettlementCycles ListSettlementCycles(1: SettlementCyclesReq req)
  SettlementCycleDetail GetSettlementCycle(1: CycleDetailReq req)
  SettlementCycle DecideSettlementCycle(1: CycleDecisionReq req)
  SettlementCycle GetSettlementCycleByReview(1: CycleReviewReq req)
  PaymentBillReport ReconcilePaymentBill(1: PaymentBillReq req)
}
