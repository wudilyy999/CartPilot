import concurrent.futures
import http.client
import json
import os
import re
import select
import subprocess
import time
import urllib.error
import urllib.request
from collections import Counter, defaultdict
from pathlib import Path

from common import ident, lock_round, log, progress, require, sql, successful_child, wait


ERRORS = (RuntimeError, OSError, ValueError, KeyError, TypeError, IndexError, subprocess.SubprocessError)
INTENT = "orders-intent.json"
RECOVERY_PENDING = "orders-recovery-pending.json"


def reason(exc):
    return str(exc) if type(exc) is RuntimeError else type(exc).__name__


def validate(rows, n):
    require(len(rows) == n and all(r["code"] == "ok" for r in rows), "建单不完整，见 prepared")
    for key in ("trade", "order", "key", "buyer"):
        require(len({ident(r[key]) for r in rows}) == n, f"重复的 {key}")


def identities(rows):
    return {(r["buyer"], r["key"], r["trade"], r["order"]) for r in rows}


def validate_input(burst, prepared):
    rows = burst["rows"]
    require(burst["stage"] == "input_end" and len(rows) == len(prepared)
            and identities(rows) == identities(prepared), "input_end 与 prepared 逐笔身份不符")
    duration = burst["end_us"] - burst["start_us"]
    require(burst["start_us"] > 0 and max(r["end_us"] for r in rows) == duration,
            "input_end 非最后一笔结束时刻")
    edges = []
    for row in rows:
        require(type(row["start_us"]) is int and type(row["end_us"]) is int
                and 0 <= row["start_us"] < row["end_us"] <= duration
                and isinstance(row["code"], str) and row["code"],
                "首次 RPC 时间区间或结果无效")
        edges.extend(((row["start_us"], 1), (row["end_us"], -1)))
    active = peak = 0
    for _, delta in sorted(edges):  # 半开区间，同微秒结束先于开始。
        active += delta
        peak = max(peak, active)
    return peak


def scope(rows):
    return ",".join("'" + ident(r["trade"]) + "'" for r in rows)


def gate(cutoff, observed):
    return all(observed[k]["consumer"] >= v["broker"] for k, v in cutoff.items())


def trace_end(trace, tid, parent, earliest_us, evidence=None):
    ends = []
    for span in trace["spans"]:
        if (span["traceID"] != tid or span["operationName"] != "vc_order"
                or trace["processes"][span["processID"]]["serviceName"] != "agent"):
            continue
        refs = span.get("references", [])
        tags = {x["key"]: x["value"] for x in span["tags"]}
        accepted = span["startTime"] >= earliest_us and successful_child(span, tid, parent, tags)
        end = span["startTime"] + span["duration"]
        if accepted:
            ends.append(end)
        if evidence is not None:
            evidence.append(dict(span=span["spanID"], references=refs, start_us=span["startTime"], end_us=end,
                                 kind=tags.get("span.kind"), error=tags.get("error"),
                                 otel_status=tags.get("otel.status_code"), accepted=accepted))
    return min(ends) if ends else None


def events_for(args, rows):
    return sql(args, f"""SELECT sharding_key,id,status,payload->>'$.trace_parent'
      FROM order_db_0.outbox WHERE sharding_key IN ({scope(rows)}) AND topic='vc_order' AND tag='closed'
      AND payload->>'$.event_type'='order.closed' AND payload->>'$.data.trade_no'=CAST(sharding_key AS BINARY)
      AND payload->>'$.event_id'=CAST(id AS BINARY) ORDER BY sharding_key""")


