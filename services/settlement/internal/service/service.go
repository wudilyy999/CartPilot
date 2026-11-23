// Package service 实现 settlement 服务（docs/platform/08 §6、09 §11）：
// 复式记账：分录与账户余额同事务，按 (biz_type, biz_no) 幂等且校验载荷一致。
package service

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	settlement "github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/go-sql-driver/mysql"
)

const (
	ownerPlatform = "platform"
	ownerMerchant = "merchant"
	ownerBuyer    = "buyer"

	accPaidClearing    = "buyer_paid_clearing"
	accMerchantPending = "merchant_pending"
	accMerchantAvail   = "merchant_available"
	accMerchantFrozen  = "merchant_frozen"
	accPlatformComm    = "platform_commission"
	accPlatformSubsidy = "platform_subsidy"
	accRefundClearing  = "refund_clearing"
	accPayoutClearing  = "payout_clearing"
	accChannelClearing = "channel_clearing"

	platformOwnerID = 0
	maxEntryAmount  = 100_000_000_000 // 单分录上限 1000 亿元（分），防溢出
)

type Service struct {
	db           *sql.DB
	ids          *idgen.Generator
	cycleSources *cycleSchemas
	cyclesPaused bool
}

func New(db *sql.DB, ids *idgen.Generator) *Service {
	return &Service{db: db, ids: ids}
}

var accountTypes = map[string]bool{
	accPaidClearing: true, accMerchantPending: true, accMerchantAvail: true,
	accMerchantFrozen: true, accPlatformComm: true, accPlatformSubsidy: true,
	accRefundClearing: true, accPayoutClearing: true, accChannelClearing: true,
}

func validAccount(ownerType, typ string) bool {
	if ownerType != ownerPlatform && ownerType != ownerMerchant && ownerType != ownerBuyer {
		return false
	}
	return accountTypes[typ]
}

type accountRef struct {
	ownerType string
	ownerID   int64
	typ       string
}

type entry struct {
	debit  accountRef
	credit accountRef
	amount int64
	// overdraft 允许借方记为负余额：商家欠款（merchantDebit）与订单完成入账从平台补贴转出时使用，通用记账入口不会设置。
	overdraft bool
}

func accountView(id int64, ref accountRef, balance int64) *settlement.Account {
	return &settlement.Account{Id: id, OwnerType: ref.ownerType, OwnerId: ref.ownerID, Type: ref.typ, BalanceCents: balance}
}

func (s *Service) GetAccount(ctx context.Context, req *settlement.GetAccountReq) (*settlement.Account, error) {
	return s.queryAccount(ctx, accountRef{req.GetOwnerType(), req.GetOwnerId(), req.GetType()})
}

func (s *Service) GetOrCreateAccount(ctx context.Context, req *settlement.GetAccountReq) (*settlement.Account, error) {
	ref := accountRef{req.GetOwnerType(), req.GetOwnerId(), req.GetType()}
	if !validAccount(ref.ownerType, ref.typ) {
		return nil, errs.Invalid("账户标识不合法")
	}
	a, err := s.queryAccount(ctx, ref)
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, errs.NotFound) {
		return nil, err
	}
	id, err := s.ensureAccount(ctx, s.db, ref)
	if err != nil {
		return nil, err
	}
	return accountView(id, ref, 0), nil
}

