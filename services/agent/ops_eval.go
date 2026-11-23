package agent

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	llm "github.com/Zesadv7/voyacart-agent/services/llm-gateway"
)

const candidateQuery = `SELECT JSON_OBJECT('id',CAST(id AS CHAR),'run_id',CAST(run_id AS CHAR),'suite_id',CAST(suite_id AS CHAR),'label',label,'note',note,'created_by',CAST(created_by AS CHAR),'created_at',DATE_FORMAT(created_at,'%Y-%m-%dT%H:%i:%s.%fZ')) FROM ops_eval_case`

const evalObject = `JSON_OBJECT('id',CAST(r.id AS CHAR),'suite_id',CAST(r.suite_id AS CHAR),'model',r.scene,
 'status',IF(r.finished_at IS NULL,'running','finished'),'started_at',DATE_FORMAT(r.started_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'success_rate',IF(r.finished_at IS NULL,NULL,(SELECT IF(SUM(status='unknown')=0,AVG(status='passed'),NULL) FROM ops_eval_result WHERE eval_id=r.id)),
 'p95_ms',(SELECT MIN(duration_ms) FROM (SELECT eval_id,duration_ms,CUME_DIST() OVER(PARTITION BY eval_id ORDER BY duration_ms) pct FROM ops_eval_result WHERE duration_ms IS NOT NULL) ranked WHERE eval_id=r.id AND pct>=0.95))`
const evalSummary = "SELECT " + evalObject + " FROM ops_eval_run r"

func (s *Service) opsEval(ctx context.Context, op string, actor int64, q opsapi.AIInput) (any, error) {
	switch op {
	case "ai-suites":
		items, err := opsRows(ctx, s.DB, `SELECT JSON_OBJECT('id',CAST(s.id AS CHAR),'name',s.name,'role',s.role,'case_count',(SELECT COUNT(*) FROM ops_eval_case c WHERE c.suite_id=s.id AND c.prompt IS NOT NULL),'last_run',(SELECT `+evalObject+` FROM ops_eval_run r WHERE r.suite_id=s.id ORDER BY r.id DESC LIMIT 1)) FROM ops_eval_suite s ORDER BY s.id DESC`)
		if err != nil {
			return nil, err
		}
		candidates, err := opsRows(ctx, s.DB, candidateQuery+" WHERE prompt IS NULL ORDER BY id DESC")
		return map[string]any{"items": items, "candidates": candidates}, err
	case "ai-suite-create":
		name := strings.TrimSpace(q.Name)
		if name == "" || utf8.RuneCountInString(name) > 40 || (q.Role != "buyer" && q.Role != "merchant" && q.Role != "platform") {
			return nil, errs.Invalid("评测集名称或角色不合法")
		}
		id, err := s.IDs.Next()
		if err != nil {
			return nil, err
		}
		_, err = s.DB.ExecContext(ctx, "INSERT INTO ops_eval_suite(id,name,role,request_id) VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE id=id", id, name, q.Role, q.RequestID)
		if err != nil {
			return nil, err
		}
		err = s.DB.QueryRowContext(ctx, "SELECT id FROM ops_eval_suite WHERE request_id=?", q.RequestID).Scan(&id)
		return map[string]string{"id": stringID(id)}, err
	case "ai-case-approve":
		prompt, expected := strings.TrimSpace(q.Prompt), strings.TrimSpace(q.Expected)
		if prompt == "" || expected == "" || utf8.RuneCountInString(prompt) > 1000 || utf8.RuneCountInString(expected) > 300 {
			return nil, errs.Invalid("请填写合成用例及预期回答")
		}
		n, err := store.Affected(s.DB.ExecContext(ctx, "UPDATE ops_eval_case SET prompt=?,expected=? WHERE id=? AND prompt IS NULL", prompt, expected, q.ID))
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, errs.Conflict("候选已处理或不存在")
		}
		return map[string]string{"id": stringID(q.ID)}, nil
	case "ai-eval-start":
		return s.createEval(ctx, actor, q)
	case "ai-eval-runs":
		items, err := opsRows(ctx, s.DB, evalSummary+" ORDER BY r.id DESC LIMIT 100")
		return map[string]any{"items": items}, err
	case "ai-eval-report":
		rows, err := opsRows(ctx, s.DB, evalSummary+" WHERE r.id=?", q.ID)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, errs.NotFound
		}
		rows[0]["cases"], err = opsRows(ctx, s.DB, `SELECT JSON_OBJECT('id',CAST(case_id AS CHAR),'title',title,'status',status,'passed',CASE WHEN status='passed' THEN CAST('true' AS JSON) WHEN status='failed' THEN CAST('false' AS JSON) ELSE NULL END,'duration_ms',duration_ms,'failure',failure) FROM ops_eval_result WHERE eval_id=? ORDER BY case_id`, q.ID)
		return rows[0], err
	default:
		return nil, errs.NotFound
	}
}