def agent_times(args, rows, burst, deadline):
    expected = {r["trade"] for r in rows}
    ends = {}
    events = {}

    starts = {r["trade"]: burst["start_us"] + r["start_us"] for r in burst["rows"]}

    def lookup(item):
        trade, (tid, parent) = item
        try:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return trade, None, "timeout", []
            with urllib.request.urlopen(args.jaeger + "/api/traces/" + tid, timeout=min(5, remaining)) as resp:
                traces = json.load(resp)["data"]
            spans = []
            matched = [end for tr in traces if (end := trace_end(tr, tid, parent, starts[trade], spans)) is not None]
            return trade, min(matched) if matched else None, "no_matching_success", spans
        except urllib.error.HTTPError as exc:
            return trade, None, f"HTTP {exc.code}", []
        except (http.client.HTTPException, OSError, ValueError, KeyError, TypeError) as exc:
            return trade, None, reason(exc), []

    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
        def check():
            if events.keys() != expected:
                found = events_for(args, rows)
                events.update({r[0]: r for r in found})
                require(len(found) == len({r[0] for r in found}), "一笔交易出现多个关单事件")
            parents = {}
            issues = {}
            for trade, (_, _, _, raw) in events.items():
                m = re.fullmatch(r"00-([0-9a-f]{32})-([0-9a-f]{16})-[0-9a-f]{2}", raw)
                if not m or int(m[1], 16) == 0 or int(m[2], 16) == 0:
                    issues[trade] = "invalid_trace_parent"
                else:
                    parents[trade] = m.groups()
            usage = Counter(parents.values())
            for trade, parent in parents.items():
                if usage[parent] > 1:
                    issues[trade] = "duplicate_trace_parent"
                    ends.pop(trade, None)
            todo = [(t, p) for t, p in parents.items() if t not in ends and t not in issues]
            new = {}
            spans = {}
            for trade, end, error, candidates in pool.map(lookup, todo):
                if candidates:
                    spans[trade] = candidates
                if end is None:
                    issues[trade] = error
                else:
                    new[trade] = end
            ends.update(new)
            log(args, "trace_coverage", matched=len(ends), missing=sorted(expected - ends.keys()),
                new_success_us=new, issues=issues, spans=spans)
            return ends.keys() == expected
        try:
            wait(check, deadline, 2, "逐笔助手成功消费跨度未齐")
        finally:
            log(args, "agent_success_us", by_trade=ends, events=list(events.values()),
                missing=sorted(expected - ends.keys()))
    drain = max(0, (max(ends.values()) - burst["end_us"]) / 1e6)
    log(args, "agent_result", matched=len(ends), agent_drain_s=drain)
    return drain


def queues(args, rows, before, end_lower, received, deadline):
    expected = {r["trade"] for r in rows}

    def published():
        events = events_for(args, rows)
        published_trades = {r[0] for r in events if r[2] == "1"}
        log(args, "publish_progress", total=len(events), missing=sorted(expected - published_trades),
            events=events)
        return events if len(events) == len(expected) and published_trades == expected else None

    events = wait(published, deadline, 1, "本轮关单未全部投递")
    log(args, "published", events=events)
    cutoff_started = time.monotonic()
    cutoff = progress()
    log(args, "frozen_cutoff", queues=cutoff)
    require(sum(v["broker"] - before[k]["broker"] for k, v in cutoff.items()) >= len(rows),
            "发布后 broker 位点增量不足")
    last_miss = 0
    observed = cutoff
    sampled = cutoff_started
    while not gate(cutoff, observed):
        last_miss = sampled - received
        require(time.monotonic() < deadline, "订单消费组未追平本轮截止水位")
        time.sleep(min(args.queue_poll, max(0, deadline - time.monotonic())))
        sampled = time.monotonic()
        observed = progress()
        log(args, "consumer_progress", queues=observed)
    observed_at = time.monotonic()
    elapsed = observed_at - end_lower
    log(args, "queues_caught", last_incomplete_observation_s=last_miss,
        first_complete_observation_s=elapsed, input_end_sync_width_s=received-end_lower)
    require(observed_at <= deadline, "队列观察超过截止时间")
    return elapsed


def intent_rows(run, n):
    require(re.fullmatch(r"AN[0-9a-f]{32}", run) and 1 <= n <= 1000, "轮次或买家范围无效")
    return [dict(buyer=9700000+i, key=f"{run}-{i}") for i in range(n)]


