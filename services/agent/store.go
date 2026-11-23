package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

func (s *Service) CreateConversation(ctx context.Context, p Principal, title string) (Conversation, error) {
	if err := p.Validate(); err != nil {
		return Conversation{}, err
	}
	if p.Act != "user" {
		return Conversation{}, errs.AgentScopeDenied
	}
	if utf8.RuneCountInString(title) > 100 {
		return Conversation{}, errs.Invalid("标题过长")
	}
	id, err := s.IDs.Next()
	if err != nil {
		return Conversation{}, err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO agent_conversation(id,owner_key,title,preview) VALUES (?,?,?,'')`, id, p.Key(), title)
	if err != nil {
		return Conversation{}, err
	}
	return s.Conversation(ctx, p, id)
}
func (s *Service) Conversation(ctx context.Context, p Principal, id int64) (Conversation, error) {
	if err := p.Validate(); err != nil {
		return Conversation{}, err
	}
	var c Conversation
	err := s.DB.QueryRowContext(ctx, `SELECT id,title,preview,updated_at FROM agent_conversation WHERE id=? AND owner_key=?`, id, p.Key()).Scan(&c.ID, &c.Title, &c.Preview, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errs.NotFound
	}
	return c, err
}

const conversationPageSize = 50

func (s *Service) Conversations(ctx context.Context, p Principal, before int64) ([]Conversation, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id,title,preview,updated_at FROM agent_conversation WHERE owner_key=? AND (?=0 OR id<?) ORDER BY id DESC LIMIT ?`, p.Key(), before, before, conversationPageSize+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Conversation{}
	for rows.Next() {
		var c Conversation
		if err := rows.Scan(&c.ID, &c.Title, &c.Preview, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Messages 返回最近 100 条消息；助手消息附带该运行已落库的工具活动、商品卡、电商卡片、预览最新状态与运行状态，
// 与前端 AgentMessage 一致，刷新页面后无需重放事件流。
func (s *Service) Messages(ctx context.Context, p Principal, id int64) ([]Message, error) {
	if _, err := s.Conversation(ctx, p, id); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT m.id,m.role,m.content,m.created_at,m.run_id,r.status FROM (SELECT id,role,content,created_at,seq,run_id FROM agent_message WHERE conversation_id=? ORDER BY seq DESC LIMIT 100) m JOIN agent_run r ON r.id=m.run_id ORDER BY m.seq`, id)
	if err != nil {
		return nil, err
	}
	out := []Message{}
	byRun := map[int64]*Message{}
	for rows.Next() {
		var m Message
		var status string
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &m.CreatedAt, &m.RunID, &status); err != nil {
			rows.Close()
			return nil, err
		}
		if m.Role == "assistant" {
			m.RunStatus = status
		}
		out = append(out, m)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	runs := []any{}
	for i := range out {
		if out[i].Role == "assistant" {
			byRun[out[i].RunID] = &out[i]
			runs = append(runs, out[i].RunID)
		}
	}
	if len(runs) == 0 {
		return out, nil
	}
	in := strings.TrimSuffix(strings.Repeat("?,", len(runs)), ",")
	rows, err = s.DB.QueryContext(ctx, `SELECT run_id,type,payload FROM agent_run_event WHERE run_id IN (`+in+`) AND type IN ('tool.finished','products.presented','card.presented') ORDER BY run_id,seq`, runs...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var run int64
		var kind string
		var payload []byte
		if err := rows.Scan(&run, &kind, &payload); err != nil {
			rows.Close()
			return nil, err
		}
		var e struct {
			Tool     json.RawMessage `json:"tool"`
			Card     json.RawMessage `json:"card"`
			Products json.RawMessage `json:"products"`
		}
		if err := json.Unmarshal(payload, &e); err != nil {
			rows.Close()
			return nil, err
		}
		m := byRun[run]
		switch kind {
		case "tool.finished":
			m.Tools = append(m.Tools, e.Tool)
		case "card.presented":
			m.Cards = append(m.Cards, e.Card)
		case "products.presented":
			m.Products = e.Products
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = s.DB.QueryContext(ctx, `SELECT `+proposalColumns+` FROM agent_proposal WHERE run_id IN (`+in+`) ORDER BY id`, runs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		m := byRun[v.RunID]
		m.Proposals = append(m.Proposals, v)
	}
	return out, rows.Err()
}

// ActiveRun 返回会话中尚未结束的运行 ID；没有时为 0。
func (s *Service) ActiveRun(ctx context.Context, p Principal, conversationID int64) (int64, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM agent_run WHERE conversation_id=? AND owner_key=? AND active_slot=1`, conversationID, p.Key()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

const runColumns = `id,conversation_id,message_id,user_message_id,status,principal,page_context,fence,cancel_requested`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var p, c []byte
	err := row.Scan(&r.ID, &r.ConversationID, &r.MessageID, &r.UserMessageID, &r.Status, &p, &c, &r.Fence, &r.Cancel)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errs.NotFound
	}
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal(p, &r.Principal); err != nil {
		return r, err
	}
	err = json.Unmarshal(c, &r.Context)
	return r, err
}
func (s *Service) GetRun(ctx context.Context, p Principal, id int64) (Run, error) {
	if err := p.Validate(); err != nil {
		return Run{}, err
	}
	return scanRun(s.DB.QueryRowContext(ctx, `SELECT `+runColumns+` FROM agent_run WHERE id=? AND owner_key=?`, id, p.Key()))
}
func (s *Service) Start(ctx context.Context, p Principal, conversationID int64, key, text string, page PageContext) (Run, error) {
	if err := p.Validate(); err != nil {
		return Run{}, err
	}
	if p.Act != "user" {
		return Run{}, errs.AgentScopeDenied
	}
	if key == "" || len(key) > 100 {
		return Run{}, errs.MissingIdempotency
	}
	if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > 2000 {
		return Run{}, errs.Invalid("消息须为 1–2000 字")
	}
	if len(page.ProductID) > 30 || len(page.OrderNo) > 64 || len(page.AftersaleNo) > 64 || len(page.Query) > 300 || len(page.Page) > 40 {
		return Run{}, errs.Invalid("页面上下文不合法")
	}
	input, err := json.Marshal(struct {
		Conversation int64
		Text         string
		Page         PageContext
	}{conversationID, text, page})
	if err != nil {
		return Run{}, err
	}
	fp, err := fingerprint(input)
	if err != nil {
		return Run{}, err
	}
	var r Run
	err = store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_owner_guard(owner_key) VALUES (?) ON DUPLICATE KEY UPDATE owner_key=VALUES(owner_key)`, p.Key()); err != nil {
			return err
		}
		var guard string
		if err := tx.QueryRowContext(ctx, `SELECT owner_key FROM agent_owner_guard WHERE owner_key=? FOR UPDATE`, p.Key()).Scan(&guard); err != nil {
			return err
		}
		var oldFP string
		old, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM agent_run WHERE owner_key=? AND request_key=?`, p.Key(), key))
		if err == nil {
			if err := tx.QueryRowContext(ctx, `SELECT fingerprint FROM agent_run WHERE id=?`, old.ID).Scan(&oldFP); err != nil {
				return err
			}
			if oldFP != fp {
				return errs.IdempotencyReused
			}
			r = old
			return nil
		}
		if !errs.Is(err, errs.NotFound) {
			return err
		}
		r, err = s.enqueueRun(ctx, tx, p, conversationID, key, fp, text, page, "user")
		return err
	})
	return r, err
}

