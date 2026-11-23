package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"go.opentelemetry.io/otel/trace"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// Dispatcher 投递待发送事件。多实例可同时运行：
//  1. 认领：短事务内 FOR UPDATE SKIP LOCKED 取一批，并把 next_retry_at 推后一个租期，提交后释放行锁；
//  2. 发送：在事务外调用消息队列，避免网络调用期间持有行锁；
//  3. 结果：成功置 status=1；失败累加 attempts 并指数退避。
//
// 认领进程在发送中途崩溃时，租期到后记录会被重新认领，因此投递是“至少一次”。
// 顺序保证：带 sharding_key 的记录只有在同键 seq 更小的记录全部投递后才会被认领。
type Dispatcher struct {
	db      *sql.DB
	pub     mq.Publisher
	log     *slog.Logger
	Batch   int
	Lease   time.Duration
	Every   time.Duration
	wake    chan struct{}
	backoff func(attempts int) time.Duration
}

func NewDispatcher(db *sql.DB, pub mq.Publisher, log *slog.Logger) *Dispatcher {
	return &Dispatcher{db: db, pub: pub, log: log, Batch: 8, Lease: 30 * time.Second, Every: 200 * time.Millisecond,
		wake: make(chan struct{}, 1), backoff: Backoff}
}

// Backoff 为 1s、2s、4s … 上限 5 分钟。
func Backoff(attempts int) time.Duration {
	if attempts >= 9 {
		return 5 * time.Minute
	}
	return time.Second << attempts
}

// Notify 在业务事务提交后调用，让投递器立即扫描，降低投递延迟。不阻塞。
func (d *Dispatcher) Notify() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Run 循环投递直到 ctx 结束。单批出错只记录并在下一轮重试，不退出循环；ctx 结束时返回 nil。
func (d *Dispatcher) Run(ctx context.Context) error {
	t := time.NewTicker(d.Every)
	defer t.Stop()
	for {
		for {
			n, err := d.DispatchOnce(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				d.log.ErrorContext(ctx, "outbox: 投递批次失败", "err", err)
				break
			}
			if n == 0 {
				break
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-d.wake:
		}
	}
}

type row struct {
	id          int64
	topic, tag  string
	shardingKey string
	payload     []byte
	deliverAt   sql.NullTime
	attempts    int
	leaseUntil  time.Time
}

// DispatchOnce 认领并发送一批，返回本批认领的条数。
func (d *Dispatcher) DispatchOnce(ctx context.Context) (int, error) {
	deadline := time.Now().Add(d.Lease)
	rows, err := d.claim(ctx)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	// 认领 SQL 确保每个非空消息键在本批仅出现一次，不同键可并行发送。
	var group sync.WaitGroup
	slots := make(chan struct{}, 8)
	failures := make([]error, len(rows))
	for i, r := range rows {
		slots <- struct{}{}
		group.Go(func() {
			defer func() { <-slots }()
			m := mq.Message{Topic: r.topic, Tag: r.tag, Key: strconv.FormatInt(r.id, 10), Group: r.shardingKey, Body: r.payload}
			if r.deliverAt.Valid {
				m.DeliverAt = r.deliverAt.Time
			}
			sendCtx, cancel := context.WithDeadline(ctx, deadline)
			var header struct {
				Parent string `json:"trace_parent"`
			}
			if parseErr := json.Unmarshal(m.Body, &header); parseErr != nil {
				cancel()
				failures[i] = d.fail(ctx, r, parseErr)
				return
			}
			sendCtx, finish := observe.Begin(observe.RemoteParent(sendCtx, header.Parent), "producer", r.topic, trace.SpanKindProducer)
			pubErr := d.pub.Publish(sendCtx, m)
			if pubErr != nil {
				finish("error")
			} else {
				finish("ok")
			}
			cancel()
			if pubErr != nil {
				d.log.WarnContext(ctx, "outbox: 发送失败，稍后重试", "id", r.id, "topic", r.topic, "attempts", r.attempts+1, "err", pubErr)
				failures[i] = d.fail(ctx, r, pubErr)
				return
			}
			if _, err := d.db.ExecContext(ctx, `UPDATE outbox SET status=1, delivered_at=UTC_TIMESTAMP(3) WHERE id=? AND status=0 AND next_retry_at=?`, r.id, r.leaseUntil); err != nil {
				failures[i] = fmt.Errorf("outbox: 标记已投递 %d: %w", r.id, err)
			}
		})
	}
	group.Wait()
	return len(rows), errors.Join(failures...)
}

func (d *Dispatcher) claim(ctx context.Context) ([]row, error) {
	var out []row
	err := store.Tx(ctx, d.db, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT o.id, o.topic, o.tag, o.sharding_key, o.payload, o.deliver_at, o.attempts
FROM outbox o
WHERE o.status=0 AND o.next_retry_at<=UTC_TIMESTAMP(3)
  AND (o.sharding_key='' OR NOT EXISTS (
    SELECT 1 FROM outbox p WHERE p.sharding_key=o.sharding_key AND p.status=0 AND p.seq<o.seq))
ORDER BY o.seq LIMIT ? FOR UPDATE OF o SKIP LOCKED`, d.Batch)
		if err != nil {
			return fmt.Errorf("outbox: 认领: %w", err)
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.id, &r.topic, &r.tag, &r.shardingKey, &r.payload, &r.deliverAt, &r.attempts); err != nil {
				return err
			}
			out = append(out, r)
		}
		if err := rs.Err(); err != nil {
			return err
		}
		if len(out) == 0 {
			return nil
		}
		var until time.Time
		if err := tx.QueryRowContext(ctx, `SELECT CAST(UTC_TIMESTAMP(3) + INTERVAL ? MICROSECOND AS DATETIME(3))`, d.Lease.Microseconds()).Scan(&until); err != nil {
			return err
		}
		args := make([]any, 0, len(out)+1)
		args = append(args, until)
		for i := range out {
			out[i].leaseUntil = until
			args = append(args, out[i].id)
		}
		_, err = tx.ExecContext(ctx, `UPDATE outbox SET next_retry_at=? WHERE id IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(out)), ",")+`)`, args...)
		return err
	})
	return out, err
}

