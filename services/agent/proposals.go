package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

func merchantWriteKind(kind string) bool {
	return kind == "price_changes" || kind == "inventory_adjustments"
}

const proposalColumns = `id,owner_key,conversation_id,run_id,kind,required_scope,payload,snapshot,fingerprint,title,preview_lines,effect,rationale,status,version,decided_version,decision,expires_at,result,diff`

func scanProposal(row interface{ Scan(...any) error }) (Proposal, error) {
	var p Proposal
	var result, diff []byte
	err := row.Scan(&p.ID, &p.Owner, &p.ConversationID, &p.RunID, &p.Kind, &p.Scope, &p.Payload, &p.Snapshot, &p.Fingerprint, &p.Title, &p.Lines, &p.Effect, &p.Rationale, &p.Status, &p.Version, &p.DecidedVersion, &p.Decision, &p.ExpiresAt, &result, &diff)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errs.NotFound
	}
	p.Result = result
	p.Diff = diff
	return p, err
}

// ProposalFingerprint 将已验证的预览内容与领域执行请求绑定。
func ProposalFingerprint(kind string, payload, snapshot json.RawMessage) (string, error) {
	k, err := json.Marshal(kind)
	if err != nil {
		return "", err
	}
	return fingerprint(k, payload, snapshot)
}
func fresh(source string, at time.Time) error {
	if source == "" || at.IsZero() || time.Since(at) > 5*time.Minute || time.Until(at) > time.Minute {
		return errs.New(502, "TOOL_FACTS_INVALID", "工具事实缺少来源或已过期")
	}
	return nil
}
func (s *Service) SaveProposal(ctx context.Context, r Run, t Definition, v Preview, rationale string) (Proposal, error) {
	return s.saveProposal(ctx, r, t.Kind, t.Scope, v, rationale, true)
}

