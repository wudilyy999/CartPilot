import fcntl
import os
import threading
from contextlib import contextmanager

import json
import re
import subprocess
import time


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def ident(value):
    value = str(value)
    require(re.fullmatch(r"[A-Za-z0-9_-]{1,64}", value), "业务标识格式错误")
    return value


def sql(args, query):
    # ship-mysql 从容器内的 secret 取凭据。禁止回显输入或 mysql 的错误行。
    proc = subprocess.run([str(args.mysql)], input="SET time_zone='+00:00';\n" + query,
                          text=True, capture_output=True, timeout=30)
    require(proc.returncode == 0, "验收 SQL 执行失败")
    return [line.split("\t") for line in proc.stdout.splitlines()]


def progress():
    raw = subprocess.check_output([
        "docker", "exec", "vc-module-close-rocketmq-broker-1", "sh",
        "/home/rocketmq/rocketmq-5.3.3/bin/mqadmin", "consumerProgress",
        "-n", "rocketmq-namesrv:9876", "-g", "cg_agent_trigger", "-t", "vc_order",
    ], text=True, timeout=45)
    return parse_progress(raw)


def parse_progress(raw):
    queues = {}
    for line in raw.splitlines():
        cols = line.split()
        if cols[:1] == ["vc_order"]:
            broker, qid = cols[1:3]
            key = f"{broker}/{qid}"
            require(key not in queues, "重复队列")
            queues[key] = dict(broker=int(cols[3]), consumer=int(cols[4]))
    expected = {f"broker-a/{i}" for i in range(8)}
    require(queues.keys() == expected, "vc_order 的 8 个队列未全部取得")
    require(all(0 <= q["consumer"] <= q["broker"] for q in queues.values()),
            "无效或未初始化的消费位点")
    return queues


@contextmanager
def lock_round(directory):
    # 活跃的原轮次和并行恢复共享同一个宿主目录锁。异常退出后由系统释放。
    fd = os.open(directory, os.O_RDONLY)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield fd
    finally:
        os.close(fd)


# Jaeger 成功消费者通常没有 status 标签，失败跨度由 observe.Begin 标为 ERROR。
def successful_child(span, trace_id, parent, tags):
    return (span["traceID"] == trace_id and span["startTime"] > 0 and span["duration"] >= 0
            and tags.get("span.kind") == "consumer" and tags.get("error", False) in (False, "false")
            and tags.get("otel.status_code", "UNSET") in ("UNSET", "OK", 0, 1)
            and any(r["refType"] == "CHILD_OF" and r["traceID"] == trace_id and r["spanID"] == parent
                    for r in span.get("references", [])))


_log_lock = threading.Lock()


def log(args, stage, **facts):
    row = dict(stage=stage, observed_at_ms=time.time_ns() // 1_000_000, **facts)
    with _log_lock, (args.out / "events.jsonl").open("a", encoding="utf8") as out:
        out.write(json.dumps(row, ensure_ascii=False) + "\n")


def wait(check, deadline, interval, reason):
    while time.monotonic() < deadline:
        value = check()
        if value and time.monotonic() <= deadline:
            return value
        time.sleep(min(interval, max(0, deadline - time.monotonic())))
    raise RuntimeError(reason)
