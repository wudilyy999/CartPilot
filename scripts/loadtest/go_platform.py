"""Voyacart 隔离 Compose 性能回归，仅测试回环地址和合成目录。

并发档位 8/32/64，固定请求量；交易阶段独立验证付款收敛。
私有会话文件放在临时目录，报告仅记录状态、耗时与合成业务计数。
"""
import argparse
import base64
from collections import Counter
from datetime import datetime, timedelta, timezone
from concurrent.futures import ThreadPoolExecutor
import hmac
import http.client
import json
import math
import os
from pathlib import Path
import struct
import threading
import time
from urllib.parse import urlencode
import uuid

PORTS = {"buyer": 18481, "merchant": 18482, "admin": 18483}
PREFIX = {side: f"/api/{side}/v1" for side in PORTS}
local = threading.local()


class RequestRejected(AssertionError):
    def __init__(self, side, method, path, status, code):
        super().__init__(f"{side} {method} {path.split('?')[0]}: HTTP {status}, {code}")
        self.code = code


def request(side, method, path, expected, data=None, token=None, key=None, raw=False, timeout=15):
    port = PORTS[side]
    origin = f"http://127.0.0.1:{port}"
    if not hasattr(local, "connections"):
        local.connections = {}
    conn = local.connections.setdefault(side, http.client.HTTPConnection("127.0.0.1", port, timeout=timeout))
    conn.timeout = timeout
    if conn.sock is not None:
        conn.sock.settimeout(timeout)
    headers = {"Accept": "application/json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if method != "GET":
        headers.update({"Idempotency-Key": key or str(uuid.uuid4()), "Origin": origin})
    if data is not None:
        headers["Content-Type"] = "application/json"
    try:
        conn.request(method, path if raw else PREFIX[side] + path, json.dumps(data) if data is not None else None, headers)
        response = conn.getresponse()
        body = response.read()
    except (OSError, http.client.HTTPException):
        conn.close()
        local.connections.pop(side)
        raise
    value = json.loads(body) if response.headers.get("Content-Type", "").startswith("application/json") else {}
    if response.status != expected:
        raise RequestRejected(side, method, path, response.status, value.get("code", ""))
    return value


def setup(args):
    root = args.fixture
    fixture = root / "merchant-fixture"
    challenge = json.loads((fixture / "captcha.json").read_text())
    login = request("merchant", "POST", "/auth/sessions", 201,
                    {"account": "15800003002", "password": (fixture / "password").read_text().strip(),
                     "captcha_id": challenge["captcha_id"], "captcha_code": (fixture / "captcha_code").read_text().strip()})
    merchant = request("merchant", "POST", "/auth/sessions/shop", 200, {"shop_id": "920010"},
                       login["session"]["access_token"])["session"]["access_token"]
    fixture = root / "admin-fixture"
    secret = base64.b32decode((fixture / "totp").read_text())
    tag = hmac.digest(secret, struct.pack(">Q", int(time.time()) // 30), "sha1")
    offset = tag[-1] & 15
    code = (int.from_bytes(tag[offset:offset+4], "big") & 0x7fffffff) % 1000000
    admin = request("admin", "POST", "/auth/sessions", 200,
                    {"username": "acceptance_ops", "password": (fixture / "pass").read_text(), "totp": f"{code:06d}"})["access_token"]
    buyers = json.loads(args.sessions.read_text()) if args.sessions.exists() else []
    if buyers:
        for buyer in buyers:
            refreshed = request("buyer", "POST", "/auth/sessions/refresh", 200, {"refresh_token": buyer["refresh_token"]})
            buyer.update(access_token=refreshed["access_token"], refresh_token=refreshed["refresh_token"])
            args.sessions.write_text(json.dumps(buyers))
    else:
        for i in range(4):
            phone = str(15800004200 + i)
            captcha = "mock-captcha-ok"
            sms = request("buyer", "POST", "/auth/sms-codes", 201, {"phone": phone, "scene": "login", "captcha_token": captcha})
            session = request("buyer", "POST", "/auth/sessions", 201,
                              {"phone": phone, "sms_code": sms["dev_code"], "device_name": "性能合成账号", "captcha_token": captcha})
            token = session["access_token"]
            address = request("buyer", "POST", "/me/addresses", 201, {"receiver": "性能验收", "phone": phone,
                              "region": "上海市 浦东新区", "detail": "隔离测试地址", "is_default": True}, token)
            buyers.append({"access_token": token, "refresh_token": session["refresh_token"], "address": address["id"]})
            fd = os.open(args.sessions, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, "w") as out:
                json.dump(buyers, out)
            for sku in (9400000 + i, 9400010 + i, 9400020 + i):
                request("buyer", "POST", "/cart/items", 201, {"sku_id": str(sku), "quantity": 1}, token)
    assert len(buyers) == 4
    return buyers, merchant, admin


def percentile(samples, p):
    return round(sorted(samples)[max(0, math.ceil(p * len(samples)) - 1)], 2) if samples else None


def run_case(name, count, concurrency, action, report):
    def one(i):
        started = time.monotonic()
        try:
            value = action(i)
            return {"ms": (time.monotonic() - started) * 1000, "value": value}
        except Exception as exc:
            return {"ms": (time.monotonic() - started) * 1000, "error": str(exc)}
    started = time.monotonic()
    with ThreadPoolExecutor(max_workers=concurrency) as pool:
        rows = list(pool.map(one, range(count)))
    elapsed = time.monotonic() - started
    errors = Counter(row["error"] for row in rows if "error" in row)
    samples = [r["ms"] for r in rows if "error" not in r]
    result = {"case": name, "concurrency": concurrency, "requests": count, "ok": len(samples),
              "rps": round(len(samples)/elapsed, 2), "p50_ms": percentile(samples, .5),
              "p95_ms": percentile(samples, .95), "p99_ms": percentile(samples, .99), "errors": errors, "samples": rows}
    report.write(json.dumps(result, ensure_ascii=False) + "\n")
    report.flush()
    print(json.dumps({k: v for k, v in result.items() if k != "samples"}, ensure_ascii=False), flush=True)
    return not errors


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--fixture", type=Path, required=True)
    parser.add_argument("--sessions", type=Path, required=True)
    parser.add_argument("--report", type=Path, required=True)
    parser.add_argument("--contention", action="store_true", help="有限库存和优惠券并发验收")
    parser.add_argument("--focus", action="store_true", help="重复测量四条热点链路，不写订单")
    parser.add_argument("--case", choices=("search", "merchant_dashboard", "admin_dashboard", "merchant_agent"), help="只重复测量指定热点")
    args = parser.parse_args()
    buyers, merchant, admin = setup(args)
    def buyer(i):
        return buyers[i % len(buyers)]["access_token"]
    def read(side, path, token=None):
        result = request(side, "GET", path, 200, token=token)
        if path.startswith("/agent/insights") and result.get("unavailable"):
            raise AssertionError("助手主动提示部分不可用")
    q = urlencode({"q": "压测商品", "page_size": 24})
    assert request("buyer", "GET", "/search?" + q, 200)["total"] >= 600
    workloads = {
        "product_detail": lambda i: read("buyer", f"/products/{9300000 + i % 600}"),
        "search": lambda i: read("buyer", "/search?" + q),
        "search_diverse": lambda i: read("buyer", "/search?" + urlencode({"q": f"压测商品 {i % 600:04d}", "page_size": 24})),
        "cart": lambda i: read("buyer", "/cart", buyer(i)),
        "merchant_products": lambda i: read("merchant", "/products?page=1&page_size=20", merchant),
        "merchant_inventory": lambda i: read("merchant", "/inventory?page=1&page_size=20", merchant),
        "merchant_dashboard": lambda i: read("merchant", "/dashboard/today", merchant),
        "admin_orders": lambda i: read("admin", "/orders?page=1&page_size=20", admin),
        "admin_dashboard": lambda i: read("admin", "/dashboard/realtime", admin),
        "buyer_orders": lambda i: read("buyer", "/orders", buyer(i)),
        "buyer_coupons": lambda i: read("buyer", "/me/coupons", buyer(i)),
        "buyer_messages": lambda i: read("buyer", "/messages", buyer(i)),
        "merchant_finance": lambda i: read("merchant", "/finance/withdrawals", merchant),
        "merchant_aftersale": lambda i: read("merchant", "/aftersales", merchant),
        "merchant_agent": lambda i: read("merchant", "/agent/insights?page=dashboard", merchant),
    }
    ok = True
    def cart_write(i):
        request("buyer", "PATCH", f"/cart/items/{9400000 + i % 4}", 200, {"quantity": 1 + i % 3}, buyer(i))
    def trade(i):
        account = buyers[i % len(buyers)]
        token = account["access_token"]
        sku = 9400100 + i
        checkout = request("buyer", "POST", "/checkout/sessions", 201,
                           {"source": "buy_now", "items": [{"sku_id": str(sku), "quantity": 1}], "address_id": account["address"]}, token)
        body = {"checkout_session_id": checkout["id"], "version": checkout["version"]}
        key = str(uuid.uuid4())
        order = request("buyer", "POST", "/orders", 201, body, token, key)
        replay = request("buyer", "POST", "/orders", 201, body, token, key)
        assert replay["trade_no"] == order["trade_no"]
        pay = request("buyer", "POST", "/trades/" + order["trade_no"] + "/payments", 201, {"channel": "mockpay_wallet"}, token)
        started = time.monotonic()
        request("buyer", "POST", pay["redirect_url"], 303, raw=True)
        deadline = started + 10
        while (remaining := deadline - time.monotonic()) > 0:
            state = request("buyer", "GET", "/orders/" + order["orders"][0]["order_no"], 200, token=token, timeout=remaining)
            elapsed = time.monotonic() - started
            if elapsed <= 10 and state["status"] == "paid":
                return {"paid_ms": round(elapsed * 1000, 2), "sku_id": sku}
            time.sleep(min(.1, max(0, deadline - time.monotonic())))
        raise AssertionError("10 秒内订单未同步为已付款")
    def contention(report):
        sku = "9400200"
        def stock():
            rows = request("merchant", "GET", "/inventory?" + urlencode({"q": "压测商品 0200"}), 200, token=merchant)
            return next(row for row in rows["items"] if row["sku_id"] == sku)
        before = stock()
        assert before["reserved"] == 0
        if before["available"] != 8:
            request("merchant", "POST", "/inventory/adjustments", 201,
                    {"sku_id": sku, "delta": 8 - before["available"], "reason": "隔离并发验收"}, merchant)
        previews = []
        for i in range(16):
            account = buyers[i % 4]
            checkout = request("buyer", "POST", "/checkout/sessions", 201,
                               {"source": "buy_now", "items": [{"sku_id": sku, "quantity": 1}], "address_id": account["address"]}, account["access_token"])
            previews.append(checkout)
        accepted = []
        def race_stock(i):
            body = {"checkout_session_id": previews[i]["id"], "version": previews[i]["version"]}
            try:
                order = request("buyer", "POST", "/orders", 201, body, buyer(i))
            except RequestRejected as exc:
                if exc.code != "INVENTORY_INSUFFICIENT":
                    raise
                return "out_of_stock"
            accepted.append((i, order["orders"][0]["order_no"]))
            return "reserved"
        valid = run_case("limited_stock", 16, 16, race_stock, report)
        assert valid and len(accepted) == 8, f"实际预占 {len(accepted)}/8"
        after = stock()
        assert (after["available"], after["reserved"], after["sold"]) == (0, 8, before["sold"])
        for i, order_no in accepted:
            request("buyer", "POST", "/orders/" + order_no + "/cancel", 200, token=buyer(i))
        for _ in range(100):
            after = stock()
            if (after["available"], after["reserved"]) == (8, 0):
                break
            time.sleep(.1)
        else:
            raise AssertionError("取消订单后库存未释放")
        print("8 件库存，16 次同时下单，8 次成功、8 次库存不足，取消后全部释放", flush=True)
        now = datetime.now(timezone.utc)
        template = request("merchant", "POST", "/coupons/templates", 201, {
            "title":"隔离并发验收券", "kind":"full_reduction", "threshold_cents":9900, "value":300,
            "total":8, "per_user_limit":2, "valid_from":(now-timedelta(minutes=1)).isoformat(),
            "valid_to":(now+timedelta(days=1)).isoformat(), "product_ids":[str(9300200)],
        }, merchant)
        claims = []
        def race_coupon(i):
            try:
                claimed = request("buyer", "POST", f"/coupons/{template['id']}/claims", 201, token=buyer(i))
            except RequestRejected as exc:
                if exc.code not in ("COUPON_LIMIT_REACHED", "COUPON_EXHAUSTED"):
                    raise
                return "limited"
            claims.append(claimed)
            return "claimed"
        valid = run_case("limited_coupon", 16, 16, race_coupon, report)
        stats = request("merchant", "GET", f"/coupons/templates/{template['id']}/stats", 200, token=merchant)
        assert valid and len(claims) == 8 and stats["claimed"] == 8, f"实际领取 {stats['claimed']}/8"
        print("8 张指定商品券，16 次同时领取，8 次成功且未超发", flush=True)
        return True

    with args.report.open("x") as report:
        if args.contention:
            ok = contention(report)
        elif args.focus or args.case:
            for name in ((args.case,) if args.case else ("search", "merchant_dashboard", "admin_dashboard", "merchant_agent")):
                action = workloads[name]
                action(0)
                for concurrency in (32, 64, 128):
                    ok = run_case(name, 512, concurrency, action, report) and ok
        else:
            for name, action in workloads.items():
                action(0)
                for concurrency in (8, 32, 64):
                    ok = run_case(name, 128, concurrency, action, report) and ok
            actions = list(workloads.values())
            ok = run_case("mixed_reads", 1024, 128, lambda i: actions[i % len(actions)](i), report) and ok
            ok = run_case("cart_write", 64, 16, cart_write, report) and ok
            ok = run_case("trade_payment", 16, 16, trade, report) and ok
    if not ok:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