// enqueueRun 在调用方事务内写入排队运行、用户消息、助手占位消息与投递记录。
// trigger 为 user 时限制同一用户最多两个活动运行；托管任务触发的后台运行受冷却与限频约束，只受全局队列上限限制。
func (s *Service) enqueueRun(ctx context.Context, tx *sql.Tx, p Principal, conversationID int64, key, fp, text string, page PageContext, trigger string) (Run, error) {
	pb, err := json.Marshal(p)
	if err != nil {
		return Run{}, err
	}
	cb, err := json.Marshal(page)
	if err != nil {
		return Run{}, err
	}
	var seq int64
	err = tx.QueryRowContext(ctx, `SELECT next_seq FROM agent_conversation WHERE id=? AND owner_key=? FOR UPDATE`, conversationID, p.Key()).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, errs.NotFound
	}
	if err != nil {
		return Run{}, err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_run WHERE conversation_id=? AND active_slot=1`, conversationID).Scan(&n); err != nil {
		return Run{}, err
	}
	if n > 0 {
		return Run{}, errs.New(409, "RUN_IN_PROGRESS", "上一条运行尚未结束")
	}
	if trigger == "user" {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_run WHERE owner_key=? AND active_slot=1`, p.Key()).Scan(&n); err != nil {
			return Run{}, err
		}
		if n >= 2 {
			return Run{}, errs.New(429, "AGENT_CONCURRENCY", "同时最多两个运行")
		}
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_run WHERE status='queued'`).Scan(&n); err != nil {
		return Run{}, err
	}
	if n >= s.QueueLimit {
		return Run{}, errs.New(503, "AGENT_BUSY", "运行队列已满")
	}
	id, err := s.IDs.Next()
	if err != nil {
		return Run{}, err
	}
	mid, err := s.IDs.Next()
	if err != nil {
		return Run{}, err
	}
	uid, err := s.IDs.Next()
	if err != nil {
		return Run{}, err
	}
	r := Run{ID: id, ConversationID: conversationID, MessageID: mid, UserMessageID: uid, Status: "queued", Principal: p, Context: page}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_run(id,conversation_id,owner_key,principal,page_context,request_key,fingerprint,message_id,user_message_id,status,active_slot,run_trigger) VALUES (?,?,?,?,?,?,?,?,?,'queued',1,?)`, id, conversationID, p.Key(), pb, cb, key, fp, mid, uid, trigger)
	if err != nil {
		return Run{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_message(id,conversation_id,seq,role,content,run_id) VALUES (?,?,?,'user',?,?),(?,?,?,'assistant','',?)`, uid, conversationID, seq+1, text, id, mid, conversationID, seq+2, id)
	if err != nil {
		return Run{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE agent_conversation SET next_seq=next_seq+2,preview=?,updated_at=UTC_TIMESTAMP(3) WHERE id=?`, text, conversationID); err != nil {
		return Run{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_run_outbox(run_id) VALUES (?)`, id)
	return r, err
}
func (s *Service) Claim(ctx context.Context, id int64, worker string) (Run, error) {
	var r Run
	err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		n, err := store.Affected(tx.ExecContext(ctx, `UPDATE agent_run SET status='running',owner_worker=?,fence=fence+1,lease_until=UTC_TIMESTAMP(3)+INTERVAL 30 SECOND,updated_at=UTC_TIMESTAMP(3) WHERE id=? AND status='queued' AND cancel_requested=0`, worker, id))
		if err != nil {
			return err
		}
		if n != 1 {
			return LeaseLost
		}
		r, err = scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM agent_run WHERE id=?`, id))
		if err != nil {
			return err
		}
		return addEvent(ctx, tx, id, "run.started", map[string]any{"type": "run.started", "run_id": strconv.FormatInt(id, 10), "message_id": strconv.FormatInt(r.MessageID, 10)})
	})
	return r, err
}
func lockLive(ctx context.Context, tx *sql.Tx, r Run) error {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM agent_run WHERE id=? AND fence=? AND status='running' AND cancel_requested=0 AND lease_until>UTC_TIMESTAMP(3) FOR UPDATE`, r.ID, r.Fence).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return LeaseLost
	}
	return err
}
func addEvent(ctx context.Context, tx *sql.Tx, id int64, kind string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT event_seq FROM agent_run WHERE id=? FOR UPDATE`, id).Scan(&seq); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_run SET event_seq=event_seq+1 WHERE id=?`, id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_run_event(run_id,seq,type,payload) VALUES (?,?,?,?)`, id, seq+1, kind, b)
	return err
}
func (s *Service) Emit(ctx context.Context, r Run, kind string, payload map[string]any) error {
	return store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		if err := lockLive(ctx, tx, r); err != nil {
			return err
		}
		payload["message_id"] = strconv.FormatInt(r.MessageID, 10)
		payload["type"] = kind
		if kind == "message.delta" {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_message SET content=CONCAT(content,?),updated_at=UTC_TIMESTAMP(3) WHERE id=?`, payload["delta"], r.MessageID); err != nil {
				return err
			}
		}
		return addEvent(ctx, tx, r.ID, kind, payload)
	})
}
func (s *Service) Heartbeat(ctx context.Context, r Run) error {
	n, err := store.Affected(s.DB.ExecContext(ctx, `UPDATE agent_run SET lease_until=UTC_TIMESTAMP(3)+INTERVAL 30 SECOND WHERE id=? AND fence=? AND status='running' AND cancel_requested=0 AND lease_until>UTC_TIMESTAMP(3)`, r.ID, r.Fence))
	if err != nil {
		return err
	}
	if n != 1 {
		return LeaseLost
	}
	return nil
}
func (s *Service) Finish(ctx context.Context, r Run, status, code string, usage any) error {
	if status != "succeeded" && status != "failed" && status != "cancelled" && status != "budget_exhausted" && status != "interrupted" {
		return fmt.Errorf("agent: 非法终态 %s", status)
	}
	u, err := json.Marshal(usage)
	if err != nil {
		return err
	}
	return store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		var cancelled bool
		err := tx.QueryRowContext(ctx, `SELECT cancel_requested FROM agent_run WHERE id=? AND fence=? AND status='running' AND lease_until>UTC_TIMESTAMP(3) FOR UPDATE`, r.ID, r.Fence).Scan(&cancelled)
		if errors.Is(err, sql.ErrNoRows) {
			return LeaseLost
		}
		if err != nil {
			return err
		}
		if cancelled {
			status = "cancelled"
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agent_run SET status=?,active_slot=NULL,run_usage=?,error_code=?,fence=fence+1,lease_until=NULL,updated_at=UTC_TIMESTAMP(3) WHERE id=?`, status, u, code, r.ID); err != nil {
			return err
		}
		return addEvent(ctx, tx, r.ID, "run.finished", map[string]any{"type": "run.finished", "message_id": strconv.FormatInt(r.MessageID, 10), "status": status, "usage": usage, "error_code": code})
	})
}
func (s *Service) Cancel(ctx context.Context, p Principal, id int64) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.Act != "user" {
		return errs.AgentScopeDenied
	}
	return store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		r, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM agent_run WHERE id=? AND owner_key=? FOR UPDATE`, id, p.Key()))
		if err != nil {
			return err
		}
		if r.Status != "queued" && r.Status != "running" {
			return nil
		}
		if r.Status == "running" {
			_, err = tx.ExecContext(ctx, `UPDATE agent_run SET cancel_requested=1 WHERE id=?`, id)
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agent_run SET status='cancelled',active_slot=NULL,cancel_requested=1,fence=fence+1,updated_at=UTC_TIMESTAMP(3) WHERE id=?`, id); err != nil {
			return err
		}
		return addEvent(ctx, tx, id, "run.finished", map[string]any{"type": "run.finished", "message_id": strconv.FormatInt(r.MessageID, 10), "status": "cancelled"})
	})
}

// Recover 只结束失去租约的运行；不重新调用模型或工具。
func (s *Service) Recover(ctx context.Context) error {
	return store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+runColumns+` FROM agent_run WHERE status='running' AND lease_until<=UTC_TIMESTAMP(3) ORDER BY id LIMIT 100 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		var runs []Run
		for rows.Next() {
			r, err := scanRun(rows)
			if err != nil {
				rows.Close()
				return err
			}
			runs = append(runs, r)
		}
		err = errors.Join(rows.Err(), rows.Close())
		if err != nil {
			return err
		}
		for _, r := range runs {
			status := "interrupted"
			if r.Cancel {
				status = "cancelled"
			}
			if _, err := tx.ExecContext(ctx, `UPDATE agent_run SET status=?,active_slot=NULL,fence=fence+1,lease_until=NULL,updated_at=UTC_TIMESTAMP(3) WHERE id=?`, status, r.ID); err != nil {
				return err
			}
			if err := addEvent(ctx, tx, r.ID, "run.finished", map[string]any{"type": "run.finished", "message_id": strconv.FormatInt(r.MessageID, 10), "status": status}); err != nil {
				return err
			}
		}
		return nil
	})
}
