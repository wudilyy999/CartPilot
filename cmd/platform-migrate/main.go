package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/go-sql-driver/mysql"
)

var schemas = []struct{ name, service string }{
	{"user_db", "user"}, {"merchant_db", "merchant"}, {"product_db", "product"},
	{"inventory_db", "inventory"}, {"marketing_db", "marketing"}, {"cart_db", "cart"},
	{"order_db_0", "order"}, {"payment_db", "payment"}, {"paymock_db", "paymock"}, {"logistics_db", "logistics"},
	{"aftersale_db", "aftersale"}, {"settlement_db", "settlement"}, {"notify_db", "notify"},
	{"agent_db", "agent"}, {"llm_db", "llm-gateway"},
	{"admin_db", "admin-gateway"},
}

var hexPassword = regexp.MustCompile(`^[0-9a-f]{48,}$`)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	if err := run(ctx); err != nil {
		slog.Error("迁移失败", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) (err error) {
	env := config.FromOS()
	host := env.Required("MYSQL_HOST")
	rootPassword := env.Secret("MYSQL_ROOT_PASSWORD")
	appPassword := env.Secret("MYSQL_APP_PASSWORD")
	root := env.String("MIGRATIONS_ROOT", "/opt/voyacart")
	if err := env.Err(); err != nil {
		return err
	}
	if !hexPassword.Match(appPassword) {
		return errors.New("VC_MYSQL_APP_PASSWORD_FILE 须为至少 48 位小写十六进制字符")
	}
	dsn := mysql.NewConfig()
	dsn.User, dsn.Passwd, dsn.Net, dsn.Addr = "root", string(rootPassword), "tcp", host
	dsn.MultiStatements = true
	db, err := store.Open(ctx, dsn.FormatDSN(), store.Pool{MaxOpen: 1, MaxIdle: 1})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	var locked sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK('voyacart:platform:migrate', 30)").Scan(&locked); err != nil {
		return err
	}
	if !locked.Valid || locked.Int64 != 1 {
		return errors.New("未取得平台迁移锁")
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, releaseErr := conn.ExecContext(releaseCtx, "DO RELEASE_LOCK('voyacart:platform:migrate')")
		err = errors.Join(err, releaseErr)
	}()
	for _, schema := range schemas {
		dir := filepath.Join(root, "services", schema.service, "migrations")
		switch schema.name {
		case "admin_db":
			dir = filepath.Join(root, "gateways", schema.service, "migrations")
		case "paymock_db":
			dir = filepath.Join(root, "cmd", schema.service, "migrations")
		}
		if err := migrate(ctx, conn, schema.name, dir); err != nil {
			return fmt.Errorf("%s: %w", schema.name, err)
		}
		account := fmt.Sprintf("'%s'@'%%'", schema.name)
		if _, err := conn.ExecContext(ctx, "CREATE USER IF NOT EXISTS "+account+" IDENTIFIED BY '"+string(appPassword)+"'"); err != nil {
			return fmt.Errorf("%s: 创建应用账号: %w", schema.name, err)
		}
		if _, err := conn.ExecContext(ctx, "GRANT SELECT, INSERT, UPDATE, DELETE ON `"+schema.name+"`.* TO "+account); err != nil {
			return fmt.Errorf("%s: 授权应用账号: %w", schema.name, err)
		}
		slog.Info("数据库迁移已核对", "schema", schema.name)
	}
	if err := backfillShopState(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "GRANT SELECT (id,status,state_version) ON merchant_db.shop TO 'paymock_db'@'%'"); err != nil {
		return fmt.Errorf("模拟打款读取店铺状态授权: %w", err)
	}
	grants := []string{
		"SELECT (id,status,state_version) ON merchant_db.shop",
		"SELECT (as_no,order_no,shop_id,trade_no,status,amount_cents) ON aftersale_db.aftersale",
		"SELECT (payment_no,trade_no,status,channel,channel_txn_no,amount_cents,paid_at) ON payment_db.payment",
		"SELECT (refund_no,payment_no,trade_no,aftersale_no,amount_cents,status) ON payment_db.refund",
	}
	for shard := range 64 {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("GRANT SELECT (order_no,trade_no,buyer_id,shop_id,status,shipped_at,pay_cents,shipping_cents) ON order_db_0.shop_order_%02d TO 'aftersale_db'@'%%'", shard)); err != nil {
			return fmt.Errorf("售后核对原运费授权: %w", err)
		}
		grants = append(grants, fmt.Sprintf("SELECT (order_no,shop_id,trade_no,status,completed_at,pay_cents,platform_subsidy_cents,commission_cents,shipping_cents) ON order_db_0.shop_order_%02d", shard))
	}
	for _, grant := range grants {
		if _, err := conn.ExecContext(ctx, "GRANT "+grant+" TO 'settlement_db'@'%'"); err != nil {
			return fmt.Errorf("结算权威读取授权: %w", err)
		}
	}
	return nil
}