func (s *Service) saveProposal(ctx context.Context, r Run, kind, scope string, v Preview, rationale string, requireLive bool) (Proposal, error) {
	if err := fresh(v.Source, v.VerifiedAt); err != nil {
		return Proposal{}, err
	}
	if !json.Valid(v.Payload) || !json.Valid(v.Snapshot) || !json.Valid(v.Lines) || v.Title == "" {
		return Proposal{}, errs.New(502, "PREVIEW_INVALID", "平台预览不完整")
	}
	fp, err := ProposalFingerprint(kind, v.Payload, v.Snapshot)
	if err != nil {
		return Proposal{}, err
	}
	id, err := s.IDs.Next()
	if err != nil {
		return Proposal{}, err
	}
	p := Proposal{ID: id, Owner: r.Principal.Key(), ConversationID: r.ConversationID, RunID: r.ID, Kind: kind, Scope: scope, Payload: v.Payload, Snapshot: v.Snapshot, Fingerprint: fp, Title: v.Title, Lines: v.Lines, Effect: v.Effect, Rationale: rationale, Status: "pending", Version: 1, ExpiresAt: time.Now().UTC().Add(30 * time.Minute).Truncate(time.Millisecond)}
	err = store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		if requireLive {
			if err := lockLive(ctx, tx, r); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO agent_proposal(id,owner_key,conversation_id,run_id,kind,required_scope,payload,snapshot,fingerprint,title,preview_lines,effect,rationale,expires_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.ID, p.Owner, p.ConversationID, p.RunID, p.Kind, p.Scope, p.Payload, p.Snapshot, p.Fingerprint, p.Title, p.Lines, p.Effect, p.Rationale, p.ExpiresAt)
		if err != nil {
			return err
		}
		return addEvent(ctx, tx, r.ID, "proposal.created", map[string]any{"type": "proposal.created", "message_id": strconv.FormatInt(r.MessageID, 10), "proposal": p})
	})
	return p, err
}
func (s *Service) Proposals(ctx context.Context, p Principal, status string) ([]Proposal, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+proposalColumns+` FROM agent_proposal WHERE owner_key=? AND (?='' OR status=?) ORDER BY id DESC LIMIT 100`, p.Key(), status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Proposal{}
	for rows.Next() {
		v, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Service) Proposal(ctx context.Context, p Principal, id int64) (Proposal, error) {
	if err := p.Validate(); err != nil {
		return Proposal{}, err
	}
	return scanProposal(s.DB.QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM agent_proposal WHERE id=? AND owner_key=?`, id, p.Key()))
}

// Decide 只有用户身份可进入。用户只提交看到的版本；内容指纹由服务端按落库的 payload 与快照重算核对，
// 领域执行时再用同一指纹核对当前事实。并发或重试读回原决策，不再次调用 Execute。
func (s *Service) Decide(ctx context.Context, p Principal, credential string, id, version int64, decision string) (Proposal, error) {
	if err := p.Validate(); err != nil {
		return Proposal{}, err
	}
	if p.Act != "user" {
		return Proposal{}, errs.AgentScopeDenied
	}
	if decision != "approve" && decision != "reject" {
		return Proposal{}, errs.Invalid("decision 只能是 approve/reject")
	}
	var proposal Proposal
	execute := false
	err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		var err error
		proposal, err = scanProposal(tx.QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM agent_proposal WHERE id=? AND owner_key=? FOR UPDATE`, id, p.Key()))
		if err != nil {
			return err
		}
		if !p.Has(proposal.Scope) {
			return errs.PermissionDenied
		}
		bound := p.Role == "buyer" && (proposal.Kind == CheckoutSubmitKind || proposal.Kind == "cart_changes" || proposal.Kind == "aftersale" || proposal.Kind == "coupon_claims")
		if bound && proposal.Kind == "cart_changes" && decision == "approve" {
			var payload struct{ Mode string }
			if err := json.Unmarshal(proposal.Payload, &payload); err != nil {
				return err
			}
			if payload.Mode != CartRemoveMode && payload.Mode != CartWriteMode {
				if proposal.Status == "pending" || proposal.Status == "executing" {
					return ApprovalUnavailable
				}
				bound = false
			}
		}
		if bound && (proposal.Kind == "aftersale" || proposal.Kind == "coupon_claims") && decision == "approve" && (proposal.Status == "pending" || proposal.Status == "executing") {
			var payload struct{ Mode string }
			if err := json.Unmarshal(proposal.Payload, &payload); err != nil {
				return err
			}
			if (proposal.Kind == "aftersale" && payload.Mode != AftersaleApplyMode) || (proposal.Kind == "coupon_claims" && payload.Mode != CouponClaimsMode) {
				return ApprovalUnavailable
			}
		}
		if p.Role == "merchant" && decision == "approve" && !merchantWriteKind(proposal.Kind) && proposal.Kind != "automation" {
			return ApprovalUnavailable
		}
		if p.Role == "merchant" && merchantWriteKind(proposal.Kind) && decision == "approve" {
			var session sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT JSON_UNQUOTE(JSON_EXTRACT(principal,'$.merchant_session_id')) FROM agent_run WHERE id=? AND conversation_id=? AND owner_key=?`, proposal.RunID, proposal.ConversationID, proposal.Owner).Scan(&session); err != nil {
				return err
			}
			if p.MerchantSessionID == "" || p.MerchantSessionID != session.String {
				return errs.AgentScopeDenied
			}
		}
		if bound && decision == "approve" {
			var session sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT JSON_UNQUOTE(JSON_EXTRACT(principal,'$.buyer_session_id'))
				FROM agent_run WHERE id=? AND conversation_id=? AND owner_key=?`,
				proposal.RunID, proposal.ConversationID, proposal.Owner).Scan(&session); err != nil {
				return err
			}
			if p.BuyerSessionID == "" || p.BuyerSessionID != session.String {
				return errs.AgentScopeDenied
			}
		}
		if proposal.Status != "pending" {
			if proposal.DecidedVersion == version && proposal.Decision == decision {
				return nil
			}
			return errs.Conflict(proposal.Status)
		}
		if proposal.Version != version {
			return errs.VersionMismatch
		}
		computed, err := ProposalFingerprint(proposal.Kind, proposal.Payload, proposal.Snapshot)
		if err != nil {
			return err
		}
		if computed != proposal.Fingerprint {
			return errs.New(409, "PROPOSAL_INTEGRITY", "预览内容指纹不一致")
		}
		var expired bool
		if err := tx.QueryRowContext(ctx, `SELECT expires_at<=UTC_TIMESTAMP(3) FROM agent_proposal WHERE id=?`, id).Scan(&expired); err != nil {
			return err
		}
		status := "executing"
		if expired {
			status = "expired"
		} else if decision == "reject" {
			status = "rejected"
		} else {
			execute = true
		}
		if execute && credential == "" {
			return errs.Unauthenticated
		}
		session := ""
		if execute && p.Role == "buyer" && (proposal.Kind == "automation" || bound) {
			session = p.BuyerSessionID
			if session == "" {
				return errs.Unauthenticated
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE agent_proposal SET status=?,version=version+1,decided_version=?,decision=?,buyer_decision_session=?,decided_at=UTC_TIMESTAMP(3),updated_at=UTC_TIMESTAMP(3) WHERE id=?`, status, version, decision, session, id)
		if err != nil {
			return err
		}
		proposal.Status = status
		proposal.Version++
		proposal.DecidedVersion = version
		proposal.Decision = decision
		return addEvent(ctx, tx, proposal.RunID, "proposal.updated", map[string]any{"type": "proposal.updated", "proposal": proposal})
	})
	if err != nil {
		return Proposal{}, err
	}
	if !execute {
		return proposal, nil
	}
	if proposal.Kind == "automation" {
		if err := s.executeAutomation(ctx, id); err != nil {
			return proposal, err
		}
		return s.Proposal(ctx, p, id)
	}
	a := Authority{Principal: p, RunID: strconv.FormatInt(proposal.RunID, 10), Token: credential}
	out, err := s.Commerce.Execute(ctx, a, Execution{ProposalID: strconv.FormatInt(id, 10), Kind: proposal.Kind, Payload: proposal.Payload, Snapshot: proposal.Snapshot, Fingerprint: proposal.Fingerprint})
	if err != nil {
		// 网关在调用领域前返回的鉴权拒绝已有确定结果。
		e, ok := errs.As(err)
		if !ok || (e.Code != errs.Unauthenticated.Code && e.Code != errs.AgentScopeDenied.Code) {
			return proposal, errors.Join(errs.OutcomeUnknown, err)
		}
		out = Outcome{Status: "failed", Result: json.RawMessage(`{"message":"用户授权校验未通过，本次未执行。"}`)}
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := s.settleProposal(saveCtx, id, out); err != nil {
		return proposal, err
	}
	return s.Proposal(ctx, p, id)
}
func (s *Service) settleProposal(ctx context.Context, id int64, out Outcome) error {
	switch out.Status {
	case "processing", "not_found":
		return nil
	case "executed", "stale", "failed":
	default:
		return errs.New(502, "EXECUTION_STATUS_INVALID", "领域返回了未知执行状态")
	}
	// 领域响应是系统边界：结果须与前端 Proposal.result {message, link?} 和 diff string[] 一致。
	if out.Status == "executed" || out.Status == "failed" {
		var result struct {
			Message string `json:"message"`
			Link    string `json:"link"`
		}
		if err := json.Unmarshal(out.Result, &result); err != nil || result.Message == "" {
			return errs.New(502, "EXECUTION_RESULT_INVALID", "领域执行结果缺少 message")
		}
	}
	if out.Status == "stale" {
		var diff []string
		if err := json.Unmarshal(out.Diff, &diff); err != nil || len(diff) == 0 {
			return errs.New(502, "EXECUTION_RESULT_INVALID", "事实变化须列出差异")
		}
	}
	return store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		p, err := scanProposal(tx.QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM agent_proposal WHERE id=? FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if p.Status != "executing" {
			return nil
		}
		var result, diff any
		if len(out.Result) > 0 {
			result = out.Result
		}
		if len(out.Diff) > 0 {
			diff = out.Diff
		}
		_, err = tx.ExecContext(ctx, `UPDATE agent_proposal SET status=?,result=?,diff=?,executed_at=IF(?='executed',UTC_TIMESTAMP(3),NULL),updated_at=UTC_TIMESTAMP(3) WHERE id=?`, out.Status, result, diff, out.Status, id)
		if err != nil {
			return err
		}
		p.Status = out.Status
		p.Result = out.Result
		p.Diff = out.Diff
		return addEvent(ctx, tx, p.RunID, "proposal.updated", map[string]any{"type": "proposal.updated", "proposal": p})
	})
}

// ReconcileProposals 是只读查单，不因 not_found/超时/重启再次执行。
func (s *Service) ReconcileProposals(ctx context.Context) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,owner_key,kind,reconcile_checked_at FROM agent_proposal WHERE status='executing' ORDER BY reconcile_checked_at,id LIMIT 100`)
	if err != nil {
		return err
	}
	type pending struct {
		id          int64
		owner, kind string
		checkedAt   sql.NullTime
	}
	var all []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.owner, &p.kind, &p.checkedAt); err != nil {
			rows.Close()
			return err
		}
		all = append(all, p)
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	var failures []error
	for _, p := range all {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		// 每次尝试都排到队尾。独立时间列保留原始批准和状态变更时间。
		n, err := store.Affected(s.DB.ExecContext(ctx, `UPDATE agent_proposal SET reconcile_checked_at=UTC_TIMESTAMP(6)
			WHERE id=? AND status='executing' AND reconcile_checked_at <=> ?`, p.id, p.checkedAt))
		if err != nil {
			failures = append(failures, fmt.Errorf("提案 %d 记录查单时间: %w", p.id, err))
			continue
		}
		if n == 0 {
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if p.kind == "automation" {
			// 本地任务按预览 ID 幂等创建（uk_proposal），确认后进程中断时在这里补完。
			err = s.executeAutomation(checkCtx, p.id)
		} else {
			var out Outcome
			out, err = s.Commerce.Lookup(checkCtx, p.owner, p.kind, strconv.FormatInt(p.id, 10))
			if err == nil {
				err = s.settleProposal(checkCtx, p.id, out)
			}
		}
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("提案 %d 对账: %w", p.id, err))
		}
	}
	return errors.Join(failures...)
}
