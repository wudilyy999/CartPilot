//go:build interview

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/password"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	mysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

const buyerAPI = "http://buyer-gateway:8080/api/buyer/v1"

type interviewFixture struct {
	db               *sql.DB
	base             int64
	run, phone, pass string
}

func prepareInterview(t *testing.T) interviewFixture {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr = "root", readSecret("mysql_root_password"), "tcp", "mysql:3306"
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 3*time.Second, 5*time.Second, 5*time.Second
	db, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	// 演示入口只接受专用 Compose 项目，每轮独立创建买家、店铺和库存。
	var readOnly bool
	require.NoError(t, db.QueryRow("SELECT @@global.read_only").Scan(&readOnly))
	require.False(t, readOnly, "需要连接隔离环境写库")
	key, err := hex.DecodeString(readSecret("pii_key"))
	require.NoError(t, err)
	mac, err := hex.DecodeString(readSecret("pii_mac_key"))
	require.NoError(t, err)
	box, err := pii.New(map[uint16][]byte{1: key}, 1, mac)
	require.NoError(t, err)
	base := time.Now().UnixMicro()
	f := interviewFixture{db: db, base: base, run: fmt.Sprintf("iv%x", base), phone: fmt.Sprintf("159%08d", base%100000000), pass: rand.Text()}
	t.Logf("run=%s buyer=%d shop=%d order_sku=%d hot_sku=%d", f.run, base, base, base, base+1)
	tx, err := db.Begin()
	require.NoError(t, err)
	defer tx.Rollback()
	insert := func(query string, args ...any) {
		t.Helper()
		_, err := tx.Exec(query, args...)
		if err != nil {
			// MySQL 的重复键错误可能含手机号摘要。只输出错误号和表。
			if e, ok := err.(*mysql.MySQLError); ok {
				t.Fatalf("夹具写入失败 (%s): MySQL %d", strings.SplitN(query, "(", 2)[0], e.Number)
			}
			t.Fatalf("夹具写入失败: %T", err)
		}
	}
	insert("INSERT INTO user_db.user(id,phone_cipher,phone_digest,password_hash,nickname,created_at,updated_at) VALUES (?,?,?,?,?,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))",
		base, box.Seal(f.phone, "user.phone"), box.Digest(f.phone), password.Hash(f.pass, password.Default), f.run)
	insert("INSERT INTO user_db.user_address(id,user_id,receiver_cipher,phone_cipher,phone_masked,region,detail_cipher,is_default,created_at,updated_at) VALUES (?,?,?,?,?,'上海市 浦东新区',?,1,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))",
		base, base, box.Seal("演示买家", "user.address.receiver"), box.Seal(f.phone, "user.address.phone"), pii.MaskPhone(f.phone), box.Seal("演示地址", "user.address.detail"))
	insert("INSERT INTO product_db.shop(id,owner_id,name,opened_at) VALUES (?,?,?,UTC_TIMESTAMP(3))", base, base, f.run)
	insert("INSERT INTO product_db.category(id,level,name) VALUES (?,1,?)", base, f.run)
	insert("INSERT INTO product_db.spu(id,shop_id,category_id,title,created_at,updated_at) VALUES (?,?,?,?,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))", base, base, base, f.run)
	for i, capacity := range []int{2, 3} {
		sku := base + int64(i)
		insert("INSERT INTO product_db.sku(id,spu_id,shop_id,spec,spec_digest,price_cents,available) VALUES (?,?,?,JSON_OBJECT(),?,5000,?)", sku, base, base, strconv.Itoa(i), capacity)
		insert("INSERT INTO inventory_db.sku_stock(sku_id,shop_id,available) VALUES (?,?,?)", sku, base, capacity)
	}
	require.NoError(t, tx.Commit())
	t.Cleanup(func() {
		_, err := db.Exec("UPDATE product_db.spu SET status='off_sale' WHERE id=? AND shop_id=? AND title=?", base, base, f.run)
		require.NoError(t, err)
	})
	return f
}