func (s *Service) createEval(ctx context.Context, actor int64, q opsapi.AIInput) (any, error) {
	if q.Scene == "" || len(q.Scene) > 64 || q.MaxTokens < 1 || q.MaxTokens > 512 {
		return nil, errs.Invalid("请选择可用模型路由")
	}
	id, err := s.IDs.Next()
	if err != nil {
		return nil, err
	}
	err = store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		var suite int64
		if err := tx.QueryRowContext(ctx, "SELECT id FROM ops_eval_suite WHERE id=? FOR UPDATE", q.Suite).Scan(&suite); errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		} else if err != nil {
			return err
		}
		var prior int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM ops_eval_run WHERE request_id=?", q.RequestID).Scan(&prior)
		if err == nil {
			id = prior
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var busy bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ops_eval_run WHERE suite_id=? AND active_slot=1)", suite).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return errs.Conflict("评测集正在运行")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO ops_eval_run(id,suite_id,scene,max_tokens,request_id,actor_id,active_slot) VALUES(?,?,?,?,?,?,1)", id, suite, q.Scene, q.MaxTokens, q.RequestID, actor); err != nil {
			return err
		}
		n, err := store.Affected(tx.ExecContext(ctx, `INSERT INTO ops_eval_result(eval_id,case_id,title,prompt,expected,status) SELECT ?,id,label,prompt,expected,'queued' FROM ops_eval_case WHERE suite_id=? AND prompt IS NOT NULL`, id, suite))
		if err != nil {
			return err
		}
		if n == 0 {
			return errs.Invalid("评测集尚无已确认用例")
		}
		return nil
	})
	return map[string]string{"id": stringID(id)}, err
}

// 每次领取一个用例，已发出的请求若中断则标记未知，由运营决定是否另发整轮评测。
func (s *Service) RunEvalCase(ctx context.Context) error {
	var run, id, actor int64
	var scene, prompt, expected string
	var maxTokens int
	var stale bool
	err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT eval_id,case_id,prompt,expected,status='running' FROM ops_eval_result
 WHERE status='queued' OR (status='running' AND started_at<UTC_TIMESTAMP(3)-INTERVAL 5 MINUTE)
 ORDER BY eval_id,case_id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&run, &id, &prompt, &expected, &stale)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if stale {
			return nil
		}
		if err := tx.QueryRowContext(ctx, "SELECT scene,actor_id,max_tokens FROM ops_eval_run WHERE id=?", run).Scan(&scene, &actor, &maxTokens); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE ops_eval_result SET status='running',started_at=UTC_TIMESTAMP(3) WHERE eval_id=? AND case_id=?", run, id)
		return err
	})
	if err != nil || run == 0 {
		return err
	}
	status, failure := "unknown", "执行中断，调用结果未知"
	var duration, tokens any
	if !stale {
		var reply strings.Builder
		call, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		start := time.Now()
		usage, err := s.Model.Stream(call, llm.Request{CallID: "eval:" + stringID(run) + ":" + stringID(id), RunID: "eval:" + stringID(run), Subject: "ops:" + stringID(actor), Scene: scene, Messages: []llm.Message{{Role: "user", Content: prompt}}, MaxTokens: maxTokens}, func(c llm.Chunk) error {
			for _, v := range c.Choices {
				if v.Index == 0 {
					reply.WriteString(v.Delta.Content)
				}
			}
			return nil
		})
		if err != nil {
			failure = "模型调用未完成，结果未知"
		} else {
			duration = time.Since(start).Milliseconds()
			if usage != nil {
				tokens = usage.Total
			}
			status, failure = "failed", "回答与预期不一致"
			if strings.TrimSpace(reply.String()) == expected {
				status, failure = "passed", ""
			}
		}
	}
	return store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		// 父记录串行化最后两个用例的完成，确保最后一个释放评测集。
		var parent int64
		if err := tx.QueryRowContext(ctx, "SELECT id FROM ops_eval_run WHERE id=? FOR UPDATE", run).Scan(&parent); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE ops_eval_result SET status=?,failure=NULLIF(?,''),duration_ms=?,tokens=? WHERE eval_id=? AND case_id=? AND status='running'", status, failure, duration, tokens, run, id)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE ops_eval_run SET active_slot=NULL,finished_at=UTC_TIMESTAMP(3) WHERE id=? AND active_slot=1 AND NOT EXISTS (SELECT 1 FROM ops_eval_result WHERE eval_id=? AND status IN ('queued','running'))`, run, run)
		return err
	})
}