func (d *Dispatcher) fail(ctx context.Context, r row, cause error) error {
	msg := cause.Error()
	// 按字节限长，再丢弃非法字节和末尾不完整的字符。
	msg = strings.ToValidUTF8(msg[:min(len(msg), 512)], "")
	_, err := d.db.ExecContext(ctx, `UPDATE outbox SET attempts=attempts+1, last_error=?,
next_retry_at=UTC_TIMESTAMP(3) + INTERVAL ? MICROSECOND WHERE id=? AND status=0 AND next_retry_at=?`,
		msg, d.backoff(r.attempts).Microseconds(), r.id, r.leaseUntil)
	if err != nil {
		return errors.Join(cause, fmt.Errorf("outbox: 记录失败 %d: %w", r.id, err))
	}
	return nil
}

// Stats 返回待投递条数与最老待投递记录的等待时长，供指标与告警（outbox 最老消息 > 1 分钟）。
func Stats(ctx context.Context, db *sql.DB) (pending int64, oldest time.Duration, err error) {
	var oldestAt sql.NullTime
	err = db.QueryRowContext(ctx, `SELECT COUNT(*), MIN(created_at) FROM outbox WHERE status=0`).Scan(&pending, &oldestAt)
	if err != nil || !oldestAt.Valid {
		return pending, 0, err
	}
	var now time.Time
	if err := db.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(3)`).Scan(&now); err != nil {
		return 0, 0, err
	}
	return pending, now.Sub(oldestAt.Time), nil
}

// Purge 分批删除投递超过 keep 的记录，返回删除条数。
func Purge(ctx context.Context, db *sql.DB, keep time.Duration, batch int) (int64, error) {
	var total int64
	for {
		n, err := store.Affected(db.ExecContext(ctx, `DELETE FROM outbox WHERE status=1 AND delivered_at < UTC_TIMESTAMP(3) - INTERVAL ? MICROSECOND LIMIT ?`,
			keep.Microseconds(), batch))
		if err != nil {
			return total, err
		}
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
}
