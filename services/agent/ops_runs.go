package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

var issueLabels = []string{"工具选择", "事实错误", "遗漏信息", "响应延迟", "权限问题", "其他"}

// SELECT 只投影明确允许展示的 JSON 字段。用户输入、令牌和工具原文均留在所属服务。
func opsRows(ctx context.Context, q store.Querier, query string, args ...any) ([]map[string]any, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var item map[string]any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&item); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *Service) OpsAI(ctx context.Context, op string, actor int64, raw []byte) (any, error) {
	var q opsapi.AIInput
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, errs.Invalid("智能体运营参数格式错误")
	}
	switch op {
	case "ai-runs", "ai-detail":
		return s.opsRuns(ctx, q, op == "ai-detail")
	case "ai-label":
		if len(q.Labels) == 0 || len(q.Labels) > len(issueLabels) || utf8.RuneCountInString(q.Note) > 300 {
			return nil, errs.Invalid("问题标签或说明不合法")
		}
		seen := map[string]bool{}
		for _, l := range q.Labels {
			if !slices.Contains(issueLabels, l) || seen[l] {
				return nil, errs.Invalid("问题标签不合法")
			}
			seen[l] = true
		}
		err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
			var role string
			err := tx.QueryRowContext(ctx, "SELECT principal->>'$.role' FROM agent_run WHERE id=? FOR UPDATE", q.ID).Scan(&role)
			if errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			}
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM ops_run_label WHERE run_id=?", q.ID); err != nil {
				return err
			}
			for _, l := range q.Labels {
				if _, err := tx.ExecContext(ctx, "INSERT INTO ops_run_label VALUES(?,?)", q.ID, l); err != nil {
					return err
				}
			}
			if q.Suite != 0 {
				var scope string
				err = tx.QueryRowContext(ctx, "SELECT role FROM ops_eval_suite WHERE id=?", q.Suite).Scan(&scope)
				if errors.Is(err, sql.ErrNoRows) {
					return errs.NotFound
				}
				if err != nil {
					return err
				}
				if scope != role {
					return errs.Invalid("运行角色与评测集不匹配")
				}
				_, err = tx.ExecContext(ctx, `INSERT INTO ops_eval_case(suite_id,run_id,label,note,created_by) VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE label=VALUES(label),note=VALUES(note),created_by=VALUES(created_by)`, q.Suite, q.ID, strings.Join(q.Labels, "、"), q.Note, actor)
			}
			return err
		})
		return map[string]any{"id": stringID(q.ID)}, err
	default:
		return s.opsEval(ctx, op, actor, q)
	}
}

func (s *Service) opsRuns(ctx context.Context, q opsapi.AIInput, detail bool) (any, error) {
	where := " FROM agent_run r WHERE 1=1"
	args := []any{}
	if detail {
		where += " AND r.id=?"
		args = append(args, q.ID)
		q.Limit = 1
	} else {
		if q.Actor != "" {
			where += " AND (CAST(r.id AS CHAR)=? OR r.principal->>'$.id'=?)"
			args = append(args, q.Actor, q.Actor)
		}
		if q.Status != "" {
			where += " AND r.status=?"
			args = append(args, q.Status)
		}
		if q.From != nil {
			where += " AND r.created_at>=?"
			args = append(args, q.From.UTC())
		}
		if q.Tool != "" {
			where += " AND EXISTS(SELECT 1 FROM agent_tool_call t WHERE t.run_id=r.id AND t.tool=?)"
			args = append(args, q.Tool)
		}
		if q.Label != "" {
			where += " AND EXISTS(SELECT 1 FROM ops_run_label l WHERE l.run_id=r.id AND l.label=?)"
			args = append(args, q.Label)
		}
	}
	var total int
	if !detail {
		if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*)"+where, args...).Scan(&total); err != nil {
			return nil, err
		}
	}
	items, err := opsRows(ctx, s.DB, `SELECT JSON_OBJECT('id',CAST(r.id AS CHAR),'actor',r.principal->>'$.id','role',r.principal->>'$.role','trigger',r.run_trigger,
 'status',r.status,'created_at',DATE_FORMAT(r.created_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'duration_ms',IF(active_slot IS NULL,TIMESTAMPDIFF(MICROSECOND,r.created_at,r.updated_at) DIV 1000,NULL),
 'tokens',JSON_EXTRACT(run_usage,'$.tokens'),'first_message','消息正文已隐藏','tools',(SELECT COUNT(*) FROM agent_tool_call t WHERE t.run_id=r.id),
 'labels',COALESCE((SELECT JSON_ARRAYAGG(label) FROM ops_run_label l WHERE l.run_id=r.id),JSON_ARRAY()))`+where+" ORDER BY r.created_at DESC,r.id DESC LIMIT ? OFFSET ?", append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, err
	}
	if !detail {
		rows, err := s.DB.QueryContext(ctx, "SELECT DISTINCT tool FROM agent_tool_call ORDER BY tool")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		tools := []string{}
		for rows.Next() {
			var tool string
			if err := rows.Scan(&tool); err != nil {
				return nil, err
			}
			tools = append(tools, tool)
		}
		return map[string]any{"items": items, "total": total, "labels": issueLabels, "tools": tools}, rows.Err()
	}
	if len(items) == 0 {
		return nil, errs.NotFound
	}
	out := items[0]
	out["steps"], err = opsRows(ctx, s.DB, `SELECT step FROM (
 SELECT created_at,1 kind,seq,JSON_OBJECT('kind','message','role',role,'content',CONCAT('正文已隐藏（',CHAR_LENGTH(content),' 字）'),'time',DATE_FORMAT(created_at,'%Y-%m-%dT%H:%i:%s.%fZ')) step FROM agent_message WHERE run_id=?
 UNION ALL SELECT created_at,2,seq,JSON_OBJECT('kind','tool','tool',tool,'args','参数已隐藏','result','结果正文已隐藏','status',status,'latency_ms',latency_ms,'time',DATE_FORMAT(created_at,'%Y-%m-%dT%H:%i:%s.%fZ')) FROM agent_tool_call WHERE run_id=?
 UNION ALL SELECT created_at,3,id,JSON_OBJECT('kind','proposal','title',kind,'status',status,'time',DATE_FORMAT(created_at,'%Y-%m-%dT%H:%i:%s.%fZ')) FROM agent_proposal WHERE run_id=?
 ) steps ORDER BY created_at,kind,seq`, q.ID, q.ID, q.ID)
	if err != nil {
		return nil, err
	}
	out["label_options"] = issueLabels
	out["suites"], err = opsRows(ctx, s.DB, "SELECT JSON_OBJECT('id',CAST(id AS CHAR),'name',name) FROM ops_eval_suite WHERE role=? ORDER BY id", out["role"])
	if err != nil {
		return nil, err
	}
	out["candidates"], err = opsRows(ctx, s.DB, candidateQuery+" WHERE run_id=? ORDER BY id", q.ID)
	return out, err
}