def primary_orders(args, intent, run):
    # 取交易下全部店铺单。先过滤 shop_id 会掩盖跨店交易，取消其中一单会整笔关闭。
    shards = defaultdict(list)
    for r in intent:
        shards[r["buyer"] % 64].append(f"({r['buyer']},'{ident(r['key'])}')")
    statements = ["SELECT @@global.read_only,@@global.super_read_only,name FROM product_db.shop WHERE id=920010"]
    for shard, pairs in shards.items():
        statements.append(f"""SELECT t.buyer_id,t.idempotency_key,t.trade_no,t.status,o.order_no,
          o.buyer_id,o.shop_id,o.status,COALESCE(o.close_reason='买家取消：{ident(run)}',0)
          FROM order_db_0.trade_{shard:02} t LEFT JOIN order_db_0.shop_order_{shard:02} o
          ON o.trade_no=t.trade_no WHERE (t.buyer_id,t.idempotency_key) IN ({','.join(pairs)})""")
    raw = sql(args, ";\n".join(statements))
    require(raw[:1] == [["0", "0", "验收样例店"]], "主库或验收商店不匹配")
    owned = []
    rejected = []
    by_key = defaultdict(list)
    expected = {(r["buyer"], r["key"]) for r in intent}
    for record in raw[1:]:
        by_key[(int(record[0]), record[1])].append(record)
    for pair, matches in by_key.items():
        buyer, key, trade, status, order, shop_buyer, shop, order_status, first = matches[0]
        if (len(matches) != 1 or pair not in expected or buyer != shop_buyer or shop != "920010"):
            rejected.extend(matches)
            continue
        owned.append(dict(buyer=int(buyer), key=key, trade=ident(trade), order=ident(order),
                          status=status, order_status=order_status, first=first == "1"))
    return owned, rejected


def released_trades(args, rows):
    if not rows:
        return set()
    records = sql(args, f"""SELECT s.trade_no,MIN(s.sku_id) FROM inventory_db.stock_reservation s
      LEFT JOIN inventory_db.stock_ledger l ON l.biz_no=s.trade_no AND l.sku_id=s.sku_id
      AND l.biz_type='release' AND l.delta_available=1 AND l.delta_reserved=-1 AND l.delta_sold=0
      WHERE s.trade_no IN ({scope(rows)}) GROUP BY s.trade_no
      HAVING COUNT(*)=1 AND MIN(s.quantity)=1 AND MIN(s.status)=3 AND COUNT(l.biz_no)=1""")
    skus = {(r["trade"], str(9601500 + r["buyer"] - 9700000)) for r in rows}
    return {t for t, sku in records if (t, sku) in skus}


def business(args, rows, end_lower, deadline):
    wanted = {r["trade"] for r in rows}

    def check():
        owned, rejected = primary_orders(args, rows, args.run)
        closed = {r["trade"] for r in owned if r["first"] and r["status"] == r["order_status"] == "closed"
                  and (r["buyer"], r["key"], r["trade"], r["order"]) in expected}
        paid_fence = {t for t, in sql(args, f"SELECT trade_no FROM payment_db.trade_closed WHERE trade_no IN ({scope(rows)})")}
        released = released_trades(args, rows)
        log(args, "business_progress", rejected=rejected, missing_close=sorted(wanted - closed),
            missing_payment=sorted(wanted - paid_fence), missing_release=sorted(wanted - released))
        return not rejected and closed == paid_fence == released == wanted

    expected = identities(rows)
    wait(check, deadline, 1, "本轮买家关单来源、支付屏障或库存释放未齐")
    log(args, "business_caught", observed_upper_s=time.monotonic()-end_lower)


