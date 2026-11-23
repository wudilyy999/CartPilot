package runtime

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

type subscription struct {
	topics map[string]string
	handle func(context.Context, mq.Envelope) error
}

// 每个服务进程仅注册本实例实际启动的消费、投递和任务。
type QueueConsole struct {
	db, outbox *sql.DB
	groups     map[string]subscription
	replay     map[string]subscription
	jobsMu     sync.Mutex
	jobs       map[string]map[string]any
}

var Queues QueueConsole

func (c *QueueConsole) RegisterConsumer(db *sql.DB, group string, topics map[string]string, handle func(context.Context, mq.Envelope) error) {
	c.db = db
	if c.groups == nil {
		c.groups = make(map[string]subscription)
	}
	c.groups[group] = subscription{topics, handle}
	c.RegisterReplay(group, topics, handle)
}

// RegisterReplay 仅声明可审计重放的历史订阅，不会启动消费或将其列为实时订阅。
func (c *QueueConsole) RegisterReplay(group string, topics map[string]string, handle func(context.Context, mq.Envelope) error) {
	if c.replay == nil {
		c.replay = make(map[string]subscription)
	}
	c.replay[group] = subscription{topics, handle}
}

func (c *QueueConsole) ObserveJob(name string, every time.Duration, job func(context.Context) error) func(context.Context) error {
	host, err := os.Hostname()
	if err != nil {
		panic(err)
	}
	row := map[string]any{"name": name, "schedule": every.String(), "last_result": "unobserved"}
	c.jobsMu.Lock()
	if c.jobs == nil {
		c.jobs = make(map[string]map[string]any)
	}
	c.jobs[name] = row
	c.jobsMu.Unlock()
	return func(ctx context.Context) error {
		start := time.Now()
		c.jobsMu.Lock()
		row["last_run_at"], row["last_result"], row["leader"], row["duration_ms"] = start.UTC(), "running", host, nil
		c.jobsMu.Unlock()
		err := job(ctx)
		c.jobsMu.Lock()
		row["duration_ms"] = time.Since(start).Milliseconds()
		row["last_result"] = "succeeded"
		if err != nil {
			row["last_result"] = "failed"
		}
		c.jobsMu.Unlock()
		return err
	}
}

func (c *QueueConsole) Handle(ctx context.Context, op string, actor int64, raw []byte) (any, error) {
	var q opsapi.QueueRequest
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, errs.Invalid("查询格式错误")
	}
	result := opsapi.Rows{Items: []map[string]any{}}
	switch op {
	case "jobs":
		c.jobsMu.Lock()
		defer c.jobsMu.Unlock()
		for _, row := range c.jobs {
			copy := map[string]any{}
			for k, v := range row {
				copy[k] = v
			}
			result.Items = append(result.Items, copy)
		}
		sort.Slice(result.Items, func(i, j int) bool { return result.Items[i]["name"].(string) < result.Items[j]["name"].(string) })
	case "outbox":
		if c.outbox != nil {
			n, age, err := outbox.Stats(ctx, c.outbox)
			if err != nil {
				return nil, err
			}
			result.Items = append(result.Items, map[string]any{"pending": n, "oldest_s": int64(age.Seconds())})
		}
	case "topics":
		for group, sub := range c.groups {
			counts := map[string]int64{}
			rows, err := c.db.QueryContext(ctx, "SELECT topic,COUNT(*) FROM mq_dead_letter WHERE consumer_group=? AND status='open' GROUP BY topic", group)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var topic string
				var n int64
				if err := rows.Scan(&topic, &n); err != nil {
					rows.Close()
					return nil, err
				}
				counts[topic] = n
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			rows.Close()
			for topic := range sub.topics {
				result.Items = append(result.Items, map[string]any{"topic": topic, "group": group, "dead_letters": counts[topic]})
			}
		}
		sort.Slice(result.Items, func(i, j int) bool {
			a, b := result.Items[i], result.Items[j]
			if a["group"] == b["group"] {
				return a["topic"].(string) < b["topic"].(string)
			}
			return a["group"].(string) < b["group"].(string)
		})
	case "letters", "detail":
		if c.db == nil {
			if op == "detail" {
				return nil, errs.NotFound
			}
			return result, nil
		}
		if op == "detail" {
			return c.letters(ctx, c.db, op, q)
		}
		var page any
		err := store.ReadSnapshot(ctx, c.db, func(tx *sql.Tx) error {
			var err error
			page, err = c.letters(ctx, tx, op, q)
			return err
		})
		return page, err
	case "replay", "discard":
		if c.db == nil {
			return nil, errs.NotFound
		}
		return c.handleLetter(ctx, op, actor, q)
	default:
		return nil, errs.NotFound
	}
	return result, nil
}

