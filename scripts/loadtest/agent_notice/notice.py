import concurrent.futures
import json
import os
import subprocess
import sys
import re
import time
import urllib.error
import urllib.request
import uuid

from common import ident, log, require, sql, wait


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def request(origin, path, expected=200, body=None, token=None, method=None):
    method = method or ("GET" if body is None else "POST")
    headers = {"Accept": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    if method != "GET":
        headers.update({"Idempotency-Key": str(uuid.uuid4()), "Origin": origin})
    data = None
    if body is not None:
        headers["Content-Type"] = "application/json"
        data = json.dumps(body).encode()
    req = urllib.request.Request(origin + path, data, headers, method=method)
    try:
        resp = urllib.request.build_opener(NoRedirect).open(req, timeout=10)
    except urllib.error.HTTPError as exc:
        resp = exc
    with resp:
        require(resp.status == expected, f"{method} {path.split('?')[0]} 返回 {resp.status}")
        if resp.headers.get_content_type() == "application/json":
            return json.load(resp)


def prepare(args):
    api, mapi = "/api/buyer/v1", "/api/merchant/v1"
    uid = 9700000 + args.buyer_index
    phone = f"158002{args.buyer_index:05}"
    require(sql(args, f"""SELECT COUNT(*) FROM user_db.user_address WHERE id={9800000+args.buyer_index}
              AND user_id={uid}""") == [["1"]], "缺少 go_burst 合成买家地址")
    require(sql(args, f"""SELECT COUNT(*) FROM agent_db.automation_trigger WHERE owner_key='buyer:{uid}:0'
              AND outcome='fired' AND created_at>UTC_TIMESTAMP(3)-INTERVAL 1 DAY""")==[["0"]],
            "为保证配额一致，请选择过去 24 小时没有触发提醒的合成买家")
    sms = request(args.buyer, api+"/auth/sms-codes", 201,
                  dict(phone=phone, scene="login", captcha_token="mock-captcha-ok"))
    session = request(args.buyer, api+"/auth/sessions", 201, dict(phone=phone, sms_code=sms["dev_code"],
                      device_name="提醒验收", captcha_token="mock-captcha-ok"))
    require(session["user"]["id"] == str(uid), "合成买家身份不匹配")
    def buyer(path, expected=200, body=None, method=None):
        return request(args.buyer, api+path, expected, body, session["access_token"], method)

    if args.merchant_token_file:
        merchant = args.merchant_token_file.read_text().strip()
    else:
        f = args.fixture / "merchant-fixture"
        challenge = json.loads((f/"captcha.json").read_text())
        auth = request(args.merchant, mapi+"/auth/sessions", 201, dict(account="15800003002",
                       password=(f/"password").read_text().strip(), captcha_id=challenge["captcha_id"],
                       captcha_code=(f/"captcha_code").read_text().strip()))
        shop = request(args.merchant, mapi+"/auth/sessions/shop", 200, {"shop_id":"920010"},
                       auth["session"]["access_token"])
        merchant = shop["session"]["access_token"]

    checkout = buyer("/checkout/sessions", 201, dict(source="buy_now",items=[{"sku_id":"920004","quantity":1}],
                                                      address_id=str(9800000+args.buyer_index)))
    trade = buyer("/orders", 201, dict(checkout_session_id=checkout["id"], version=checkout["version"]))
    order = ident(trade["orders"][0]["order_no"])
    path = "/orders/" + order
    log(args, "new_order", buyer=uid, trade=trade["trade_no"], order=order)
    pay = buyer("/trades/"+ident(trade["trade_no"])+"/payments", 201, {"channel":"mockpay_wallet"})
    redirect = pay["redirect_url"]
    require(redirect.startswith("/paymock/pay/"), "模拟付款地址不匹配")
    request(args.buyer, redirect, 303, method="POST")
    wait(lambda: buyer(path)["status"]=="paid", time.monotonic()+120, 0.5, "订单未付款")
    waybill = "SF"+uuid.uuid4().hex[:16].upper()
    ship = request(args.merchant, mapi+path+"/shipment", 200,
                   dict(carrier="sf",waybill_no=waybill), merchant)
    require(ship["status"]=="shipped", "商家发货失败")
    wait(lambda: sql(args, f"""SELECT order_no FROM logistics_db.shipment WHERE carrier='sf'
         AND waybill_no='{waybill}' AND order_no='{order}'"""), time.monotonic()+120, 1, "物流主库未收到运单")
    require(buyer(path)["status"]=="shipped", "买家订单没有进入已发货状态")

    # 隔离模型白名单没有 propose_automation。仅为新订单预设规则，复用真实会话签发的主体。
    conv = ident(buyer("/agent/conversations",201,{"title":"物流验收 "+args.run})["id"])
    run = ident(buyer(f"/agent/conversations/{conv}/runs",202,{"text":"物流提醒验收准备"})["run_id"])
    def finished():
        state = buyer("/agent/runs/"+run)["status"]
        require(state not in ("failed","cancelled","interrupted"), "准备助手会话失败")
        return state=="succeeded"
    wait(finished,time.monotonic()+120,0.5,"准备会话超时")
    owner = f"buyer:{uid}:0"
    require(int(sql(args, f"SELECT COUNT(*) FROM agent_db.agent_automation WHERE owner_key='{owner}'")[0][0])<50,
            "买家提醒名额已满")
    inserted = sql(args, f"""START TRANSACTION;
      INSERT INTO agent_db.agent_automation(id,owner_key,principal,kind,title,rule_label,rule_json,
        target_label,status,max_triggers,conversation_id,request_key)
      SELECT id,owner_key,principal,'logistics_follow','物流跟进','物流异常提醒',JSON_OBJECT('order_no','{order}'),
        '验收订单','paused',5,conversation_id,'{args.run}' FROM agent_db.agent_run WHERE id={run}
        AND conversation_id={conv} AND owner_key='{owner}' AND status='succeeded'
        AND LENGTH(principal->>'$.buyer_session_id')>0;
      INSERT INTO agent_db.automation_watch(key_type,key_id,automation_id)
        SELECT 'order','{order}',id FROM agent_db.agent_automation WHERE id={run} AND request_key='{args.run}';
      SELECT ROW_COUNT(); COMMIT;""")
    require(inserted == [["1"]], "新规则未预设")
    return buyer, uid, order, waybill, run, conv, session


def inject(waybill, marker, event_ms):
    payload = json.dumps(dict(carrier="sf", waybill_no=waybill, events=[
        dict(event_time_ms=event_ms,event_code="exception",description=marker)]))
    proc = subprocess.run(["docker","exec","vc-module-close-carriermock-1","sh","-ec",
        'key=$(cat /run/secrets/carriermock_api_key); exec wget -q -O /dev/null '
        '--header="Authorization: Bearer $key" --header="Content-Type: application/json" '
        '--post-data="$1" http://127.0.0.1:8100/internal/carriermock/tracking',"notice",payload],
        capture_output=True,timeout=20)
    require(proc.returncode==0, "签名承运商回调未成功")
    return time.monotonic_ns()//1000


# 只输出匹配 tracking_event 本轮唯一描述的事务提交时钟，不向宿主机传输其他 binlog 行。
BINLOG_FILTER = r'''
/^#.*(Anonymous_Gtid|GTID|Gtid).*last_committed=/ {
  stamp=""; tracking=0; hit=0
  for(i=1;i<=NF;i++) if($i ~ /^original_commit(ted)?_timestamp=[0-9]+$/) {split($i,a,"="); stamp=a[2]}
}
/^#[[:space:]]+original_commit_timestamp=/ {split($2,a,"="); stamp=a[2]}
/^### (INSERT INTO|UPDATE|DELETE FROM)/ {tracking=($0 ~ /^### INSERT INTO `logistics_db`[.]`tracking_event`[[:space:]]*$/); tracks+=tracking}
/^### +@/ && tracking && index($0,"='" marker "'") {hit=1; markers++}
/^COMMIT/ {if(hit && stamp ~ /^[1-9][0-9]*$/) print stamp; hit=0; tracking=0; stamp=""; commits++}
END {printf "commits=%d tracking=%d marker=%d\n",commits,tracks,markers > "/dev/stderr"}
'''


def binlog_commit(args, before, after):
    name, pos = before[:2]
    require(name==after[0], "上报期间 binlog 轮转，本次精确时钟无法核验")
    require("/" not in name and name.replace(".","").replace("-","").isalnum(), "binlog 名称无效")
    p = subprocess.run(["docker","exec","vc-module-close-mysql-1","bash","-euo","pipefail","-c",
        'command -v mysqlbinlog >/dev/null || exit 72; command -v awk >/dev/null || exit 73; '
        'test -r "/var/lib/mysql/$3" || exit 74; mysqlbinlog --base64-output=DECODE-ROWS -vv --start-position="$1" --stop-position="$2" '
        '"/var/lib/mysql/$3" | awk -v marker="$4" "$5"', "notice",str(int(pos)),str(int(after[1])),
        name,args.run,BINLOG_FILTER],text=True,capture_output=True,timeout=30)
    reasons={72:"容器缺少 mysqlbinlog",73:"容器缺少 awk",74:"binlog 文件不可读"}
    require(p.returncode==0, reasons.get(p.returncode,f"binlog 读取或解析进程失败（退出码 {p.returncode}）"))
    stats=re.search(r"commits=\d+ tracking=\d+ marker=\d+",p.stderr)
    counts=stats.group() if stats else "缺少解析统计"
    require(p.stdout.strip().isdigit(), "未取得本轮唯一物流事务的 binlog 提交时钟，"+counts)
    return int(p.stdout.strip())


def bounds(last_miss, first_hit, commit_lo, commit_hi):
    require(commit_lo<=commit_hi and commit_lo<=first_hit, "时钟区间不一致")
    return max(0,last_miss-commit_hi)/1000, (first_hit-commit_lo)/1000


def rule_scope(plan):
    uid, aid, conv = (int(plan[k]) for k in ("buyer", "automation", "conversation"))
    require(9700000 <= uid < 9701000 and aid > 0 and conv > 0, "样本规则身份无效")
    run = plan["request_key"]
    require(re.fullmatch(r"AN[0-9a-f]{32}", run), "样本轮次无效")
    order = ident(plan["order"])
    return (f"id={aid} AND owner_key='buyer:{uid}:0' AND request_key='{run}' "
            f"AND conversation_id={conv} AND kind='logistics_follow' AND rule_json->>'$.order_no'='{order}'")


def pause_rule(args, plan, buyer=None):
    scope = rule_scope(plan)
    select = f"SELECT status FROM agent_db.agent_automation WHERE {scope}"
    state = sql(args, select)
    require(state in ([["active"]], [["paused"]], [["completed"]]), "未找到归属完全匹配的本轮规则")
    if buyer is None:
        # 启用回执未知时，completed 会让稍晚取得行锁的启用请求返回冲突。
        state = sql(args, f"""START TRANSACTION;
            UPDATE agent_db.agent_automation SET status='completed', updated_at=UTC_TIMESTAMP(3)
            WHERE {scope} AND status IN ('paused','active');
            {select}; COMMIT;""")
        require(state == [["completed"]], "本轮规则未完成或仍可被在途请求启用")
    elif state != [["completed"]]:
        try:
            buyer("/agent/automations/"+str(plan["automation"]), 200, {"status":"paused"}, "PATCH")
        except (RuntimeError, OSError, ValueError) as exc:
            log(args, "rule_pause_receipt_failed",
                reason=str(exc) if type(exc) is RuntimeError else type(exc).__name__)
            state = sql(args, select)
            if state not in ([["paused"]], [["completed"]]):
                raise
        else:
            state = sql(args, select)
    require(state in ([["paused"]], [["completed"]]), "本轮规则未读回停用终态")
    log(args, "rule_cleanup_verified", **plan, status=state[0][0])


def recover(args):
    plan = json.loads((args.from_out / "rule-cleanup.json").read_text())
    pause_rule(args, plan)


def run(args):
    buyer, uid, order, waybill, aid, conv, session = prepare(args)
    plan = dict(request_key=args.run, buyer=uid, automation=aid, conversation=conv, order=order)
    rule_scope(plan)
    # 记录落盘之后才允许首次启用。此文件不含凭据，恢复时重新核对主库归属。
    with (args.out / "rule-cleanup.json").open("x") as f:
        json.dump(plan, f)
        f.flush()
        os.fsync(f.fileno())
    directory = os.open(args.out, os.O_RDONLY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)
    activation_confirmed = False
    try:
        active = buyer("/agent/automations/"+aid, 200, {"status":"active"}, "PATCH")
        require(active["kind"]=="logistics_follow" and active["status"]=="active", "买家开启规则失败")
        activation_confirmed = True
        log(args, "eligible", automation=aid, conversation=conv, order=order, waybill=waybill)
        if args.private_dir:
            handoff(args, uid, order, session)
        measure(args,buyer,uid,order,waybill,aid,conv)
    finally:
        failure = sys.exc_info()[1]
        try:
            if failure is not None:
                log(args, "sample_failed_before_cleanup",
                    reason=str(failure) if type(failure) is RuntimeError else type(failure).__name__)
        finally:
            try:
                pause_rule(args, plan, buyer if activation_confirmed else None)
            finally:
                if args.private_dir:
                    (args.private_dir / "browser-input.json").unlink(missing_ok=True)


def handoff(args, uid, order, session):
    manifest = dict(order_no=order, timeout_s=args.timeout + args.ready_timeout,
                    session={k: session[k] for k in ("user","access_token","refresh_token")})
    temp = args.private_dir / "browser-input.tmp"
    try:
        with os.fdopen(os.open(temp, os.O_CREAT|os.O_EXCL|os.O_WRONLY, 0o600), "w") as f:
            json.dump(manifest, f)
        os.link(temp, args.private_dir / "browser-input.json")
    finally:
        temp.unlink(missing_ok=True)
    log(args,"await_browser",buyer_id=uid,order_no=order)
    print(f"买家 {uid}，订单 {order} 已就绪，等待 Chrome。", flush=True)
    ready = args.private_dir / "browser-ready"
    wait(ready.is_file,time.monotonic()+args.ready_timeout,0.05,"未收到 Chrome 就绪回执")
    (args.private_dir / "browser-input.json").unlink()


def measure(args,buyer,uid,order,waybill,aid,conv):
    def poll():
        start = time.monotonic_ns()//1000
        page = buyer("/messages?type=assistant")
        matches = [m["id"] for m in page["items"] if m["type"]=="assistant" and
                   m["link"]=="/assistant/"+conv and ("订单 "+order+" ") in m["body"]]
        end = time.monotonic_ns()//1000
        require(len(matches)<=1, "本轮出现重复站内信")
        log(args, "list_poll", start_us=start, end_us=end, matching_ids=matches)
        return start, end, matches

    last, _, existing = poll()
    require(not existing, "事件前已存在匹配消息")
    if args.commit_clock=="binlog":
        before = sql(args,"SHOW BINARY LOG STATUS")[0]
    local_lo = time.monotonic_ns()//1000
    host_lo = time.time_ns()//1000
    db_us = int(sql(args,"SELECT CAST(UNIX_TIMESTAMP(UTC_TIMESTAMP(6))*1000000 AS UNSIGNED)")[0][0])
    host_hi = time.time_ns()//1000
    local_hi = time.monotonic_ns()//1000
    deadline = time.monotonic()+args.timeout
    trigger_host_us = time.time_ns()//1000
    start = time.monotonic_ns()//1000
    def report():
        ack = inject(waybill,args.run,db_us//1000)
        ack_host_us = time.time_ns()//1000
        after = sql(args,"SHOW BINARY LOG STATUS")[0] if args.commit_clock=="binlog" else None
        facts = sql(args, f"""SELECT o.id,s.updated_at,e.created_at,o.created_at,
          CAST(UNIX_TIMESTAMP(e.created_at)*1000000 AS UNSIGNED) FROM logistics_db.shipment s
          JOIN logistics_db.tracking_event e ON e.shipment_id=s.id
          JOIN logistics_db.outbox o ON o.sharding_key=s.order_no AND o.topic='vc_logistics' AND o.tag='exception'
            AND o.payload->>'$.data.event_time_ms'='{db_us//1000}' AND o.payload->>'$.data.waybill_no'=s.waybill_no
          WHERE s.status='exception' AND s.order_no='{order}' AND s.waybill_no='{waybill}'
            AND e.event_code='exception' AND e.description='{args.run}' AND e.event_time=FROM_UNIXTIME({db_us//1000}/1000)""")
        require(len(facts)==1, "权威运单、异常轨迹及对应 outbox 未唯一匹配")
        event = ident(facts[0][0])
        written_us = int(facts[0][4])
        commit = binlog_commit(args,before,after) if after else None
        log(args,"source_commit",order_no=order,buyer_id=uid,event_id=event,clock=args.commit_clock,
            commit_epoch_us=commit,commit_db_epoch_bounds_us=[max(written_us,db_us+start-local_hi),db_us+ack-local_lo],
            commit_host_epoch_bounds_us=[max(trigger_host_us,written_us-db_us+host_lo),ack_host_us],
            shipment_updated_at_utc=facts[0][1],tracking_created_at_utc=facts[0][2],
            outbox_created_at_utc=facts[0][3], callback_ack_monotonic_us=ack,
            db_minus_host_us=[db_us-host_hi,db_us-host_lo])
        return ack,event,commit,written_us

    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
        injection = pool.submit(report)
        while True:
            if injection.done():
                injection.result()
            sent, hit, messages = poll()
            require(time.monotonic()<=deadline,"买家站内信列表可见性超时")
            if messages:
                break
            last = sent
            time.sleep(args.poll_ms/1000)
        ack,event,commit_us,written_us = injection.result()

    message = ident(messages[0])
    notice_key = f"agent-automation:{aid}:{event}"
    def fired():
        return sql(args, f"""SELECT m.id FROM agent_db.automation_trigger t JOIN notify_db.message m
           ON m.user_type='buyer' AND m.user_id={uid} AND m.type='assistant'
           AND m.idempotency_key=CAST('{notice_key}' AS BINARY)
           WHERE t.automation_id={aid} AND t.event_id='{event}' AND t.outcome='fired'
           AND t.subject='order:{order}' AND t.notified=1 AND m.id={message}""")==[[message]]
    commit_lo,commit_hi=max(start,local_lo+written_us-db_us),ack
    if args.commit_clock=="binlog":
        commit_lo=max(start,local_lo+commit_us-db_us)
        commit_hi=min(ack,local_hi+commit_us-db_us)
    low,high=bounds(last,hit,commit_lo,commit_hi)
    log(args,"notice_result",order=order,event=event,message=message,buyer_id=uid,
        commit_clock=args.commit_clock,commit_epoch_us=commit_us,commit_monotonic_us=[commit_lo,commit_hi],
        clock_sync_rtt_ms=(local_hi-local_lo)/1000, callback_ack_us=ack, input_start_us=start,
        last_negative_request_us=last, first_visible_response_us=hit,
        latency_lower_ms=low,latency_upper_ms=high,after_input_end_ms=max(0,hit-ack)/1000)
    if args.private_dir:
        seen_path = args.private_dir / "browser-seen.json"
        # 观察器独立计时并原子发布。即使控制端稍晚读到，仍按事件时间判定。
        if not seen_path.is_file():
            wait(seen_path.is_file, deadline + args.ready_timeout, 0.05, "Chrome 首现回执未送达")
        seen = json.loads(seen_path.read_text())
        require(seen["order_no"] == order and seen["message_id"] == message,
                "Chrome 首现订单或消息 ID 与买家列表不匹配")
        # 浏览器将可见性采样时间向下取整到毫秒。宿主时钟与 MySQL 对时误差保留为区间。
        seen_us = int(seen["seen_unix_ms"])*1000
        require(host_lo <= seen_us+999 and seen_us <= time.time_ns()//1000,"Chrome 首现时间越界")
        if commit_us is not None:
            dom_low = (seen_us+db_us-host_hi-commit_us)/1000
            dom_high = (seen_us+999+db_us-host_lo-commit_us)/1000
        else:
            dom_low,dom_high = bounds(local_lo+seen_us-host_hi,local_hi+seen_us+999-host_lo,commit_lo,commit_hi)
        require(dom_high >= 0, "Chrome 观测在提交前")
        log(args,"browser_result",order_no=order,buyer_id=uid,message_id=seen["message_id"],
            seen_unix_ms=seen["seen_unix_ms"],commit_epoch_us=commit_us,
            dom_latency_lower_ms=max(0,dom_low),dom_latency_upper_ms=dom_high)
        require(seen_us + 999 <= trigger_host_us + args.timeout * 1_000_000, "DOM 首现超过观察窗口")
        if args.max_dom_ms is not None:
            require(dom_high<=args.max_dom_ms,"DOM 提醒延迟上界超过门槛")
    wait(fired,time.monotonic()+10,0.1,"触发回执与买家消息 ID 不一致")
    log(args, "business_receipt_verified", event=event, message=message,
        verified_monotonic_us=time.monotonic_ns()//1000)
    require(high <= args.timeout*1000,"提醒延迟上界超过期限")
    if args.max_latency_ms is not None:
        require(high <= args.max_latency_ms, "提醒延迟上界未达到预设门槛")
    if args.replay_binary:
        import replay
        replay.verify(args, uid, order, waybill, aid, conv, event, message)
