package service

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/go-sql-driver/mysql"
)

// writeTx 仅重试 InnoDB 明确回滚整个事务的死锁。回调只执行本地事务及发号，
// 不重试提交结果未知、业务冲突或网络错误。
func (s *Service) writeTx(ctx context.Context, fn func(*sql.Tx) error) error {
	_, err := s.writeTxWithRollback(ctx, fn)
	return err
}

func (s *Service) writeTxWithRollback(ctx context.Context, fn func(*sql.Tx) error) (noCommit bool, err error) {
	for range 3 {
		noCommit, err = store.TxWithRollback(ctx, s.db, fn)
		var dbErr *mysql.MySQLError
		if noCommit && errors.As(err, &dbErr) && dbErr.Number == 1644 && dbErr.Message == "AGENT_STOCK_FENCE_PENDING" {
			return true, errs.New(http.StatusConflict, "PRODUCT_CONFIRMATION_PENDING", "该商品有库存确认正在核对，请稍后重试")
		}
		if !noCommit || !errors.As(err, &dbErr) || dbErr.Number != 1213 || string(dbErr.SQLState[:]) != "40001" || ctx.Err() != nil {
			return noCommit, err
		}
	}
	return noCommit, err
}