def marketing(args, rows, mode, deadline):
    wanted = {r["trade"] for r in rows}

    def check():
        matched = sql(args, f"""SELECT o.sharding_key,o.id FROM order_db_0.outbox o
          JOIN marketing_db.consumed_message m ON m.consumer_group='cg_marketing'
          AND m.message_key=CAST(o.id AS BINARY)
          JOIN marketing_db.marketing_order_result v ON v.trade_no=CAST(o.sharding_key AS BINARY) AND v.status='closed'
          WHERE o.sharding_key IN ({scope(rows)}) AND o.topic='vc_order' AND o.tag='closed'""")
        missing = wanted - {t for t, _ in matched}
        log(args, "marketing_projection", mode=mode, matched=len(matched), missing_count=len(missing),
            missing=sorted(missing),
            observed_after_input_s=time.monotonic() - (deadline - args.timeout))
        return not missing and len(matched) == len(rows)

    if mode == "wait":
        wait(check, deadline, 1, "逐笔营销消费回执或关单结果未齐")
    else:
        check()


def notices(args, rows):
    events = events_for(args, rows)
    ids = ",".join("'" + ident(r[1]) + "'" for r in events)
    unexpected = []
    if ids:
        unexpected = sql(args, f"""SELECT 'dead_letter',message_key FROM agent_db.mq_dead_letter
          WHERE consumer_group='cg_agent_trigger' AND topic='vc_order' AND tag='closed' AND message_key IN ({ids});
          SELECT 'check',event_id FROM agent_db.automation_check WHERE event_id IN ({ids});
          SELECT 'trigger',event_id FROM agent_db.automation_trigger WHERE event_id IN ({ids});
          SELECT 'message',idempotency_key FROM notify_db.message WHERE type='assistant'
          AND idempotency_key LIKE 'agent-automation:%'
          AND SUBSTRING_INDEX(idempotency_key,':',-1) IN ({ids})""")
    actual = sum(kind == "message" for kind, _ in unexpected)
    log(args, "notice_check", events=len(events), unexpected=unexpected, notices_actual=actual)
    require(not unexpected, "本轮事件产生助手通知、任务或消费死信")
    require(len(events) == len(rows) and {e[0] for e in events} == {r["trade"] for r in rows},
            "零通知核验未覆盖每笔关单事件")
    return len(events), actual