type buyerReply struct {
	Code        string
	ID, Version string
	Token       string `json:"access_token"`
	User        struct{ ID string }
	TradeNo     string `json:"trade_no"`
	Status      string
	Trade       struct {
		No string `json:"trade_no"`
	}
}

// 返回给请求方的结果只保留白名单字段。一次 201 在读正文前被丢弃。
func buyerCall(ctx context.Context, client *http.Client, method, url, token, key string, payload []byte, drop *atomic.Bool) (buyerReply, string) {
	var body buyerReply
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(payload))
	if err != nil {
		return body, "invalid_request"
	}
	req.GetBody = nil // 由演示显式重试，禁止 Transport 自动重发有正文的下单请求。
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return body, "transport_error"
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusCreated && drop != nil && drop.CompareAndSwap(false, true) {
		return body, "receipt_lost"
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return body, "invalid_json"
	}
	status := strconv.Itoa(resp.StatusCode)
	if resp.StatusCode >= 400 {
		status += "/" + body.Code
	}
	return body, status
}

func interviewOrders(t *testing.T, f interviewFixture) {
	client := &http.Client{Transport: &http.Transport{}, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(method, path, token, key string, data any, want string) buyerReply {
		t.Helper()
		var payload []byte
		if data != nil {
			var err error
			payload, err = json.Marshal(data)
			require.NoError(t, err)
		}
		result, status := buyerCall(context.Background(), client, method, buyerAPI+path, token, key, payload, nil)
		require.Equal(t, want, status, "%s %s", method, path)
		return result
	}
	login := call("POST", "/auth/sessions", "", f.run+"-login", map[string]string{"phone": f.phone, "password": f.pass, "device_name": "interview"}, "201")
	require.Equal(t, strconv.FormatInt(f.base, 10), login.User.ID)
	require.True(t, login.Token != "", "登录缺少访问令牌")
	session := call("POST", "/checkout/sessions", login.Token, f.run+"-checkout", map[string]any{"source": "buy_now", "items": []map[string]any{{"sku_id": strconv.FormatInt(f.base, 10), "quantity": 1}}}, "201")
	require.NotEmpty(t, session.ID)
	require.NotEmpty(t, session.Version)
	payload, err := json.Marshal(map[string]string{"checkout_session_id": session.ID, "version": session.Version})
	require.NoError(t, err)
	key := f.run + "-order"
	table := fmt.Sprintf("order_db_0.trade_%02d", idgen.Gene(f.base))
	var lost atomic.Bool
	var observed [8]string
	primary := func(stage string, want int) string {
		t.Helper()
		var total, matched int
		var no string
		require.NoError(t, f.db.QueryRow("SELECT COUNT(*),COUNT(CASE WHEN idempotency_key=? THEN 1 END),COALESCE(MIN(trade_no),'') FROM "+table+" WHERE buyer_id=?", key, f.base).Scan(&total, &matched, &no))
		t.Logf("%s table=%s buyer=%d key=%s total=%d matched=%d trade_no=%s", stage, table, f.base, key, total, matched, no)
		require.Equal(t, want, total)
		require.Equal(t, want, matched)
		return no
	}
	primary("before", 0)
	// 即使回执或断言失败，也只查本买家、本键、本店的待付款单来关单。
	t.Cleanup(func() {
		shopTable := fmt.Sprintf("order_db_0.shop_order_%02d", idgen.Gene(f.base))
		var no, orderNo string
		err := f.db.QueryRow("SELECT tr.trade_no,so.order_no FROM "+table+" tr JOIN "+shopTable+" so ON so.trade_no=tr.trade_no WHERE tr.buyer_id=? AND tr.idempotency_key=? AND so.shop_id=? AND tr.status='pending_payment'", f.base, key, f.base).Scan(&no, &orderNo)
		if err == sql.ErrNoRows && t.Failed() {
			t.Log("收尾时没有查到本轮待付款单")
			return
		}
		require.NoError(t, err)
		call("POST", "/orders/"+orderNo+"/cancel", login.Token, f.run+"-cancel", map[string]string{"reason": "面试演示收尾"}, "200")
		deadline := time.Now().Add(30 * time.Second)
		for {
			var released int
			require.NoError(t, f.db.QueryRow("SELECT COUNT(*) FROM inventory_db.stock_reservation WHERE sku_id=? AND trade_no=? AND quantity=1 AND status=3", f.base, no).Scan(&released))
			if released == 1 {
				t.Logf("cancelled=%s released_qty=1", no)
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("关单后 30 秒内未观察到本单释放")
			}
			time.Sleep(250 * time.Millisecond)
		}
	})

	result := burst("buyer_order", len(observed), func(ctx context.Context, i int) string {
		r, status := buyerCall(ctx, client, "POST", buyerAPI+"/orders", login.Token, key, payload, &lost)
		observed[i] = r.TradeNo
		return status
	})
	no := primary("after_burst", 1)
	require.NotEmpty(t, no)
	require.True(t, lost.Load(), "未观察到可丢弃的 HTTP 201")
	require.Equal(t, 1, result.Codes["receipt_lost"])
	for i, s := range result.Samples {
		switch s.Code {
		case "201":
			require.Equal(t, no, observed[i])
		case "receipt_lost", "409/IDEMPOTENCY_IN_PROGRESS":
		default:
			t.Fatalf("并发下单第 %d 个回执异常: %s", i, s.Code)
		}
	}
	replay, status := buyerCall(t.Context(), client, "POST", buyerAPI+"/orders", login.Token, key, payload, nil)
	require.Equal(t, "201", status)
	require.Equal(t, no, replay.TradeNo)
	byKey := call("GET", "/orders/by-request/"+key, login.Token, "", nil, "200")
	require.Equal(t, "created", byKey.Status)
	require.Equal(t, no, byKey.Trade.No)
	t.Logf("same_key_replay=%s by_request=%s", replay.TradeNo, byKey.Trade.No)
	require.Equal(t, no, primary("after_retry", 1))

}

func interviewStock(t *testing.T, f interviewFixture) {
	const requests, capacity = 12, 3
	sku := f.base + 1
	client := inventoryservice.MustNewClient("inventory", rpc.ClientOptions(resolved("inventory:8891"), 3*time.Second)...)
	reqs := make([]*inventory.ReserveReq, requests)
	for i := range reqs {
		// 使用独立前缀与合法的分片基因，使异常中断后的库存到期扫描也能查询订单。
		reqs[i] = &inventory.ReserveReq{TradeNo: idgen.BizNo('I', f.base*16+int64(i), idgen.Gene(f.base)), Items: []*inventory.ReserveItem{{SkuId: sku, Quantity: 1}}, ExpiresAtMs: time.Now().Add(10 * time.Minute).UnixMilli()}
	}
	check := func(stage string, available, reserved, active, released int) {
		t.Helper()
		var a, r, s, n, q, done, count int
		require.NoError(t, f.db.QueryRow("SELECT available,reserved,sold FROM inventory_db.sku_stock WHERE sku_id=? AND shop_id=?", sku, f.base).Scan(&a, &r, &s))
		require.NoError(t, f.db.QueryRow("SELECT COUNT(*),COUNT(CASE WHEN status=1 THEN 1 END),COALESCE(SUM(CASE WHEN status=1 THEN quantity ELSE 0 END),0),COUNT(CASE WHEN status=3 THEN 1 END) FROM inventory_db.stock_reservation WHERE sku_id=?", sku).Scan(&count, &n, &q, &done))
		var ledger, reserves, releases int
		require.NoError(t, f.db.QueryRow(`SELECT COUNT(*),
			COUNT(CASE WHEN s.trade_no IS NOT NULL AND l.biz_type='reserve' AND l.delta_available=-1 AND l.delta_reserved=1 AND l.delta_sold=0 THEN 1 END),
			COUNT(CASE WHEN s.status=3 AND l.biz_type='release' AND l.delta_available=1 AND l.delta_reserved=-1 AND l.delta_sold=0 THEN 1 END)
			FROM inventory_db.stock_ledger l LEFT JOIN inventory_db.stock_reservation s ON s.sku_id=l.sku_id AND s.trade_no=l.biz_no WHERE l.sku_id=?`, sku).Scan(&ledger, &reserves, &releases))
		require.Equal(t, []int{active + 2*released, active + released, released}, []int{ledger, reserves, releases})
		t.Logf("%s reserve_ledgers=%d release_ledgers=%d", stage, reserves, releases)
		t.Logf("%s sku=%d available=%d reserved=%d sold=%d rows=%d active=%d active_qty=%d released=%d", stage, sku, a, r, s, count, n, q, done)
		require.Equal(t, []int{available, reserved, 0, active + released, active, active, released}, []int{a, r, s, count, n, q, done})
	}
	check("before", capacity, 0, 0, 0)
	// 释放只用本轮生成的业务号与 SKU，包含可能已提交但回包超时的预占。
	t.Cleanup(func() {
		for _, stage := range []string{"after_release", "after_release_replay"} {
			for _, req := range reqs {
				resp, err := client.Release(context.Background(), req)
				if err != nil {
					t.Errorf("%s %s: %s", stage, req.TradeNo, code(err))
					continue
				}
				if !resp.GetOk() {
					t.Errorf("%s %s: 未成功", stage, req.TradeNo)
				}
			}
			check(stage, capacity, 0, 0, capacity)
		}
	})
	r := burst("hot_stock", requests, func(ctx context.Context, i int) string {
		resp, err := client.Reserve(ctx, reqs[i])
		if err != nil {
			return code(err)
		}
		if resp.GetOk() {
			return "reserved"
		}
		if ids := resp.GetInsufficientSkuIds(); len(ids) == 1 && ids[0] == sku {
			return "insufficient"
		}
		return "unexpected_rejection"
	})
	check("after_reserve", 0, capacity, capacity, 0)
	require.Equal(t, map[string]int{"reserved": capacity, "insufficient": requests - capacity}, r.Codes)
	for i, s := range r.Samples {
		var qty int
		require.NoError(t, f.db.QueryRow("SELECT COALESCE(SUM(quantity),0) FROM inventory_db.stock_reservation WHERE trade_no=? AND sku_id=? AND status=1", reqs[i].TradeNo, sku).Scan(&qty))
		require.Equal(t, s.Code == "reserved", qty == 1, "第 %d 个请求回执与预占行不一致", i)
	}
}

func TestInterviewDemo(t *testing.T) {
	f := prepareInterview(t)
	t.Run("同键并发与丢回执重试", func(t *testing.T) { interviewOrders(t, f) })
	t.Run("热点库存预占与释放", func(t *testing.T) { interviewStock(t, f) })
}

// 离线验证故障注入的位置及重试输入。面试实跑始终使用 buyer-gateway。
func TestInterviewReceiptLoss(t *testing.T) {
	var calls atomic.Int32
	payload := []byte(`{"checkout_session_id":"CK-offline","version":"1"}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, payload) || r.Header.Get("Idempotency-Key") != "offline" || r.Method != "POST" || r.URL.Path != "/orders" {
			t.Error("重试改变了请求")
		}
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(409)
			fmt.Fprint(w, `{"code":"IDEMPOTENCY_IN_PROGRESS"}`)
		case 2:
			w.WriteHeader(201)
			fmt.Fprint(w, "正文丢弃前不得解码")
		default:
			w.WriteHeader(201)
			fmt.Fprint(w, `{"trade_no":"T-offline"}`)
		}
	}))
	defer server.Close()
	var lost atomic.Bool
	for _, want := range []string{"409/IDEMPOTENCY_IN_PROGRESS", "receipt_lost", "201"} {
		res, status := buyerCall(t.Context(), server.Client(), "POST", server.URL+"/orders", "", "offline", payload, &lost)
		require.Equal(t, want, status)
		if status == "201" {
			require.Equal(t, "T-offline", res.TradeNo)
		} else {
			require.Empty(t, res.TradeNo)
		}
	}
	require.Equal(t, int32(3), calls.Load())
}