func (c *QueueConsole) letters(ctx context.Context, db store.Querier, op string, q opsapi.QueueRequest) (any, error) {
	where := " WHERE 1=1"
	args := []any{}
	result := opsapi.Rows{Items: []map[string]any{}}
	if op == "detail" {
		where += " AND record_id=?"
		args = append(args, q.ID)
		q.Limit = 1
	} else {
		if q.Status != "" && q.Status != "all" {
			where += " AND status=?"
			args = append(args, q.Status)
		}
		if q.Topic != "" {
			where += " AND topic=?"
			args = append(args, q.Topic)
		}
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mq_dead_letter"+where, args...).Scan(&result.Total); err != nil {
			return nil, err
		}
		if q.Limit == 0 {
			return result, nil
		}
	}
	// 列表不读取原文。详情仅计算指纹和字节数，不将任意 JSON、错误文本或原始键送出服务。
	fields := ""
	if op == "detail" {
		fields = ",SHA2(payload,256),OCTET_LENGTH(payload)"
	}
	rows, err := db.QueryContext(ctx, `SELECT record_id,consumer_group,topic,tag,LEFT(SHA2(message_key,256),16),attempts,status,created_at,handled_at,handled_by,handle_reason`+fields+" FROM mq_dead_letter"+where+" ORDER BY created_at DESC,record_id DESC LIMIT ? OFFSET ?", append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var group, topic, tag, key, status, reason, digest string
		var size int64
		var attempts, actor *int64
		var at time.Time
		var handled *time.Time
		dest := []any{&id, &group, &topic, &tag, &key, &attempts, &status, &at, &handled, &actor, &reason}
		if op == "detail" {
			dest = append(dest, &digest, &size)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		event := c.eventType(group, topic, tag)
		if event == "" {
			event = "未匹配原订阅"
			topic = "未知主题"
		}
		row := map[string]any{"id": strconv.FormatInt(id, 10), "group": group, "topic": topic, "event_type": event, "key": key, "attempts": attempts, "status": status, "first_failed_at": at, "last_error": "错误原文已隐藏", "reason": reason}
		if handled != nil {
			row["handled_at"] = handled
		}
		if actor != nil {
			row["handled_by"] = strconv.FormatInt(*actor, 10)
		}
		if op == "detail" {
			row["payload"] = fmt.Sprintf(`{"sha256":"%s","bytes":%d}`, digest, size)
			return row, nil
		}
		result.Items = append(result.Items, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if op == "detail" {
		return nil, errs.NotFound
	}
	return result, nil
}

func (c *QueueConsole) eventType(group, topic, tag string) string {
	tags, ok := c.replay[group].topics[topic]
	if !ok || !slices.Contains(strings.Split(tags, " || "), tag) {
		return ""
	}
	domain := strings.TrimPrefix(topic, "vc_")
	switch domain {
	case "order_delay":
		domain = "order"
	case "flash":
		domain = "flashsale"
	}
	return domain + "." + tag
}

func (c *QueueConsole) handleLetter(ctx context.Context, op string, actor int64, q opsapi.QueueRequest) (any, error) {
	status := "replayed"
	if op == "discard" {
		status = "discarded"
	}
	if q.RequestID == "" || actor <= 0 || utf8.RuneCountInString(q.Reason) > 500 || (op == "discard" && strings.TrimSpace(q.Reason) == "") {
		return nil, errs.Invalid("处理请求或原因不合法")
	}
	resolution := opsapi.QueueResolution{Status: status}
	err := store.Tx(ctx, c.db, func(tx *sql.Tx) error {
		var group, msg, key, topic, tag, current, requestID string
		err := tx.QueryRowContext(ctx, `SELECT consumer_group,message_id,message_key,topic,tag,status,handle_request FROM mq_dead_letter WHERE record_id=? FOR UPDATE`, q.ID).Scan(&group, &msg, &key, &topic, &tag, &current, &requestID)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		review := group == "cg_order" && topic == "vc_review" && tag == "submitted"
		if review && (!q.Review || strings.TrimSpace(q.Reason) == "") {
			if !q.Review {
				return errs.PermissionDenied
			}
			return errs.Invalid("评价投影处理需要原因")
		}
		if current != "open" {
			if current == status && requestID == q.RequestID {
				return nil
			}
			return errs.Conflict(current)
		}
		if review && op == "discard" {
			// 旧版可能已提交投影但死信仍然 open。只拦截同内容回执，冲突的坏投递仍可弃置。
			var raw, receipt []byte
			err := tx.QueryRowContext(ctx, `SELECT d.payload,r.content_fingerprint
FROM mq_dead_letter d JOIN review_projection_receipt r ON r.event_id=BINARY d.message_key
WHERE d.record_id=? FOR SHARE`, q.ID).Scan(&raw, &receipt)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				event, decodeErr := mq.DecodeEnvelope(raw, key)
				if decodeErr == nil {
					fingerprint, err := event.ContentFingerprint()
					if err != nil {
						return err
					}
					if bytes.Equal(receipt, fingerprint[:]) {
						return errs.Conflict("replayed")
					}
				}
			}
		}
		if op == "replay" {
			invalid := errs.Business("DEAD_LETTER_NOT_REPLAYABLE", "原消息未通过消费组或业务校验")
			eventType := c.eventType(group, topic, tag)
			if eventType == "" {
				return invalid
			}
			if review {
				resolution = opsapi.QueueResolution{Review: &opsapi.ReviewDelivery{EventID: key, MessageID: msg}}
				return nil
			}
			var raw []byte
			if err := tx.QueryRowContext(ctx, "SELECT payload FROM mq_dead_letter WHERE record_id=?", q.ID).Scan(&raw); err != nil {
				return err
			}
			event, err := mq.DecodeEnvelope(raw, key)
			if err != nil || event.EventType != eventType {
				return invalid
			}
			// MQ 原始键在消费组内标识同一事件。已处理和弃置的投递同样保留为比对证据。
			var conflict bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mq_dead_letter
 WHERE consumer_group=? AND message_key=BINARY ? AND NOT(payload <=> BINARY ?))`, group, key, raw).Scan(&conflict); err != nil {
				return err
			}
			if conflict {
				return errs.New(409, "DEAD_LETTER_PAYLOAD_MISMATCH", "同组原事件存在不同投递内容，请核对原记录")
			}
			if err := c.replay[group].handle(ctx, event); err != nil {
				if e, ok := errs.As(err); errors.Is(err, mq.ErrPermanent) || (ok && e.Status < 500) {
					return invalid
				}
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE mq_dead_letter SET status=?,handled_at=UTC_TIMESTAMP(3),handled_by=?,handle_reason=?,handle_request=? WHERE record_id=?`, status, actor, q.Reason, q.RequestID, q.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return resolution, nil
}
