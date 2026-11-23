package agent

import (
	"context"
	"database/sql"
	"errors"
	"time"

	api "github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (s *Service) GetRuntimeMetrics(ctx context.Context, req *api.MetricsReq) (*api.RuntimeMetrics, error) {
	if req.FromMs <= 0 || req.ToMs <= req.FromMs || req.ToMs-req.FromMs > (31*24*time.Hour).Milliseconds() {
		return nil, errs.Invalid("统计区间须大于 0 且不超过 31 天")
	}
	ctx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
	defer cancel()
	from, to := time.UnixMilli(req.FromMs).UTC(), time.UnixMilli(req.ToMs).UTC()
	out := &api.RuntimeMetrics{Daily: []*api.RunDaily{}, Tools: []*api.ToolMetric{}}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT DATE_FORMAT(created_at,'%Y-%m-%d'),COUNT(*),
SUM(active_slot IS NULL),SUM(status='succeeded'),
SUM(CASE WHEN active_slot IS NULL THEN TIMESTAMPDIFF(MICROSECOND,created_at,updated_at) DIV 1000 ELSE 0 END)
FROM agent_run WHERE created_at>=? AND created_at<? GROUP BY 1 ORDER BY 1`, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		v := &api.RunDaily{}
		if err := rows.Scan(&v.Date, &v.Runs, &v.Terminal, &v.Succeeded, &v.DurationMs); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		out.Daily = append(out.Daily, v)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT tool,COUNT(*),SUM(status<>'succeeded'),
MAX(CASE WHEN position=CEIL(total*.95) THEN latency_ms ELSE 0 END)
FROM (SELECT tool,status,latency_ms,ROW_NUMBER() OVER(PARTITION BY tool ORDER BY latency_ms) position,
COUNT(*) OVER (PARTITION BY tool) total
FROM agent_tool_call WHERE created_at>=? AND created_at<?) ranked GROUP BY tool ORDER BY COUNT(*) DESC, tool`, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		v := &api.ToolMetric{}
		if err := rows.Scan(&v.Tool, &v.Calls, &v.Failures, &v.P95Ms); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		out.Tools = append(out.Tools, v)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, `SELECT
 (SELECT COUNT(*) FROM agent_proposal WHERE created_at>=? AND created_at<?),
 (SELECT COUNT(*) FROM agent_proposal WHERE decided_at>=? AND decided_at<?),
 (SELECT COUNT(*) FROM agent_proposal WHERE decided_at>=? AND decided_at<? AND decision='approve'),
 (SELECT COUNT(*) FROM automation_trigger WHERE created_at>=? AND created_at<? AND outcome='fired')`, from, to, from, to, from, to, from, to).
		Scan(&out.ProposalsCreated, &out.ProposalsDecided, &out.ProposalsConfirmed, &out.AutomationTriggers)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}
