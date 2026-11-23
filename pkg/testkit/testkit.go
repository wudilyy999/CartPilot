// Package testkit 为仓储与集成测试启动真实的 MySQL 与 Redis 容器（testcontainers）。
// 每个测试二进制只启动一个容器，每个测试使用独立的数据库或键前缀。
// go test -short 时跳过依赖容器的测试。
package testkit

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

var (
	mysqlOnce sync.Once
	mysqlDSN  string
	mysqlErr  error
	redisOnce sync.Once
	redisAddr string
	redisErr  error
	dbSeq     atomic.Int64
)

func needDocker(t testing.TB) {
	t.Helper()
	if testing.Short() {
		t.Skip("需要 Docker，-short 下跳过")
	}
}

// MySQL 返回一个新建的空数据库连接，并按文件名顺序执行 migrationDirs 中的 *.up.sql。
func MySQL(t testing.TB, migrationDirs ...string) *sql.DB {
	t.Helper()
	needDocker(t)
	mysqlOnce.Do(func() {
		ctx := context.Background()
		c, err := tcmysql.Run(ctx, "mysql:8.4",
			tcmysql.WithDatabase("bootstrap"),
			tcmysql.WithUsername("root"),
			tcmysql.WithPassword("root"),
			// 临时库只服务于本次测试；用内存挂载避免每个夹具在桌面虚拟磁盘重放数百条分片 DDL。
			testcontainers.WithTmpfs(map[string]string{"/var/lib/mysql": "rw,size=1g"}),
			testcontainers.WithCmdArgs("--transaction-isolation=READ-COMMITTED", "--max-connections=1000", "--innodb-buffer-pool-size=64M", "--table-open-cache=300"),
			// 日志就绪后端口映射偶尔尚未生效（2026-11-16 曾出现 port "3306/tcp" not found），再等端口可连。
			testcontainers.WithWaitStrategyAndDeadline(3*time.Minute,
				wait.ForLog("port: 3306  MySQL Community Server").WithStartupTimeout(3*time.Minute),
				wait.ForListeningPort("3306/tcp").WithStartupTimeout(3*time.Minute)),
		)
		if err != nil {
			mysqlErr = err
			return
		}
		mysqlDSN, mysqlErr = c.ConnectionString(ctx, "multiStatements=true")
	})
	if mysqlErr != nil {
		t.Fatalf("testkit: 启动 MySQL: %v", mysqlErr)
	}
	ctx := context.Background()
	name := fmt.Sprintf("t%d_%d", time.Now().UnixNano()%1e9, dbSeq.Add(1))
	admin, err := store.Open(ctx, mysqlDSN, store.Pool{MaxOpen: 2, MaxIdle: 1, MaxLifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(dropCtx, "DROP DATABASE "+name); err != nil {
			t.Errorf("testkit: 删除本次临时库: %v", err)
		}
	})
	dsn := strings.Replace(mysqlDSN, "/bootstrap", "/"+name, 1)
	db, err := store.Open(ctx, dsn, store.Pool{MaxOpen: 64, MaxIdle: 16, MaxLifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, dir := range migrationDirs {
		Migrate(t, db, dir)
	}
	return db
}

// Migrate 执行目录内全部 *.up.sql（按文件名排序）。
func Migrate(t testing.TB, db *sql.DB, dir string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("testkit: %s 中没有迁移文件", dir)
	}
	sort.Strings(files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(context.Background(), string(b)); err != nil {
			t.Fatalf("testkit: 执行 %s: %v", f, err)
		}
	}
}

// Redis 返回连接到共享容器的客户端与本测试独占的键前缀（prefix 必须拼在所有键前），
// 测试结束时删除该前缀下的全部键。键名中的 hash tag 放在前缀之后，不影响单节点测试。
func Redis(t testing.TB) (rdb *redis.Client, prefix string) {
	t.Helper()
	needDocker(t)
	redisOnce.Do(func() {
		ctx := context.Background()
		c, err := tcredis.Run(ctx, "redis:8.2-alpine")
		if err != nil {
			redisErr = err
			return
		}
		redisAddr, redisErr = c.Endpoint(ctx, "")
	})
	if redisErr != nil {
		t.Fatalf("testkit: 启动 Redis: %v", redisErr)
	}
	rdb = redis.NewClient(&redis.Options{Addr: redisAddr})
	prefix = fmt.Sprintf("t%d:", dbSeq.Add(1))
	t.Cleanup(func() {
		// 测试可能已主动关闭 rdb，清理用独立连接。
		c := redis.NewClient(&redis.Options{Addr: redisAddr})
		defer c.Close()
		ctx := context.Background()
		iter := c.Scan(ctx, 0, prefix+"*", 500).Iterator()
		for iter.Next(ctx) {
			if err := c.Del(ctx, iter.Val()).Err(); err != nil {
				t.Errorf("testkit: 清理 %s: %v", iter.Val(), err)
			}
		}
		if err := iter.Err(); err != nil {
			t.Errorf("testkit: 扫描测试键: %v", err)
		}
		rdb.Close()
	})
	return rdb, prefix
}
