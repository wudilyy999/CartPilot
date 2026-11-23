package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/buyerevents"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/redis/go-redis/v9"
)

// SQL 序号就是 Stream ID。提交响应丢失后的同序号投递只确认已有记录。
const publishEventScript = `
if #redis.call('XRANGE',KEYS[1],ARGV[1],ARGV[1])==0 then
 redis.call('XADD',KEYS[1],ARGV[1],'type',ARGV[2],'data',ARGV[3])
end
if ARGV[2]=='run.finished' then redis.call('EXPIRE',KEYS[1],86400) end
return 1`

const eventPageSize = 128

func (s *Service) Publish(ctx context.Context) error {
	// 每次事务持有一批 outbox 行；多个发布者不能越过尚未投递的较早序号。
	return store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT run_id FROM agent_run_outbox WHERE delivered=0 ORDER BY run_id LIMIT 100 FOR UPDATE`)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		err = errors.Join(rows.Err(), rows.Close())
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.Redis.XAdd(ctx, &redis.XAddArgs{Stream: s.Prefix + "agent:runs", Values: map[string]any{"run_id": id}}).Err(); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE agent_run_outbox SET delivered=1 WHERE run_id=?`, id); err != nil {
				return err
			}
		}
		rows, err = tx.QueryContext(ctx, `SELECT run_id,seq,type,payload,CASE WHEN type IN ('proposal.created','proposal.updated')
 THEN (SELECT owner_key FROM agent_run WHERE id=e.run_id) ELSE '' END
 FROM agent_run_event e WHERE delivered=0 ORDER BY run_id,seq LIMIT 200 FOR UPDATE`)
		if err != nil {
			return err
		}
		type entry struct {
			run, seq int64
			kind     string
			owner    string
			data     []byte
		}
		var entries []entry
		for rows.Next() {
			var e entry
			if err := rows.Scan(&e.run, &e.seq, &e.kind, &e.data, &e.owner); err != nil {
				rows.Close()
				return err
			}
			entries = append(entries, e)
		}
		err = errors.Join(rows.Err(), rows.Close())
		if err != nil {
			return err
		}
		for _, e := range entries {
			run, seq := stringID(e.run), stringID(e.seq)
			if err := s.Redis.Eval(ctx, publishEventScript, []string{s.Prefix + "run:" + run}, seq+"-0", e.kind, e.data).Err(); err != nil {
				return err
			}
			if owner, buyer := strings.CutPrefix(e.owner, "buyer:"); buyer {
				raw, _ := strings.CutSuffix(owner, ":0")
				uid, err := strconv.ParseInt(raw, 10, 64)
				if err != nil {
					return err
				}
				if err := buyerevents.Publish(ctx, s.Redis, s.Prefix, uid, "agent:"+run+":"+seq, "proposal.updated"); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE agent_run_event SET delivered=1 WHERE run_id=? AND seq=?`, e.run, e.seq); err != nil {
				return err
			}
		}
		return nil
	})
}

var cursorPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,18})-0$`)

// Events 返回游标之后的事件；断开订阅不取消后台运行。
func (s *Service) Events(ctx context.Context, p Principal, id int64, after string, block time.Duration) ([]Event, bool, error) {
	if err := p.Validate(); err != nil {
		return nil, false, err
	}
	if after == "" {
		after = "0-0"
	}
	if !cursorPattern.MatchString(after) {
		return nil, false, errs.Invalid("Last-Event-ID 不是本运行的 Stream 游标")
	}
	n, err := strconv.ParseInt(after[:len(after)-2], 10, 64)
	if err != nil {
		return nil, false, errs.Invalid("游标过大")
	}
	var seq int64
	var status string
	var expired bool
	err = s.DB.QueryRowContext(ctx, `SELECT event_seq,status,updated_at<UTC_TIMESTAMP(3)-INTERVAL 24 HOUR FROM agent_run WHERE id=? AND owner_key=?`, id, p.Key()).Scan(&seq, &status, &expired)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, errs.NotFound
	}
	if err != nil {
		return nil, false, err
	}
	if n > seq {
		return nil, false, errs.Invalid("游标超出运行事件范围")
	}
	if block < 0 || block > 5*time.Second {
		return nil, false, errs.Invalid("事件等待须在 0–5 秒内")
	}
	if status != "queued" && status != "running" {
		if expired {
			return nil, true, eventsExpired
		}
		// 终态与终帧同事务写入 MySQL；即使 Redis 被清空或 outbox 尚未发布，也可以立即续传。
		events, err := s.storedEvents(ctx, id, n, seq)
		return events, err == nil && n+int64(len(events)) == seq, err
	}
	// Redis 的 Block=0 表示无限阻塞；即时读取必须使用负值。
	if block == 0 {
		block = -1
	}
	streams, err := s.Redis.XRead(ctx, &redis.XReadArgs{Streams: []string{s.Prefix + "run:" + strconv.FormatInt(id, 10), after}, Count: eventPageSize, Block: block}).Result()
	if errors.Is(err, redis.Nil) {
		events, err := s.storedEvents(ctx, id, n, seq)
		return events, false, err
	}
	if err != nil {
		return nil, false, err
	}
	out := []Event{}
	for _, stream := range streams {
		for _, m := range stream.Messages {
			if m.ID != strconv.FormatInt(n+int64(len(out))+1, 10)+"-0" {
				// 缺口后即使已有较新事件，也不能跳过 SQL 中已提交的序号。
				// 再读最新序号，覆盖阻塞读期间新增的事件。
				if err := s.DB.QueryRowContext(ctx, `SELECT event_seq FROM agent_run WHERE id=? AND owner_key=?`, id, p.Key()).Scan(&seq); err != nil {
					return nil, false, err
				}
				events, err := s.storedEvents(ctx, id, n, seq)
				return events, false, err
			}
			typ, ok := m.Values["type"].(string)
			if !ok {
				return nil, false, fmt.Errorf("agent: 损坏的事件类型")
			}
			data, ok := m.Values["data"].(string)
			if !ok || !json.Valid([]byte(data)) {
				return nil, false, fmt.Errorf("agent: 损坏的事件数据")
			}
			out = append(out, Event{ID: m.ID, Type: typ, Data: json.RawMessage(data)})
		}
	}
	return out, false, nil
}

