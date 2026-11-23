package outbox

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// Consume 在一个本地事务里先登记 (group, key)，再执行业务 fn。
// 登记冲突说明该消息已被本消费组处理过，直接返回 duplicate=true，fn 不执行。
// fn 失败则整个事务回滚，登记也撤销，消息由队列重投。
func Consume(ctx context.Context, db *sql.DB, group, key string, fn func(*sql.Tx) error) (duplicate bool, err error) {
	err = store.Tx(ctx, db, func(tx *sql.Tx) error {
		var err error
		duplicate, err = RegisterConsumption(ctx, tx, group, key)
		if err != nil || duplicate {
			return err
		}
		return fn(tx)
	})
	return duplicate, err
}

// RegisterConsumption 在调用方的业务事务中登记消费；重复键由调用方核对已有业务回执。
func RegisterConsumption(ctx context.Context, tx *sql.Tx, group, key string) (bool, error) {
	_, err := tx.ExecContext(ctx, `INSERT INTO consumed_message (consumer_group, message_key, consumed_at) VALUES (?, ?, UTC_TIMESTAMP(3))`, group, key)
	if store.IsDuplicate(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("outbox: 登记消费 %s/%s: %w", group, key, err)
	}
	return false, nil
}
