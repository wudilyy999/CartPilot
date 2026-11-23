package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const maxAgentClaimTemplates = 50

// 指纹覆盖模板身份、范围、规则、有效期、发放状态；全局已领量单独判断余量。
// 其他用户领取一张但仍有库存时，不使本用户已经确认的领取预览失效。
func agentClaimTemplateFingerprint(t *marketing.Template) (string, error) {
	raw, err := json.Marshal(struct {
		ID     int64
		Input  *marketing.TemplateInput
		Status string
	}{t.GetId(), t.GetInput(), t.GetStatus()})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func validClaimDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s *Service) PreviewAgentClaim(ctx context.Context, req *marketing.PreviewAgentClaimReq) (*marketing.AgentClaimPreview, error) {
	ids := slices.Clone(req.GetTemplateIds())
	slices.Sort(ids)
	if req.GetUserId() <= 0 || len(ids) == 0 || len(ids) > maxAgentClaimTemplates || ids[0] <= 0 || len(slices.Compact(ids)) != len(ids) {
		return nil, errs.Invalid("用户或领券模板不合法")
	}
	args := make([]any, 1, len(ids)+1)
	args[0] = req.GetUserId()
	for _, id := range ids {
		args = append(args, id)
	}
	marks := strings.Repeat("?,", len(ids)-1) + "?"
	rows, err := s.db.QueryContext(ctx, `SELECT `+templateColumns+`, (SELECT COUNT(*) FROM user_coupon c WHERE c.template_id=t.id AND c.user_id=?)
FROM coupon_template t WHERE t.id IN (`+marks+`) ORDER BY t.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &marketing.AgentClaimPreview{Lines: []*marketing.AgentClaimPreviewLine{}}
	now := time.Now().UTC()
	for rows.Next() {
		var mine int32
		t, err := scanTemplate(rows, &mine)
		if err != nil {
			return nil, err
		}
		in := t.GetInput()
		if err := claimAvailability(t.GetStatus(), time.UnixMilli(in.GetValidFromMs()), time.UnixMilli(in.GetValidToMs()), now, in.GetTotal(), t.GetClaimed()); err != nil {
			return nil, err
		}
		if mine >= in.GetPerUserLimit() {
			return nil, errs.Business("COUPON_LIMIT_REACHED", "已达限领")
		}
		fingerprint, err := agentClaimTemplateFingerprint(t)
		if err != nil {
			return nil, err
		}
		out.Lines = append(out.Lines, &marketing.AgentClaimPreviewLine{Template: t, Mine: mine, TemplateFingerprint: fingerprint})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out.Lines) != len(ids) {
		return nil, errs.Business("COUPON_NOT_FOUND", "部分券不可领")
	}
	return out, nil
}

func scanAgentClaimReceipt(row *sql.Row) (*marketing.AgentClaimReceipt, string, error) {
	out := &marketing.AgentClaimReceipt{}
	var digest string
	var coupons []byte
	if err := row.Scan(&out.Status, &out.Fingerprint, &digest, &coupons); err != nil {
		return nil, "", err
	}
	if len(coupons) > 0 {
		if err := json.Unmarshal(coupons, &out.CouponIds); err != nil {
			return nil, "", err
		}
	}
	return out, digest, nil
}

func (s *Service) ExecuteAgentClaim(ctx context.Context, req *marketing.AgentClaimReq) (*marketing.AgentClaimReceipt, error) {
	ref := req.GetRef()
	lines := slices.Clone(req.GetLines())
	if ref.GetUserId() <= 0 || ref.GetProposalId() <= 0 || !validClaimDigest(req.GetFingerprint()) || len(lines) == 0 || len(lines) > maxAgentClaimTemplates {
		return nil, errs.Invalid("领券预览参数不合法")
	}
	slices.SortFunc(lines, func(a, b *marketing.AgentClaimLine) int { return cmp.Compare(a.GetTemplateId(), b.GetTemplateId()) })
	for i, line := range lines {
		if line.GetTemplateId() <= 0 || line.GetExpectedMine() < 0 || !validClaimDigest(line.GetTemplateFingerprint()) ||
			i > 0 && line.GetTemplateId() == lines[i-1].GetTemplateId() {
			return nil, errs.Invalid("领券预览模板不合法或重复")
		}
	}
	raw, err := json.Marshal(lines)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	var out *marketing.AgentClaimReceipt
	noCommit, err := store.TxWithRollback(ctx, s.db, func(tx *sql.Tx) error {
		// 同一提案先争用唯一回执；重复执行等前一笔事务提交后读到终态。
		if _, err := tx.ExecContext(ctx, `INSERT INTO marketing_agent_claim_receipt(user_id,proposal_id,fingerprint,request_digest,status)
VALUES (?,?,?,?,'pending') ON DUPLICATE KEY UPDATE user_id=user_id`,
			ref.GetUserId(), ref.GetProposalId(), req.GetFingerprint(), digest); err != nil {
			return err
		}
		var savedDigest string
		out, savedDigest, err = scanAgentClaimReceipt(tx.QueryRowContext(ctx, `SELECT status,fingerprint,request_digest,coupon_ids
FROM marketing_agent_claim_receipt WHERE user_id=? AND proposal_id=? FOR UPDATE`, ref.GetUserId(), ref.GetProposalId()))
		if err != nil {
			return err
		}
		if out.GetFingerprint() != req.GetFingerprint() || savedDigest != digest {
			return errs.IdempotencyReused
		}
		if out.GetStatus() != "pending" {
			return nil
		}

		// 按模板 ID 升序拿齐行锁，再读取用户已领张数；与普通 Claim 使用同一模板锁。
		templates := make([]*marketing.Template, 0, len(lines))
		for _, line := range lines {
			t, err := scanTemplate(tx.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM coupon_template t WHERE t.id=? FOR UPDATE`, line.GetTemplateId()))
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			templates = append(templates, t)
		}
		valid := len(templates) == len(lines)
		now := time.Now().UTC()
		for i, t := range templates {
			if !valid {
				break
			}
			in := t.GetInput()
			fingerprint, err := agentClaimTemplateFingerprint(t)
			if err != nil {
				return err
			}
			if fingerprint != lines[i].GetTemplateFingerprint() ||
				claimAvailability(t.GetStatus(), time.UnixMilli(in.GetValidFromMs()), time.UnixMilli(in.GetValidToMs()), now, in.GetTotal(), t.GetClaimed()) != nil {
				valid = false
				break
			}
			var mine int32
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_coupon WHERE template_id=? AND user_id=?`, t.GetId(), ref.GetUserId()).Scan(&mine); err != nil {
				return err
			}
			if mine != lines[i].GetExpectedMine() || mine >= in.GetPerUserLimit() {
				valid = false
				break
			}
		}
		out.Status = "stale"
		var couponJSON []byte
		if valid {
			for i, t := range templates {
				id, err := s.issueCoupon(ctx, tx, ref.GetUserId(), t.GetId(), lines[i].GetExpectedMine(), "", time.UnixMilli(t.GetInput().GetValidToMs()).UTC(), now)
				if err != nil {
					return err
				}
				out.CouponIds = append(out.CouponIds, id)
			}
			out.Status = "executed"
			couponJSON, err = json.Marshal(out.GetCouponIds())
			if err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE marketing_agent_claim_receipt SET status=?,coupon_ids=? WHERE user_id=? AND proposal_id=?`,
			out.GetStatus(), couponJSON, ref.GetUserId(), ref.GetProposalId())
		return err
	})
	if err != nil {
		if !noCommit || errs.Is(err, errs.IdempotencyReused) {
			return nil, err
		}
		s.log.WarnContext(ctx, "助手领券事务已回滚", "proposal_id", ref.GetProposalId(), "err", err)
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		// 同一唯一键裁决确定失败与并发执行成功；不覆盖先写入的终态。
		if _, saveErr := s.db.ExecContext(saveCtx, `INSERT INTO marketing_agent_claim_receipt(user_id,proposal_id,fingerprint,request_digest,status)
VALUES (?,?,?,?,'failed') ON DUPLICATE KEY UPDATE user_id=user_id`, ref.GetUserId(), ref.GetProposalId(), req.GetFingerprint(), digest); saveErr != nil {
			return nil, errors.Join(err, saveErr)
		}
		saved, savedDigest, readErr := scanAgentClaimReceipt(s.db.QueryRowContext(saveCtx, `SELECT status,fingerprint,request_digest,coupon_ids
FROM marketing_agent_claim_receipt WHERE user_id=? AND proposal_id=?`, ref.GetUserId(), ref.GetProposalId()))
		if readErr != nil {
			return nil, errors.Join(err, readErr)
		}
		if saved.GetFingerprint() != req.GetFingerprint() || savedDigest != digest {
			return nil, errs.IdempotencyReused
		}
		return saved, nil
	}
	return out, nil
}

func (s *Service) GetAgentClaimReceipt(ctx context.Context, ref *marketing.AgentClaimRef) (*marketing.AgentClaimReceipt, error) {
	if ref.GetUserId() <= 0 || ref.GetProposalId() <= 0 {
		return nil, errs.Invalid("用户或提案不合法")
	}
	out, _, err := scanAgentClaimReceipt(s.db.QueryRowContext(ctx, `SELECT status,fingerprint,request_digest,coupon_ids
FROM marketing_agent_claim_receipt WHERE user_id=? AND proposal_id=?`, ref.GetUserId(), ref.GetProposalId()))
	if errors.Is(err, sql.ErrNoRows) {
		return &marketing.AgentClaimReceipt{Status: "not_found"}, nil
	}
	return out, err
}