def measure(args, rows, before, burst, end_lower, received, peak):
    deadline = end_lower + args.timeout
    mode = getattr(args, "marketing_mode", "wait")
    failures = sum(r["code"] != "ok" for r in burst["rows"])
    errors = {}
    results = {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        jobs = {
            pool.submit(agent_times, args, rows, burst, deadline + args.trace_timeout): "agent",
            pool.submit(queues, args, rows, before, end_lower, received, deadline): "queues",
            pool.submit(business, args, rows, end_lower, deadline): "business",
        }
        if mode == "wait":
            jobs[pool.submit(marketing, args, rows, mode, deadline)] = "marketing"
        for future in concurrent.futures.as_completed(jobs):
            name = jobs[future]
            try:
                results[name] = future.result()
                if name == "agent":
                    require(results[name] <= args.timeout, "最后一笔助手成功处理超过期限")
                    if args.max_drain_s is not None:
                        require(results[name] <= args.max_drain_s, "助手实际处理耗时超过门槛")
            except ERRORS as exc:
                errors[name] = reason(exc)
                log(args, "gate_failed", gate=name, reason=reason(exc))
    # 给异步消费者机会完成后，核对本次事件的实际通知，其他门禁失败也保留这次取样。
    event_count, actual = None, None
    try:
        event_count, actual = notices(args, rows)
    except ERRORS as exc:
        errors["notices"] = reason(exc)
        log(args, "gate_failed", gate="notices", reason=reason(exc))
    if mode == "observe":
        try:
            marketing(args, rows, mode, deadline)
        except ERRORS as exc:
            errors["marketing"] = reason(exc)
            log(args, "gate_failed", gate="marketing", reason=reason(exc))
    log(args, "close_result", events=event_count, notices_actual=actual, notices_expected=0,
        rpc_failures=failures, peak_in_flight=peak, agent_drain_s=results.get("agent"),
        queue_observed_after_input_s=results.get("queues"), marketing_mode=mode, errors=errors)
    require(not failures and peak == len(rows) and not errors,
            "首次取消、在途并发峰值或关单门禁未通过，见 input_end 与 close_result")


# 这些错误由结算或预占在交易写入前返回。传输失败、处理中和未知结果均需重查。
REJECTED_BEFORE_ORDER = {
    "ADDRESS_CHANGED", "ADDRESS_REQUIRED", "CHECKOUT_EXPIRED", "INVENTORY_INSUFFICIENT",
    "ITEM_UNAVAILABLE", "PRICE_CHANGED", "QUANTITY_EXCEEDED", "REGION_UNDELIVERABLE", "VERSION_MISMATCH",
}


def container_name(run, cleanup=False):
    return ("vc-orders-cleanup-" if cleanup else "vc-orders-") + run.lower()


def leave_recovery(args, run, keys, cause, containers=()):
    source = getattr(args, "from_out", args.out)
    facts = dict(source_run=run, from_out=str(Path(source).resolve()), keys=sorted(keys),
                 possible_containers=list(containers), reason=cause)
    # 独立输出目录保存原清单入口与未决键；恢复不会改写原轮证据。
    path = args.out / RECOVERY_PENDING
    tmp = path.with_suffix(".tmp")
    with tmp.open("w") as f:
        json.dump(facts, f, ensure_ascii=False)
        f.flush()
        os.fsync(f.fileno())
    tmp.replace(path)
    directory = os.open(args.out, os.O_RDONLY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)
    log(args, "recovery_required", **facts)


def read_stage(proc, stage, timeout):
    deadline = time.monotonic() + timeout
    data = bytearray()
    while True:
        remaining = deadline - time.monotonic()
        require(remaining > 0 and select.select([proc.stdout], [], [], remaining)[0],
                f"等待 {stage} 完整回执超时")
        chunk = os.read(proc.stdout.fileno(), 65536)
        require(chunk, f"{stage} 完整回执前进程关闭输出")
        data.extend(chunk)
        require(len(data) <= 2 * 1024 * 1024, f"{stage} 回执超过千笔协议的大小上限")
        if b"\n" in chunk:
            result = json.loads(data)
            require(result["stage"] == stage, f"未收到 {stage} 阶段回执")
            return result


def command(args, run, cleanup=False):
    cmd = ["docker", "run", "--rm", "-i", "--pull", "never", "--network", "vc-module-close_default",
           "--entrypoint", "/burst", "--mount",
           f"type=bind,src={args.binary.resolve(strict=True)},dst=/burst,readonly"]
    cmd.extend(["--name", container_name(run, cleanup)])
    cmd.extend([args.image, "-run", run])
    return cmd + (["-recover"] if cleanup else ["-n", str(args.n)])


def cleanup_orders(args, run, intent, prepared=(), not_sent=False):
    keys = {r["key"] for r in intent}
    pairs = {(r["buyer"], r["key"]) for r in intent}
    # 旧版 prepared 在验证前记录；有身份歧义的回执不能证明某键被拒绝。
    if (len(prepared) != len(intent)
            or not all(isinstance(r, dict) and {"buyer", "key", "code", "trade", "order"} <= r.keys()
                       for r in prepared)
            or {(r["buyer"], r["key"]) for r in prepared} != pairs):
        prepared = ()
    seen = identities(r for r in prepared if r["code"] == "ok")
    declined = {r["key"]: r["code"] for r in prepared if r["code"] in REJECTED_BEFORE_ORDER}
    unsent = keys if not_sent else set()
    log(args, "submission_outcomes", source_run=run, not_sent=sorted(unsent), business_rejected=declined)
    attempted = set()
    protocol_error = None
    deadline = time.monotonic() + args.timeout

    while True:
        owned, rejected = primary_orders(args, intent, run)
        current = identities(owned)
        lost = sorted(seen - current)
        changed_keys = {(buyer, key) for buyer, key, _, _ in lost}
        seen.update(current)
        pending = [r for r in owned if r["status"] == r["order_status"] == "pending_payment"]
        closed = [r for r in owned if r["status"] == r["order_status"] == "closed"]
        absent = sorted(keys - {r["key"] for r in owned} - {r[1] for r in rejected})
        unknown = sorted(set(absent) - unsent - declined.keys())
        todo = [r for r in pending if r["trade"] not in attempted and (r["buyer"], r["key"]) not in changed_keys]
        log(args, "cleanup_scope", source_run=run, owned=owned, absent_keys=absent, rejected=rejected, lost=lost)
        remaining = deadline - time.monotonic()
        if todo and remaining > 0 and not protocol_error:
            attempted.update(r["trade"] for r in todo)
            try:
                proc = subprocess.run(command(args, run, cleanup=True), input=json.dumps(todo), text=True,
                                      stdout=subprocess.PIPE, check=True, timeout=remaining)
                reply = json.loads(proc.stdout)
                log(args, "cleanup_rpc", source_run=run, rows=reply["rows"])
                require(reply["stage"] == "cleanup_rpc" and len(reply["rows"]) == len(todo)
                        and identities(reply["rows"]) == identities(todo), "收尾 RPC 回执范围不匹配")
            except subprocess.TimeoutExpired:
                protocol_error = "补偿进程超时"
                leave_recovery(args, run, set(unknown) | {r["key"] for r in owned}, "补偿进程超时，须核实容器退出及订单终态",
                               [container_name(run, cleanup=True)])
            except ERRORS as exc:
                protocol_error = reason(exc)
                log(args, "cleanup_rpc_failed", source_run=run, reason=reason(exc))
            # 即便进程中途异常或超时返回，也必须在 RPC 之后重新读取事实。
            continue
        released = released_trades(args, closed)
        missing_release = sorted(r["trade"] for r in closed if r["trade"] not in released)
        log(args, "cleanup_readback", source_run=run, closed=[r["trade"] for r in closed],
            pending=[r["trade"] for r in pending], absent_keys=absent, missing_release=missing_release)
        require(not rejected and not lost, "收尾存在归属异常或此前查到的订单缺失")
        require(len(closed) + len(pending) == len(owned), "收尾发现非待付款且未关闭的订单")
        if protocol_error:
            raise RuntimeError("收尾进程异常，已保留主库读回：" + protocol_error)
        if not pending and not missing_release and not unknown:
            break
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            unresolved = set(unknown) | {r["key"] for r in pending}
            unresolved.update(r["key"] for r in closed if r["trade"] in missing_release)
            cause = "收尾观察到期，建单结果未知或关单、库存释放未齐"
            leave_recovery(args, run, unresolved, cause)
            raise RuntimeError(cause)
        time.sleep(min(1, remaining))
    log(args, "cleanup_complete", source_run=run, found=len(seen), attempted=len(attempted))


def wait_for_producer(args, run):
    # 本地客户端被杀不等于 Docker 已删除容器。恢复写入前同时检查两种客户端。
    names = [container_name(run), container_name(run, cleanup=True)]
    deadline = time.monotonic() + args.timeout

    def finished():
        active = subprocess.check_output(
            ["docker", "ps", "-a", "--filter", f"name=^/({names[0]}|{names[1]})$",
             "--format", "{{.Names}}"], text=True, timeout=min(15, max(0, deadline - time.monotonic()))).strip()
        return not active
    wait(finished, deadline, 1, "原轮次建单或补偿容器尚未确认退出")


def recover(args):
    source = Path(args.from_out)
    require(source.resolve() != args.out.resolve(), "恢复证据需要独立输出目录")
    with lock_round(source):
        manifest = json.loads((source / INTENT).read_text())
        run, intent = manifest["run"], manifest["rows"]
        require(intent == intent_rows(run, len(intent)), "恢复清单的买家或幂等键不匹配")
        log(args, "recover_intent", source_run=run, rows=intent)
        prepared = []
        not_sent = False
        evidence = source / "events.jsonl"
        if evidence.exists():
            with evidence.open("rb") as stream:
                for line in stream:
                    if not line.endswith(b"\n"):  # 进程可能在写最后一行时被中断。
                        break
                    event = json.loads(line)
                    if event["stage"] == "prepared":
                        prepared = event["rows"]
                    if event["stage"] == "producer_not_started" and event["source_run"] == run:
                        not_sent = True
        finish_round(args, run, intent, prepared, not_sent, check_containers=not not_sent)


def finish_round(args, run, intent, prepared, not_sent, check_containers):
    try:
        if check_containers:
            wait_for_producer(args, run)
        cleanup_orders(args, run, intent, prepared, not_sent)
    except ERRORS + (KeyboardInterrupt,) as exc:
        if not (args.out / RECOVERY_PENDING).exists():
            containers = [] if not_sent else [container_name(run), container_name(run, cleanup=True)]
            leave_recovery(args, run, [r["key"] for r in intent], reason(exc), containers)
        raise


def run(args):
    run = args.run
    intent = intent_rows(run, args.n)
    require(getattr(args, "marketing_mode", "wait") in ("wait", "observe"), "营销模式无效")
    cmd = command(args, run)
    with lock_round(args.out) as directory:
        owned, rejected = primary_orders(args, intent, run)
        require(not owned and not rejected, "本轮请求键已存在，不能开始新实验")
        with (args.out / INTENT).open("x", encoding="utf8") as f:
            json.dump(dict(run=run, rows=intent), f)
            f.flush()
            os.fsync(f.fileno())
        os.fsync(directory)
        receipts = []
        not_sent = False
        producer_done = False
        first_error = None
        try:
            try:
                proc = subprocess.Popen(cmd, bufsize=0, stdin=subprocess.PIPE, stdout=subprocess.PIPE)
            except OSError:
                not_sent = True
                log(args, "producer_not_started", source_run=run)
                raise
            try:
                prepared = read_stage(proc, "prepared", args.timeout)
                rows = prepared["rows"]
                log(args, "prepared", rows=rows)
                receipts = rows
                validate(rows, args.n)
                require({(r["buyer"], r["key"]) for r in rows} == {(r["buyer"], r["key"]) for r in intent},
                        "建单结果与本轮买家或请求键不匹配")
                owned, rejected = primary_orders(args, intent, run)
                require(not rejected and identities(owned) == identities(rows)
                        and all(r["status"] == r["order_status"] == "pending_payment" for r in owned),
                        "屏障前主库订单归属或待付款状态不一致")
                wait(lambda: sql(args, f"""SELECT COUNT(DISTINCT sharding_key) FROM order_db_0.outbox
                     WHERE sharding_key IN ({scope(rows)}) AND topic='vc_order' AND tag='created' AND status=1""")
                     == [[str(args.n)]], time.monotonic()+args.timeout, 1, "建单消息尚未全部投递")
                before = progress()
                log(args, "before_burst", queues=before)
                release = time.monotonic()
                proc.stdin.write(b"start\n")
                proc.stdin.close()
                burst = read_stage(proc, "input_end", args.timeout)
                received = time.monotonic()
                log(args, "input_end", **{k: v for k, v in burst.items() if k != "stage"})
                try:
                    producer_done = proc.wait(timeout=args.timeout) == 0
                except subprocess.TimeoutExpired as exc:
                    raise RuntimeError("等待首次关单进程退出超时") from exc
            finally:
                proc.stdin.close()
                proc.stdout.close()
                if proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=min(5, args.timeout))
            require(producer_done, "关单进程退出异常")
            peak = validate_input(burst, rows)
            log(args, "input_concurrency", peak_in_flight=peak, requested=args.n)
            end_lower = release + (burst["end_us"] - burst["start_us"]) / 1e6
            measure(args, rows, before, burst, end_lower, received, peak)
        except ERRORS + (KeyboardInterrupt,) as exc:
            first_error = reason(exc)
            log(args, "first_run_failed", reason=first_error)
            raise
        finally:
            try:
                finish_round(args, run, intent, receipts, not_sent, check_containers=not (not_sent or producer_done))
            except ERRORS as exc:
                log(args, "cleanup_failed", source_run=run, reason=reason(exc))
                if first_error:
                    raise RuntimeError(f"首次验收失败（{first_error}），收尾也失败（{reason(exc)}）") from exc
                raise
