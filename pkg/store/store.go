// Package store 封装 MySQL 连接与本地事务（docs/platform/09：READ COMMITTED、UTC、DATETIME(3)）。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/Zesadv7/voyacart-agent/pkg/config"
)

type Pool struct {
	MaxOpen     int
	MaxIdle     int
	MaxLifetime time.Duration
}

// OpenConfigured 将单机共享数据库的连接预算施加到服务原有连接池上限。
func OpenConfigured(ctx context.Context, env *config.Env, dsn string, pool Pool) (*sql.DB, error) {
	open := env.Int("MYSQL_POOL_MAX_OPEN", pool.MaxOpen)
	idle := env.Int("MYSQL_POOL_MAX_IDLE", pool.MaxIdle)
	if err := env.Err(); err != nil {
		return nil, err
	}
	if open < 2 || idle < 0 {
		return nil, errors.New("MySQL 运行时连接池上限至少为 2，空闲上限不能为负数")
	}
	pool.MaxOpen = min(pool.MaxOpen, open)
	pool.MaxIdle = min(pool.MaxIdle, idle, pool.MaxOpen)
	return Open(ctx, dsn, pool)
}

// ReserveReadPool 从已有连接预算划出只供跨域复核的连接，普通写事务不能耗尽它。
func ReserveReadPool(ctx context.Context, dsn string, db *sql.DB) (*sql.DB, error) {
	total := db.Stats().MaxOpenConnections
	n := max(1, total/4)
	read, err := Open(ctx, dsn, Pool{MaxOpen: n, MaxIdle: min(2, n), MaxLifetime: time.Hour})
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(total - n)
	return read, nil
}

// Open 打开连接池并校验连通。DSN 中的时区、解析时间等由本函数统一设置，调用方只给地址与库名。
func Open(ctx context.Context, dsn string, pool Pool) (*sql.DB, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, fmt.Errorf("store: 解析 DSN: %w", err)
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.Collation = "utf8mb4_0900_ai_ci"
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	cfg.Params["time_zone"] = "'+00:00'"
	cfg.Params["transaction_isolation"] = "'READ-COMMITTED'"
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, fmt.Errorf("store: 创建连接器: %w", err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(pool.MaxOpen)
	db.SetMaxIdleConns(pool.MaxIdle)
	db.SetConnMaxLifetime(pool.MaxLifetime)
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("store: 连接 %s: %w", cfg.Addr, err), db.Close())
	}
	return db, nil
}

// Querier 是 *sql.DB 与 *sql.Tx 的公共方法，仓储函数接收它以便在事务内外复用。
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Tx 在一个本地事务内执行 fn：fn 返回错误则回滚并原样返回该错误，否则提交。
// 回滚本身失败时与 fn 的错误合并返回，不吞掉任何一个。
func Tx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	_, err := TxWithRollback(ctx, db, fn)
	return err
}

// TxWithRollback 额外区分已确认没有提交与提交结果未知，供助手记录确定失败。
// 回滚失败或 Commit 返回错误时，调用方只读核对原请求。
func TxWithRollback(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) (noCommit bool, err error) {
	return runTx(ctx, db, nil, fn)
}

// ReadSnapshot 保证同一响应中的数量与明细来自同一 InnoDB 快照。
func ReadSnapshot(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	_, err := runTx(ctx, db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, fn)
	return err
}

func runTx(ctx context.Context, db *sql.DB, options *sql.TxOptions, fn func(*sql.Tx) error) (bool, error) {
	tx, err := db.BeginTx(ctx, options)
	if err != nil {
		return true, fmt.Errorf("store: 开启事务: %w", err)
	}
	if err := fn(tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return false, errors.Join(err, fmt.Errorf("store: 回滚: %w", rbErr))
		}
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: 提交: %w", err)
	}
	return false, nil
}

// IsDuplicate 判断是否为唯一键冲突（MySQL 1062）。
func IsDuplicate(err error) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

// Affected 返回影响行数；驱动对 RowsAffected 不会返回错误之外的情况，错误直接上抛。
func Affected(res sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
