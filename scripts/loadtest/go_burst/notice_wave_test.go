//go:build noticewave

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userservice"
	"github.com/Zesadv7/voyacart-agent/pkg/password"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	mysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

const waveBuyer = "http://buyer-web:8080/api/buyer/v1"

type waveUser struct {
	id                  int64
	token, principalRun string
}
type waveOrder struct {
	no, waybill    string
	started, ended time.Time
}
type waveHTTP struct{ *http.Client }

func (h waveHTTP) call(method, path, token string, body any, status int, into any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequest(method, path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method != "GET" {
		req.Header.Set("Idempotency-Key", rand.Text())
	}
	res, err := h.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != status {
		return fmt.Errorf("%s %s HTTP %d", method, req.URL.Path, res.StatusCode)
	}
	if into != nil {
		return json.NewDecoder(res.Body).Decode(into)
	}
	_, err = io.Copy(io.Discard, res.Body)
	return err
}

func waveParallel(n, workers int, fn func(int) error) error {
	jobs := make(chan int)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for range min(n, workers) {
		wg.Go(func() {
			for i := range jobs {
				errs[i] = fn(i)
			}
		})
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			return fmt.Errorf("样本 %d: %w", i, e)
		}
	}
	return nil
}

func TestNoticeWave(t *testing.T) {
	n, err := strconv.Atoi(os.Getenv("VC_NOTICE_COUNT"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, 1)
	require.LessOrEqual(t, n, 1000)
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr = "root", readSecret("mysql_root_password"), "tcp", "mysql:3306"
	db, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	defer db.Close()
	var marker string
	require.NoError(t, db.QueryRow("SELECT name FROM product_db.shop WHERE id=920010").Scan(&marker))
	require.Equal(t, "验收样例店", marker)
	getKey := func(name string) []byte { b, e := hex.DecodeString(readSecret(name)); require.NoError(t, e); return b }
	box, err := pii.New(map[uint16][]byte{1: getKey("pii_key")}, 1, getKey("pii_mac_key"))
	require.NoError(t, err)
	uc, err := userservice.NewClient("user", rpc.ClientOptions(resolved("user:8888"), 10*time.Second)...)
	require.NoError(t, err)
	oc, err := orderservice.NewClient("order", rpc.ClientOptions(resolved("order:8892"), 10*time.Second)...)
	require.NoError(t, err)
	ctx := context.Background()
	h := waveHTTP{&http.Client{Timeout: 25 * time.Second, Transport: &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 64}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	base := time.Now().UnixMicro()
	run := fmt.Sprintf("nw%x", base)
	users := make([]waveUser, (n+15)/16)
	orders := make([]waveOrder, n)
	pass := rand.Text()
	hash := password.Hash(pass, password.Default)
	t.Logf("轮次 %s；%d 个不同订单、%d 位本轮新买家；每人最多 16 条", run, n, len(users))
	// 只暂停本轮新规则。保留订单、轨迹和通知，便于按轮次复核。
	defer func() {
		_, e := db.Exec("UPDATE agent_db.agent_automation SET status='paused' WHERE request_key LIKE ? AND status='active'", run+"-%")
		_, productErr := db.Exec("UPDATE product_db.spu SET status='off_sale' WHERE id BETWEEN ? AND ? AND shop_id=? AND title=?", base, base+int64(len(users))-1, syntheticShop, run)
		require.NoError(t, errors.Join(e, productErr))
	}()
	prepareUser := func(i int) error {
		id := base + int64(i)
		phone := fmt.Sprintf("157%08d", (base+int64(i))%100000000)
		tx, e := db.Begin()
		if e != nil {
			return e
		}
		defer tx.Rollback()
		_, e = tx.Exec("INSERT INTO user_db.user(id,phone_cipher,phone_digest,password_hash,nickname,created_at,updated_at) VALUES(?,?,?,?,?,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))", id, box.Seal(phone, "user.phone"), box.Digest(phone), hash, run)
		if e != nil {
			return e
		}
		_, e = tx.Exec("INSERT INTO user_db.user_address(id,user_id,receiver_cipher,phone_cipher,phone_masked,region,detail_cipher,is_default,created_at,updated_at) VALUES(?,?,?,?,?,'上海市 浦东新区',?,1,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))", id, id, box.Seal("合成买家", "user.address.receiver"), box.Seal(phone, "user.address.phone"), pii.MaskPhone(phone), box.Seal("隔离验收", "user.address.detail"))
		if e != nil {
			return e
		}
		// 每位合成买家只购买本轮独立 SKU；旧商品的可售量不参与测试。
		_, e = tx.Exec("INSERT INTO product_db.spu(id,shop_id,category_id,title,shipping_template_id,created_at,updated_at) VALUES(?,?,920002,?,920001,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))", id, syntheticShop, run)
		if e != nil {
			return e
		}
		_, e = tx.Exec("INSERT INTO product_db.sku(id,spu_id,shop_id,spec,spec_digest,price_cents,available) VALUES(?,?,?,JSON_OBJECT(),?,5000,16)", id, id, syntheticShop, run)
		if e != nil {
			return e
		}
		_, e = tx.Exec("INSERT INTO inventory_db.sku_stock(sku_id,shop_id,available) VALUES(?,?,16)", id, syntheticShop)
		if e != nil {
			return e
		}
		if e = tx.Commit(); e != nil {
			return e
		}
		login, e := uc.Login(ctx, &user.LoginReq{Phone: phone, Password: &pass, Device: "隔离提醒验收", Ip: "127.0.0.1"})
		if e != nil {
			return e
		}
		if login.Profile.Id != id {
			return fmt.Errorf("合成账号不匹配")
		}
		u := &users[i]
		u.id = id
		u.token = login.Tokens.AccessToken
		var conv struct{ ID string }
		e = h.call("POST", waveBuyer+"/agent/conversations", u.token, map[string]string{"title": run}, 201, &conv)
		if e != nil {
			return e
		}
		var r struct {
			RunID string `json:"run_id"`
		}
		e = h.call("POST", waveBuyer+"/agent/conversations/"+conv.ID+"/runs", u.token, map[string]string{"text": "物流跟进验收准备"}, 202, &r)
		if e != nil {
			return e
		}
		u.principalRun = r.RunID
		return nil
	}
	require.NoError(t, waveParallel(len(users), 3, prepareUser))
	prepareOrder := func(i int) error {
		u := users[i/16]
		o := &orders[i]
		item := &order.CheckoutItem{SkuId: u.id, Quantity: 1}
		co, e := oc.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: u.id, Source: "buy_now", Items: []*order.CheckoutItem{item}, AddressId: &u.id})
		if e != nil {
			return e
		}
		placed, e := oc.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: u.id, SessionId: co.Id, Version: co.Version, IdempotencyKey: fmt.Sprintf("%s-%d", run, i)})
		if e != nil {
			return e
		}
		tr := placed.Trade
		if !placed.Created || len(tr.Orders) != 1 || tr.Orders[0].ShopId != syntheticShop {
			return fmt.Errorf("订单未唯一建立")
		}
		o.no = tr.Orders[0].OrderNo
		o.waybill = fmt.Sprintf("SF%s%04d", strings.ToUpper(run[2:]), i)
		var pay struct {
			Redirect string `json:"redirect_url"`
		}
		e = h.call("POST", waveBuyer+"/trades/"+tr.TradeNo+"/payments", u.token, map[string]string{"channel": "mockpay_wallet"}, 201, &pay)
		if e != nil {
			return e
		}
		if !strings.HasPrefix(pay.Redirect, "/paymock/pay/") {
			return fmt.Errorf("预期隔离支付入口")
		}
		if e = h.call("POST", "http://buyer-web:8080"+pay.Redirect, "", nil, 303, nil); e != nil {
			return e
		}
		paid := false
		for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); {
			detail, e := oc.GetOrder(ctx, &order.OrderRef{BuyerId: u.id, OrderNo: o.no})
			if e != nil {
				return e
			}
			if detail.Summary.Status == "paid" {
				paid = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !paid {
			return fmt.Errorf("付款未落定")
		}
		_, e = oc.ShipShopOrder(ctx, &order.ShipShopOrderReq{ShopId: syntheticShop, OrderNo: o.no, Carrier: "sf", WaybillNo: o.waybill})
		if e != nil {
			return e
		}
		var conv struct{ ID string }
		e = h.call("POST", waveBuyer+"/agent/conversations", u.token, map[string]string{"title": run + " " + o.no}, 201, &conv)
		if e != nil {
			return e
		}
		owner := fmt.Sprintf("buyer:%d:0", u.id)
		tx, e := db.Begin()
		if e != nil {
			return e
		}
		defer tx.Rollback()
		res, e := tx.Exec("INSERT INTO agent_db.agent_automation(id,owner_key,principal,kind,title,rule_label,rule_json,target_label,status,max_triggers,conversation_id,request_key) SELECT ?,owner_key,principal,'logistics_follow','物流跟进','物流异常',JSON_OBJECT('order_no',?),?,'paused',1,?,? FROM agent_db.agent_run WHERE id=? AND owner_key=? AND LENGTH(principal->>'$.buyer_session_id')>0", conv.ID, o.no, o.no, conv.ID, run+"-"+strconv.Itoa(i), u.principalRun, owner)
		if e != nil {
			return e
		}
		affected, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if affected != 1 {
			return fmt.Errorf("预设规则主体不匹配")
		}
		_, e = tx.Exec("INSERT INTO agent_db.automation_watch(key_type,key_id,automation_id) VALUES('order',?,?)", o.no, conv.ID)
		if e != nil {
			return e
		}
		if e = tx.Commit(); e != nil {
			return e
		}
		return h.call("PATCH", waveBuyer+"/agent/automations/"+conv.ID, u.token, map[string]string{"status": "active"}, 200, nil)
	}
	// 同一买家的付款与发货在准备阶段完成，不计入物流突发输入。
	require.NoError(t, waveParallel(n, 8, prepareOrder))
	var shipments int
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); {
		require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM logistics_db.shipment WHERE carrier='sf' AND waybill_no LIKE ?", "SF"+strings.ToUpper(run[2:])+"%").Scan(&shipments))
		if shipments == n {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	require.Equal(t, n, shipments)
	t.Logf("已准备 %d 条已发货订单及启用规则", shipments)
	key := readSecret("carriermock_api_key")
	errs := make([]error, n)
	gate := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(n)
	for i := range orders {
		done.Go(func() {
			o := &orders[i]
			ready.Done()
			<-gate
			o.started = time.Now()
			payload := map[string]any{"carrier": "sf", "waybill_no": o.waybill, "events": []any{map[string]any{"event_time_ms": o.started.UnixMilli(), "event_code": "exception", "description": run}}}
			errs[i] = h.call("POST", "http://carriermock:8100/internal/carriermock/tracking", key, payload, 204, nil)
			o.ended = time.Now()
		})
	}
	ready.Wait()
	close(gate)
	done.Wait()
	var firstEnd, lastStart, lastEnd time.Time
	for i, o := range orders {
		require.NoError(t, errs[i], "物流请求 %d", i)
		if firstEnd.IsZero() || o.ended.Before(firstEnd) {
			firstEnd = o.ended
		}
		if o.started.After(lastStart) {
			lastStart = o.started
		}
		if o.ended.After(lastEnd) {
			lastEnd = o.ended
		}
	}
	t.Logf("客户端全部发起至第一笔返回的重叠窗口 %.3f ms", firstEnd.Sub(lastStart).Seconds()*1000)
	require.False(t, firstEnd.Before(lastStart), "客户端没有同时在途，不能验收为本档并发")
	pattern := run + "-%"
	query := `SELECT COUNT(*), COUNT(DISTINCT m.id)
FROM agent_db.agent_automation a
JOIN agent_db.automation_trigger t ON t.automation_id=a.id AND t.outcome='fired' AND t.notified=1
JOIN notify_db.message m ON m.idempotency_key=CAST(CONCAT('agent-automation:',a.id,':',t.event_id) AS BINARY)
 AND a.owner_key=CONCAT('buyer:',m.user_id,':0') COLLATE utf8mb4_bin AND m.user_type='buyer' AND m.type='assistant'
JOIN logistics_db.outbox b ON b.id=t.event_id AND b.topic='vc_logistics' AND b.tag='exception'
 AND b.sharding_key=a.rule_json->>'$.order_no'
JOIN logistics_db.shipment sh ON sh.order_no=b.sharding_key AND sh.waybill_no=b.payload->>'$.data.waybill_no'
JOIN logistics_db.tracking_event ev ON ev.shipment_id=sh.id AND ev.event_code='exception'
 AND ev.event_time=FROM_UNIXTIME(CAST(b.payload->>'$.data.event_time_ms' AS UNSIGNED)/1000) AND ev.description=?
WHERE a.request_key LIKE ?`
	delivered, unique := 0, 0
	for deadline := time.Now().Add(240 * time.Second); time.Now().Before(deadline); {
		require.NoError(t, db.QueryRow(query, run, pattern).Scan(&delivered, &unique))
		if delivered == n {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	dbLag := time.Since(lastEnd)
	require.Equal(t, n, delivered)
	require.Equal(t, n, unique)
	verified := make([]int, len(users))
	require.NoError(t, waveParallel(len(users), 8, func(i int) error {
		var listing struct {
			Items []struct{ ID, Body, Link string }
		}
		e := h.call("GET", waveBuyer+"/messages?type=assistant", users[i].token, nil, 200, &listing)
		if e != nil {
			return e
		}
		rows, e := db.Query("SELECT m.id,a.rule_json->>'$.order_no',a.conversation_id FROM agent_db.agent_automation a JOIN agent_db.automation_trigger t ON a.id=t.automation_id AND t.outcome='fired' JOIN notify_db.message m ON m.idempotency_key=CAST(CONCAT('agent-automation:',a.id,':',t.event_id) AS BINARY) WHERE a.request_key LIKE ? AND m.user_id=?", pattern, users[i].id)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id, no, conv string
			if e = rows.Scan(&id, &no, &conv); e != nil {
				return e
			}
			found := false
			for _, m := range listing.Items {
				if m.ID == id && m.Link == "/assistant/"+conv && strings.Contains(m.Body, no) {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("消息 %s 未在归属买家列表显示", id)
			}
			verified[i]++
		}
		return rows.Err()
	}))
	count := 0
	for _, v := range verified {
		count += v
	}
	require.Equal(t, n, count)
	t.Logf("wave_result run=%s callbacks=%d actual_notified=%d distinct_messages=%d buyer_list=%d concurrent_input_overlap_ms=%.3f all_notified_upper_s=%.3f all_buyer_lists_verified_upper_s=%.3f", run, n, delivered, unique, count, firstEnd.Sub(lastStart).Seconds()*1000, dbLag.Seconds(), time.Since(lastEnd).Seconds())
}