func (s *Service) queryAccount(ctx context.Context, ref accountRef) (*settlement.Account, error) {
	var id, balance int64
	err := s.db.QueryRowContext(ctx, `SELECT id, balance_cents FROM account WHERE owner_type=? AND owner_id=? AND type=?`,
		ref.ownerType, ref.ownerID, ref.typ).Scan(&id, &balance)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("settlement: 查询账户: %w", err)
	}
	return accountView(id, ref, balance), nil
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// ensureAccount 取账户 id，不存在则创建（单条 upsert，不依赖隔离级别）。
func (s *Service) ensureAccount(ctx context.Context, q querier, ref accountRef) (int64, error) {
	id, err := s.ids.Next()
	if err != nil {
		return 0, err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO account (id, owner_type, owner_id, type, created_at, updated_at)
VALUES (?, ?, ?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))
ON DUPLICATE KEY UPDATE id=id`, id, ref.ownerType, ref.ownerID, ref.typ)
	if err != nil {
		return 0, err
	}
	var existing int64
	// 事务中用当前读，批次拿齐资金锁后才建立资金流水的快照。
	if err := q.QueryRowContext(ctx, `SELECT id FROM account WHERE owner_type=? AND owner_id=? AND type=? FOR UPDATE`,
		ref.ownerType, ref.ownerID, ref.typ).Scan(&existing); err != nil {
		return 0, err
	}
	return existing, nil
}

// PostEntries 通用记账。商家资金只允许通过各自的领域事务变动。
func (s *Service) PostEntries(ctx context.Context, req *settlement.PostEntriesReq) (*settlement.PostEntriesResp, error) {
	typ := req.GetBizType()
	if len(typ) == 0 || len(typ) > 32 || req.GetBizNo() == "" || len(req.GetEntries()) == 0 ||
		strings.IndexFunc(typ, func(c rune) bool { return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') }) >= 0 {
		return nil, errs.Invalid("记账参数不合法")
	}
	switch typ {
	case "withdrawal", "withdrawal_reject", "payout", "payout_return", "settlement", cycleJournalType,
		"payment_received", "order_completed", "aftersale_freeze", "aftersale_refund":
		return nil, errs.PermissionDenied
	}
	list := make([]entry, 0, len(req.GetEntries()))
	for _, e := range req.GetEntries() {
		amount := e.GetAmountCents()
		if amount <= 0 || amount > maxEntryAmount {
			return nil, errs.Invalid("分录金额不合法")
		}
		debit := accountRef{e.GetDebitOwnerType(), e.GetDebitOwnerId(), e.GetDebitType()}
		credit := accountRef{e.GetCreditOwnerType(), e.GetCreditOwnerId(), e.GetCreditType()}
		if !validAccount(debit.ownerType, debit.typ) || !validAccount(credit.ownerType, credit.typ) {
			return nil, errs.Invalid("账户类型不合法")
		}
		if debit.typ == accChannelClearing || debit.typ == accPayoutClearing || credit.typ == accPayoutClearing ||
			debit.typ == accMerchantFrozen || credit.typ == accMerchantFrozen ||
			debit.typ == accMerchantPending || credit.typ == accMerchantPending ||
			debit.typ == accMerchantAvail || credit.typ == accMerchantAvail {
			return nil, errs.PermissionDenied
		}
		list = append(list, entry{debit: debit, credit: credit, amount: amount})
	}
	return s.post(ctx, req.GetBizType(), req.GetBizNo(), list)
}

func entriesFingerprint(list []entry) string {
	type pair struct {
		DType  string `json:"d_type"`
		DOID   int64  `json:"d_oid"`
		DOwn   string `json:"d_own"`
		CType  string `json:"c_type"`
		COID   int64  `json:"c_oid"`
		COwn   string `json:"c_own"`
		Amount int64  `json:"amount"`
	}
	out := make([]pair, 0, len(list))
	for _, e := range list {
		out = append(out, pair{e.debit.typ, e.debit.ownerID, e.debit.ownerType, e.credit.typ, e.credit.ownerID, e.credit.ownerType, e.amount})
	}
	data, _ := json.Marshal(out)
	return string(data)
}

// ledgerTx 只重试事务内语句明确报告的 InnoDB 死锁（1213 / 40001），服务器已回滚整笔事务。
// 开始、提交以及锁等待超时的错误照原样返回。调用方在每次进入时重新计算结果。
func (s *Service) ledgerTx(ctx context.Context, run func(*sql.Tx) error) error {
	const maxAttempts = 4
	for attempt := 1; ; attempt++ {
		deadlock := false
		err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
			err := run(tx)
			var dbErr *mysql.MySQLError
			deadlock = errors.As(err, &dbErr) && dbErr.Number == 1213 && string(dbErr.SQLState[:]) == "40001"
			return err
		})
		if !deadlock {
			return err
		}
		if attempt == maxAttempts || ctx.Err() != nil {
			return errors.Join(errs.AccountingBusy, err)
		}
	}
}

// applyInTx 用同事务的业务号占位仲裁首次记账；已提交的原单只比对指纹。
func (s *Service) applyInTx(ctx context.Context, tx *sql.Tx, bizType, bizNo, fingerprint string, list []entry) (bool, error) {
	const lookup = `SELECT fingerprint FROM journal_batch WHERE biz_type=? AND biz_no=?`
	var stored string
	err := tx.QueryRowContext(ctx, lookup, bizType, bizNo).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	claimed := false
	if errors.Is(err, sql.ErrNoRows) {
		batchID, err := s.ids.Next()
		if err != nil {
			return false, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO journal_batch (id, biz_type, biz_no, fingerprint, created_at)
VALUES (?, ?, ?, ?, UTC_TIMESTAMP(3))`, batchID, bizType, bizNo, fingerprint)
		switch {
		case err == nil:
			claimed = true
		case store.IsDuplicate(err):
			// 即便账户集合不重叠，唯一键也会等前一事务结束。READ COMMITTED 重读已提交的原单。
			// 不再给重读加排他锁，避免把重复插入持有的共享锁升级为排他锁。
			if readErr := tx.QueryRowContext(ctx, lookup, bizType, bizNo).Scan(&stored); readErr != nil {
				// 没有这个业务号不能认作重放，例如发号冲突时保留原始唯一键错误。
				return false, errors.Join(err, readErr)
			}
		default:
			return false, err
		}
	}
	if !claimed {
		if stored != fingerprint {
			return false, errs.Business("PAYLOAD_MISMATCH", "同一业务号的记账内容不一致")
		}
		return false, nil
	}
	// 先按账户身份取齐写锁，再按原顺序写分录。商家账户在平台前，同店先待结算、再可提现和冻结，
	// 兼容退款/批次已持有的待结算 → 可提现锁，也让共享的平台账户在不同交易里按同序获取。
	refs := make([]accountRef, 0, 2*len(list))
	for _, e := range list {
		refs = append(refs, e.debit, e.credit)
	}
	slices.SortFunc(refs, func(a, b accountRef) int {
		if order := cmp.Compare(a.ownerType, b.ownerType); order != 0 {
			return order
		}
		if order := cmp.Compare(a.ownerID, b.ownerID); order != 0 {
			return order
		}
		if a.typ != b.typ {
			if a.typ == accMerchantPending {
				return -1
			}
			if b.typ == accMerchantPending {
				return 1
			}
		}
		return cmp.Compare(a.typ, b.typ)
	})
	accounts := make(map[accountRef]int64, len(refs))
	for _, ref := range slices.Compact(refs) {
		id, err := s.ensureAccount(ctx, tx, ref)
		if err != nil {
			return false, err
		}
		accounts[ref] = id
	}
	for seq, e := range list {
		if err := s.applyEntry(ctx, tx, e, accounts[e.debit], accounts[e.credit], bizType, bizNo, seq); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (s *Service) post(ctx context.Context, bizType, bizNo string, list []entry) (*settlement.PostEntriesResp, error) {
	var applied bool
	err := s.ledgerTx(ctx, func(tx *sql.Tx) error {
		applied = false
		var err error
		applied, err = s.applyInTx(ctx, tx, bizType, bizNo, entriesFingerprint(list), list)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("settlement: 记账 %s/%s: %w", bizType, bizNo, err)
	}
	return &settlement.PostEntriesResp{Applied: applied}, nil
}

func (s *Service) applyEntry(ctx context.Context, tx *sql.Tx, e entry, debitID, creditID int64, bizType, bizNo string, seq int) error {
	var res sql.Result
	var err error
	if e.debit.typ == accChannelClearing || e.overdraft {
		res, err = tx.ExecContext(ctx, `UPDATE account SET balance_cents=balance_cents-?, version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, e.amount, debitID)
	} else {
		res, err = tx.ExecContext(ctx, `UPDATE account SET balance_cents=balance_cents-?, version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=? AND balance_cents>=?`,
			e.amount, debitID, e.amount)
	}
	if err != nil {
		return err
	}
	affected, err := store.Affected(res, nil)
	if err != nil {
		return err
	}
	if affected != 1 {
		return errs.Business("INSUFFICIENT_BALANCE", "账户余额不足")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE account SET balance_cents=balance_cents+?, version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, e.amount, creditID); err != nil {
		return err
	}
	id, err := s.ids.Next()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO journal_entry (id, biz_type, biz_no, entry_seq, debit_account, credit_account, amount_cents, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, id, bizType, bizNo, seq, debitID, creditID, e.amount)
	return err
}

// RecordPaymentReceived 消费 payment.succeeded：通道清算 → 平台收款清算。
// 这是唯一允许 debit 通道往来账户的可信内部路径（对应真实资金到账）。
func (s *Service) RecordPaymentReceived(ctx context.Context, req *settlement.PaidReq) (*settlement.PostEntriesResp, error) {
	amount, bizNo := req.GetAmountCents(), req.GetBizNo()
	if amount <= 0 || amount > maxEntryAmount || bizNo == "" {
		return nil, errs.Invalid("入账参数不合法")
	}
	return s.post(ctx, "payment_received", bizNo, []entry{{
		debit:  accountRef{ownerPlatform, platformOwnerID, accChannelClearing},
		credit: accountRef{ownerPlatform, platformOwnerID, accPaidClearing},
		amount: amount,
	}})
}

// SettleOrder 订单完成入账（08 §6.1）。佣金基数是“行金额 − 店铺券”、不扣平台券，可能大于实付：
// 佣金先从平台收款清算付（最多实付），不足部分由平台补贴转入；实付与补贴的剩余进商家待结算，
// 合计恒为 实付 + 补贴 − 佣金。佣金不超过实付且无入账前退款时分录与旧版一致。
// 入账前已从平台收款清算退款的金额（order_ledger.refunded_cents）由商家承担，从商家部分扣除，对应比例的平台券补贴不再转给商家，
// 结果与“先入账后退款”相同：收款清算只剩 实付 − 已退，佣金依次从收款清算、剩余补贴付，
// 仍不足的部分从商家待结算 / 可提现扣，再不足记为商家欠款（待结算负余额），入账本身不会因商家余额不足失败。
// 平台补贴账户是平台券成本账户，没有入金：补贴转佣金、补贴转商家允许记为负余额，余额即平台已承担、尚未收回的券成本，
// 售后按比例收回的补贴记回该账户。通用记账入口仍不能让它透支。
// 在订单锁内执行，与售后退款冻结串行；重复消费按请求内容比对（入账后发生的退款不影响幂等判断）。
// 迁移 0004 之前入账的订单没有记录请求内容（且不会有入账前退款），重复消费时重算分录交由内容指纹比对。
func (s *Service) SettleOrder(ctx context.Context, req *settlement.SettleOrderReq) (*settlement.PostEntriesResp, error) {
	shop := req.GetShopId()
	if shop <= 0 || req.GetOrderNo() == "" {
		return nil, errs.Invalid("订单参数不合法")
	}
	pay, subsidy, commission, shipping := req.GetPayCents(), req.GetPlatformSubsidyCents(), req.GetCommissionCents(), req.GetShippingCents()
	// 每张店铺单商品实付至少 1 分，运费必须小于实付。
	if pay <= 0 || subsidy < 0 || commission < 0 || commission > pay+subsidy || shipping < 0 || shipping >= pay {
		return nil, errs.Invalid("金额不合法")
	}
	// 入账内容：实付/补贴/佣金/运费；没有运费的旧版请求记为 实付/补贴/佣金，售后按旧口径（实付比例）收回补贴。
	base := fmt.Sprintf("%d/%d/%d", pay, subsidy, commission)
	payload := base
	if req.IsSetShippingCents() {
		payload += fmt.Sprintf("/%d", shipping)
	}
	var applied bool
	err := s.ledgerTx(ctx, func(tx *sql.Tx) error {
		applied = false
		o, err := s.lockOrder(ctx, tx, req.GetOrderNo(), shop)
		if err != nil {
			return err
		}
		if o.settled && o.payload != "" {
			// 发布期间新旧订单服务的事件可能互相重放：一方没有运费时，只比对 实付/补贴/佣金。
			legacy := o.payload == base || payload == base
			if o.payload != payload && !(legacy && strings.HasPrefix(o.payload+"/", base+"/")) {
				return errs.Business("PAYLOAD_MISMATCH", "同一订单的入账内容不一致")
			}
			return nil
		}
		if o.refunded > pay {
			return errs.Business("REFUND_EXCEEDS_PAY", fmt.Sprintf("入账前已退款 %d 分，超过实付 %d 分", o.refunded, pay))
		}
		merchantPending := accountRef{ownerMerchant, shop, accMerchantPending}
		platformClearing := accountRef{ownerPlatform, platformOwnerID, accPaidClearing}
		platformComm := accountRef{ownerPlatform, platformOwnerID, accPlatformComm}
		platformSubsidy := accountRef{ownerPlatform, platformOwnerID, accPlatformSubsidy}
		remaining := pay - o.refunded
		// 入账前退款对应的平台券补贴不再转给商家，留在平台补贴账户；按商品实付比例计算，运费不参与。
		kept := subsidy - subsidyShare(subsidy, o.refunded, pay-shipping)
		commFromPay := min(commission, remaining)
		commFromSubsidy := min(commission-commFromPay, kept)
		list := []entry{}
		if merchantPart := remaining - commFromPay; merchantPart > 0 {
			list = append(list, entry{debit: platformClearing, credit: merchantPending, amount: merchantPart})
		}
		if commFromPay > 0 {
			list = append(list, entry{debit: platformClearing, credit: platformComm, amount: commFromPay})
		}
		if commFromSubsidy > 0 {
			list = append(list, entry{debit: platformSubsidy, credit: platformComm, amount: commFromSubsidy, overdraft: true})
		}
		if subsidyPart := kept - commFromSubsidy; subsidyPart > 0 {
			list = append(list, entry{debit: platformSubsidy, credit: merchantPending, amount: subsidyPart, overdraft: true})
		}
		if commFromMerchant := commission - commFromPay - commFromSubsidy; commFromMerchant > 0 {
			_, balances, err := s.lockMerchantBalances(ctx, tx, shop)
			if err != nil {
				return err
			}
			list = append(list, merchantDebit(shop, balances[0], balances[1], false, debit{commFromMerchant, platformComm})...)
		}
		if applied, err = s.applyInTx(ctx, tx, "order_completed", req.GetOrderNo(), entriesFingerprint(list), list); err != nil {
			return err
		}
		// 历史分录指纹能核对实付、补贴和佣金。重放事件的运费不能改变原入账的退款分母。
		ledgerPayload := base
		if applied {
			ledgerPayload = payload
		}
		_, err = tx.ExecContext(ctx, `UPDATE order_ledger SET settle_payload=?, updated_at=UTC_TIMESTAMP(3) WHERE order_no=?`, ledgerPayload, req.GetOrderNo())
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("settlement: 订单入账 %s: %w", req.GetOrderNo(), err)
	}
	return &settlement.PostEntriesResp{Applied: applied}, nil
}

// MoveToAvailable 保留旧 RPC 的线协议，但拒绝绕开订单归属和运营审核直接转账。
func (s *Service) MoveToAvailable(context.Context, *settlement.MoveToAvailableReq) (*settlement.PostEntriesResp, error) {
	return nil, errs.PermissionDenied
}

// Withdraw 提现：锁住本地店铺投影，核对原单后才允许营业店铺新增提现。
// 同主库权威检查启用后，新申请也与商家冻结事务排序。
func (s *Service) Withdraw(ctx context.Context, req *settlement.WithdrawReq) (*settlement.PostEntriesResp, error) {
	shop, amount := req.GetShopId(), req.GetAmountCents()
	if shop <= 0 || amount <= 0 || req.GetBizNo() == "" || len(req.GetBizNo()) > 64 {
		return nil, errs.Invalid("提现参数不合法")
	}
	list := []entry{{debit: accountRef{ownerMerchant, shop, accMerchantAvail}, credit: accountRef{ownerMerchant, shop, accMerchantFrozen}, amount: amount}}
	fingerprint := entriesFingerprint(list)
	var applied bool
	err := s.ledgerTx(ctx, func(tx *sql.Tx) error {
		applied = false
		// 排他锁使同店铺的提现和投影更新依先取得锁的事务排序。
		var status string
		var version int64
		stateErr := tx.QueryRowContext(ctx, `SELECT status, state_version FROM shop_status WHERE shop_id=? FOR UPDATE`, shop).Scan(&status, &version)
		if stateErr != nil && !errors.Is(stateErr, sql.ErrNoRows) {
			return stateErr
		}
		// 取得店铺锁后才做事务的首次快照读，同键前序请求已提交。老单核对不要求投影仍有效。
		var stored int64
		err := tx.QueryRowContext(ctx, `SELECT amount_cents FROM withdrawal WHERE shop_id=? AND idempotency_key=?`, shop, req.GetBizNo()).Scan(&stored)
		if err == nil {
			if stored != amount {
				return withdrawalPayloadMismatch
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		switch {
		case status == "frozen":
			return errs.Business("SHOP_FROZEN", "店铺已被冻结，暂不能提现")
		case version <= 0:
			return errs.Degraded("shop_state")
		case status != "active":
			return errs.Business("SHOP_NOT_ACTIVE", "店铺未处于营业状态，暂不能提现")
		}
		if sources := s.cycleSources; sources != nil {
			if err := sources.lockActiveShop(ctx, tx, shop); err != nil {
				return err
			}
		}
		applied, err = s.applyInTx(ctx, tx, "withdrawal", req.GetBizNo(), fingerprint, list)
		if err != nil {
			return err
		}
		id, err := s.ids.Next()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO withdrawal (id, shop_id, amount_cents, status, idempotency_key, created_at)
VALUES (?, ?, ?, 'frozen', ?, UTC_TIMESTAMP(3))`, id, shop, amount, req.GetBizNo())
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("settlement: 提现: %w", err)
	}
	return &settlement.PostEntriesResp{Applied: applied}, nil
}