var eventsExpired = errs.New(410, "EVENTS_EXPIRED", "事件流已过期或不完整，请查看会话记录")

func (s *Service) storedEvents(ctx context.Context, id, after, last int64) ([]Event, error) {
	out := []Event{}
	if after == last {
		return out, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT seq,type,payload FROM agent_run_event WHERE run_id=? AND seq>? AND seq<=? ORDER BY seq LIMIT ?`, id, after, last, eventPageSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		var e Event
		if err := rows.Scan(&seq, &e.Type, &e.Data); err != nil {
			return nil, err
		}
		if seq != after+int64(len(out))+1 {
			return nil, eventsExpired
		}
		e.ID = strconv.FormatInt(seq, 10) + "-0"
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if int64(len(out)) != min(last-after, eventPageSize) {
		return nil, eventsExpired
	}
	return out, nil
}

// Requeue 只修复尚未领取的 queued 投递。running 永不自动重放。
func (s *Service) Requeue(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE agent_run_outbox o JOIN agent_run r ON r.id=o.run_id SET o.delivered=0 WHERE r.status='queued' AND r.created_at<UTC_TIMESTAMP(3)-INTERVAL 10 SECOND`)
	return err
}

func (s *Service) Work(ctx context.Context, worker string) error {
	queue := s.Prefix + "agent:runs"
	err := s.Redis.XGroupCreateMkStream(ctx, queue, "workers", "0").Err()
	if err != nil && err.Error() != "BUSYGROUP Consumer Group name already exists" {
		return err
	}
	for ctx.Err() == nil {
		streams, err := s.Redis.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "workers", Consumer: worker, Streams: []string{queue, ">"}, Count: 1, Block: time.Second}).Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return err
		}
		for _, stream := range streams {
			for _, m := range stream.Messages {
				text, ok := m.Values["run_id"].(string)
				if !ok {
					return fmt.Errorf("agent: 损坏的运行队列")
				}
				id, err := strconv.ParseInt(text, 10, 64)
				if err != nil {
					return err
				}
				r, err := s.Claim(ctx, id, worker)
				if err != nil && !errs.Is(err, LeaseLost) {
					return err
				}
				if err == nil {
					if err := s.ExecuteRun(ctx, r); err != nil {
						return err
					}
				}
				// 停机取消后运行已以 interrupted 收尾，仍要确认队列消息，避免残留在待确认列表。
				done := context.WithoutCancel(ctx)
				if err := s.Redis.XAck(done, queue, "workers", m.ID).Err(); err != nil {
					return err
				}
				if err := s.Redis.XDel(done, queue, m.ID).Err(); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}