func backfillShopState(ctx context.Context, conn *sql.Conn) error {
	var invalid int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM merchant_db.shop s
	WHERE (SELECT COUNT(*) FROM merchant_db.shop_staff owner WHERE owner.shop_id=s.id AND owner.role='owner') <> 1`).Scan(&invalid); err != nil {
		return err
	}
	if invalid != 0 {
		return fmt.Errorf("%d 家店铺的店主不唯一，须核对存量数据", invalid)
	}
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM merchant_db.merchant_application a
	WHERE a.status='approved' AND NOT EXISTS (SELECT 1 FROM merchant_db.shop s WHERE s.application_id=a.id)`).Scan(&invalid); err != nil {
		return err
	}
	if invalid != 0 {
		return fmt.Errorf("%d 份已通过的申请没有店铺，须停止业务写入并核对存量数据", invalid)
	}
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM merchant_db.shop s
	LEFT JOIN product_db.shop p ON p.id=s.id
	LEFT JOIN settlement_db.shop_status l ON l.shop_id=s.id
	WHERE p.state_version > s.state_version OR (p.state_version = s.state_version AND p.status <> s.status)
		OR l.state_version > s.state_version OR (l.state_version = s.state_version AND l.status <> s.status)`).Scan(&invalid); err != nil {
		return err
	}
	if invalid != 0 {
		return fmt.Errorf("%d 家店铺出现同版本或更新版本的状态冲突，须停止业务写入并核对投影数据", invalid)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO product_db.shop
	(id, owner_id, name, wordmark, intro, status, state_version, opened_at)
	SELECT s.id, owner.account_id, s.name, s.wordmark, s.intro, s.status, s.state_version, s.created_at
	FROM merchant_db.shop s JOIN merchant_db.shop_staff owner ON owner.shop_id=s.id AND owner.role='owner'
	ON DUPLICATE KEY UPDATE
		product_db.shop.status=IF(s.state_version>product_db.shop.state_version,s.status,product_db.shop.status),
		product_db.shop.state_version=GREATEST(s.state_version,product_db.shop.state_version)`); err != nil {
		return fmt.Errorf("补录商品店铺状态: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO settlement_db.shop_status
	(shop_id, status, state_version, updated_at)
	SELECT s.id, s.status, s.state_version, s.updated_at FROM merchant_db.shop s
	ON DUPLICATE KEY UPDATE
		settlement_db.shop_status.status=IF(s.state_version>settlement_db.shop_status.state_version,s.status,settlement_db.shop_status.status),
		settlement_db.shop_status.state_version=GREATEST(s.state_version,settlement_db.shop_status.state_version)`); err != nil {
		return fmt.Errorf("补录结算店铺状态: %w", err)
	}
	return nil
}

func migrate(ctx context.Context, conn *sql.Conn, schema, dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("%s 没有 up 迁移", dir)
	}
	if _, err := conn.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS `"+schema+"`"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "USE `"+schema+"`"); err != nil {
		return err
	}
	var tracked, others int
	if err := conn.QueryRowContext(ctx, `SELECT
		COUNT(CASE WHEN table_name = '_vc_schema_migrations' THEN 1 END),
		COUNT(CASE WHEN table_name <> '_vc_schema_migrations' THEN 1 END)
		FROM information_schema.tables WHERE table_schema=DATABASE()`).Scan(&tracked, &others); err != nil {
		return err
	}
	if tracked == 0 && others != 0 {
		return errors.New("已有业务表但没有迁移记录，须先核对存量版本")
	}
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS _vc_schema_migrations (
		version VARCHAR(128) PRIMARY KEY, fingerprint CHAR(64) NOT NULL,
		applied_at DATETIME(3) NULL)`); err != nil {
		return err
	}
	rows, err := conn.QueryContext(ctx, "SELECT version, fingerprint, applied_at IS NOT NULL FROM _vc_schema_migrations")
	if err != nil {
		return err
	}
	applied := make(map[string]string)
	for rows.Next() {
		var version, fingerprint string
		var complete bool
		if err := rows.Scan(&version, &fingerprint, &complete); err != nil {
			return errors.Join(err, rows.Close())
		}
		if !complete {
			return errors.Join(fmt.Errorf("迁移 %s 未完整提交，须核对已执行的 DDL", version), rows.Close())
		}
		applied[version] = fingerprint
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	// 两个独立功能曾在开发分支使用同一序号。已执行过的死信 DDL 按原指纹识别，仅迁移账本名称。
	const oldDeadLetter = "0018_dead_letter_handling.up.sql"
	const newDeadLetter = "0019_dead_letter_handling.up.sql"
	const categoryOps = "0020_category_operations.up.sql"
	var moved string
	allowVisitGap := false
	if schema == "product_db" {
		moved = applied[oldDeadLetter]
		if moved != "" {
			src, err := os.ReadFile(filepath.Join(dir, newDeadLetter))
			if err != nil {
				return err
			}
			digest := sha256.Sum256(src)
			if moved != hex.EncodeToString(digest[:]) || applied[newDeadLetter] != "" {
				return errors.New("旧商品死信迁移与当前账本不一致")
			}
			if previous, ok := applied[categoryOps]; ok {
				data, err := os.ReadFile(filepath.Join(dir, categoryOps))
				if err != nil {
					return err
				}
				digest := sha256.Sum256(data)
				if previous != hex.EncodeToString(digest[:]) {
					return errors.New("已执行的类目迁移与当前文件不一致")
				}
				allowVisitGap = true
			}
			delete(applied, oldDeadLetter)
		}
	}
	for _, file := range files {
		version := filepath.Base(file)
		source, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(source)
		fingerprint := hex.EncodeToString(digest[:])
		if version == newDeadLetter && moved != "" {
			if _, err := conn.ExecContext(ctx, "UPDATE _vc_schema_migrations SET version=? WHERE version=? AND fingerprint=?", version, oldDeadLetter, moved); err != nil {
				return err
			}
			continue
		}
		if previous, exists := applied[version]; exists {
			if previous != fingerprint {
				// 7ad715b 和现版 0009 的 DDL 相同，额外隐藏历史评价的 DML 由 0010 修复。
				// 保留账本中的实际执行指纹，只接受这一对版本。
				if !(schema == "product_db" && version == "0009_buyer_review.up.sql" &&
					previous == "9bb7aa0508f2cc4e5c773fc9ad71e16e4b61120aa89f554fff041566dd061fc4" &&
					fingerprint == "74e308857400545b9c3b3cb3643eb2e0e62fc23a9c25fefba8fb19f4da28819d") {
					return fmt.Errorf("已应用迁移 %s 的内容指纹发生变化", version)
				}
			}
			delete(applied, version)
			continue
		}
		// 此运营分支已执行 0020，0018 商品访问是独立的建表迁移。仅允许已核对的这一处空档。
		if len(applied) > 0 && !(allowVisitGap && version == "0018_shop_product_visit.up.sql" && len(applied) == 1 && applied[categoryOps] != "") {
			return fmt.Errorf("检测到缺失或插入历史的迁移版本 %s", version)
		}
		if schema == "aftersale_db" && version == "0013_refund_shipping.up.sql" {
			if err := reconcileAftersaleRefunds(ctx, conn, "order_db_0"); err != nil {
				return err
			}
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO _vc_schema_migrations (version, fingerprint) VALUES (?, ?)", version, fingerprint); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, string(source)); err != nil {
			return fmt.Errorf("应用 %s: %w", version, err)
		}
		if _, err := conn.ExecContext(ctx, "UPDATE _vc_schema_migrations SET applied_at=UTC_TIMESTAMP(3) WHERE version=?", version); err != nil {
			return err
		}
	}
	if len(applied) > 0 {
		return errors.New("镜像缺少已应用迁移，必须核对版本")
	}
	return nil
}
