"""单个已通知的物流异常的 RocketMQ 重投验收。由 notice.measure 在可选档调用。"""
import hashlib
import json
from pathlib import Path
import subprocess
import time
import urllib.error
import urllib.request
import uuid

from common import ident, log, require, sql, successful_child, wait


NETWORK = "vc-module-close_default"
TOPIC = "vc_logistics"


def consumer_span(traces, trace_id, parent):
    for trace in traces:
        for span in trace["spans"]:
            if (span["traceID"] != trace_id or span["operationName"] != TOPIC
                    or trace["processes"][span["processID"]]["serviceName"] != "agent"):
                continue
            tags = {t["key"]: t["value"] for t in span["tags"]}
            if successful_child(span, trace_id, parent, tags):
                return dict(span_id=span["spanID"], trace_id=trace_id, parent_span_id=parent,
                            reference="CHILD_OF", service="agent", operation=TOPIC,
                            kind="consumer", start_us=span["startTime"], duration_us=span["duration"],
                            otel_status_code=tags.get("otel.status_code"), error=tags.get("error"))


def verify(args, uid, order, waybill, aid, conv, event, message):
    uid, aid, conv, event, message = map(int, (uid, aid, conv, event, message))
    order, waybill, run = map(ident, (order, waybill, args.run))
    owner = f"buyer:{uid}:0"
    key = f"agent-automation:{aid}:{event}"
    trace_id, parent = uuid.uuid4().hex, uuid.uuid4().hex[:16]
    replay_parent = f"00-{trace_id}-{parent}-01"
    log(args, "replay_scope", run=run, buyer_id=uid, owner=owner, order=order, waybill=waybill,
        automation=aid, conversation=conv, event_id=str(event), message_id=str(message),
        topic=TOPIC, tag="exception", key=str(event), fifo_group=order, network=NETWORK,
        image=args.image, replay_trace_parent=replay_parent, modified_envelope_fields=["trace_parent"])

    # 让 MySQL 仅替换投递副本的顶层追踪字段，HEX 避免 mysql --batch 转义载荷。
    rows = sql(args, f"""SELECT o.payload->>'$.trace_parent', SHA2(CAST(o.payload AS CHAR),256),
          HEX(CAST(JSON_SET(o.payload,'$.trace_parent','{replay_parent}') AS CHAR)),o.delivered_at
        FROM logistics_db.outbox o JOIN logistics_db.shipment s ON s.order_no=o.sharding_key
        JOIN logistics_db.tracking_event e ON e.shipment_id=s.id
        WHERE o.id={event} AND o.status=1 AND o.delivered_at IS NOT NULL AND o.deliver_at IS NULL
          AND o.topic=CAST('{TOPIC}' AS BINARY) AND o.tag=CAST('exception' AS BINARY)
          AND o.sharding_key=CAST('{order}' AS BINARY)
          AND s.carrier='sf' AND s.waybill_no='{waybill}' AND e.event_code='exception'
          AND e.description='{run}' AND UNIX_TIMESTAMP(e.event_time)*1000=o.payload->>'$.data.event_time_ms'
          AND EXISTS (SELECT 1 FROM order_db_0.shop_order_{uid % 64:02} b
                      WHERE b.order_no='{order}' AND b.buyer_id={uid})""")
    require(len(rows) == 1, "本轮买家订单、运单轨迹与已发布 outbox 未唯一匹配")
    original_parent, original_hash, encoded, delivered_at = rows[0]
    body = bytes.fromhex(encoded)
    envelope = json.loads(body)
    data = envelope["data"]
    require(envelope["event_id"] == str(event) and envelope["event_type"] == "logistics.exception"
            and envelope["producer"] == "logistics" and envelope["schema_version"] == 1
            and envelope["trace_parent"] == replay_parent and original_parent != replay_parent
            and data["order_no"] == order and data["waybill_no"] == waybill and data["carrier"] == "sf"
            and data["event_code"] == data["status"] == "exception", "物流异常信封身份与本轮不符")
    log(args, "replay_source", original_trace_parent=original_parent, delivered_at=delivered_at,
        event_time_ms=data["event_time_ms"], event_type=envelope["event_type"], outbox_status=1,
        outbox_sha256=original_hash, replay_sha256=hashlib.sha256(body).hexdigest())

    def snapshot(stage):
        # 一个 SELECT 取得一致读。业务消息集合也涵盖换 key 的重复通知。
        rows = sql(args, f"""SELECT JSON_OBJECT(
          'trigger_count',a.trigger_count,
          'task_triggers',(SELECT COUNT(*) FROM agent_db.automation_trigger WHERE automation_id={aid}),
          'event_triggers',(SELECT COUNT(*) FROM agent_db.automation_trigger WHERE event_id='{event}'),
          'owner_fired',(SELECT COUNT(*) FROM agent_db.automation_trigger WHERE owner_key='{owner}' AND outcome='fired'),
          'owner_notices',(SELECT COUNT(*) FROM agent_db.automation_trigger
                            WHERE owner_key='{owner}' AND outcome='fired' AND notified=1),
          'receipt',(SELECT COUNT(*) FROM agent_db.automation_trigger WHERE automation_id={aid}
                     AND event_id='{event}' AND owner_key='{owner}' AND subject='order:{order}'
                     AND outcome='fired' AND notified=1),
          'message_ids',(SELECT JSON_ARRAYAGG(CAST(id AS CHAR)) FROM notify_db.message
                         WHERE idempotency_key=CAST('{key}' AS BINARY)
                            OR (user_type='buyer' AND user_id={uid} AND type='assistant' AND link='/assistant/{conv}')),
          'message_receipt',(SELECT COUNT(*) FROM notify_db.message WHERE id={message} AND user_type='buyer'
                             AND user_id={uid} AND type='assistant' AND link='/assistant/{conv}'
                             AND idempotency_key=CAST('{key}' AS BINARY)),
          'buyer_messages',(SELECT COUNT(*) FROM notify_db.message WHERE user_type='buyer' AND user_id={uid} AND type='assistant'),
          'pending_event',(SELECT COUNT(*) FROM agent_db.automation_check WHERE event_id='{event}'),
          'task_checks',(SELECT JSON_ARRAYAGG(event_id) FROM agent_db.automation_check WHERE automation_id={aid}),
          'dead_letters',(SELECT COUNT(*) FROM agent_db.mq_dead_letter WHERE topic='{TOPIC}'
                          AND tag='exception' AND message_key='{event}'))
          FROM agent_db.agent_automation a JOIN agent_db.automation_watch w ON w.automation_id=a.id
          WHERE a.id={aid} AND a.owner_key='{owner}' AND a.principal->>'$.role'='buyer'
            AND a.principal->>'$.id'='{uid}' AND a.request_key='{run}' AND a.conversation_id={conv}
            AND a.kind='logistics_follow' AND a.status='active' AND a.rule_json->>'$.order_no'='{order}'
            AND w.key_type='order' AND w.key_id='{order}'""")
        require(len(rows) == 1, "本轮买家、会话、已启用的物流规则与订单监听未唯一匹配")
        state = json.loads(rows[0][0])
        state["task_checks"] = sorted(state["task_checks"] or [])
        log(args, stage, **state)
        return state

    before = snapshot("replay_before")
    require(before["trigger_count"] == before["task_triggers"] == before["event_triggers"] == 1
            and before["receipt"] == before["message_receipt"] == 1 and before["owner_notices"] >= 1
            and before["message_ids"] == [str(message)] and before["pending_event"] == before["dead_letters"] == 0,
            "重投基线缺少唯一成功回执或已有重复、待处理项或死信")

    binary = Path(args.replay_binary).resolve(strict=True)
    proc = subprocess.run(["docker", "run", "--rm", "-i", "--pull", "never", "--network", NETWORK,
                           "--mount", f"type=bind,src={binary},dst=/replay,readonly", "--entrypoint", "/replay",
                           "--", args.image, str(event), order], input=body, capture_output=True, timeout=args.timeout)
    log(args, "replay_publish", returncode=proc.returncode)
    require(proc.returncode == 0, "RocketMQ 重投进程失败")

    def observed():
        try:
            with urllib.request.urlopen(args.jaeger.rstrip("/") + "/api/traces/" + trace_id,
                                        timeout=min(5, args.timeout)) as response:
                return consumer_span(json.load(response)["data"], trace_id, parent)
        except urllib.error.HTTPError as exc:
            if exc.code != 404:
                raise
            return None

    proof = wait(observed, time.monotonic() + args.timeout, 0.5, "未观察到重投父跨度的 Agent 成功消费")
    log(args, "replay_consumer", **proof)
    require(snapshot("replay_after") == before, "重投后触发、通知、消息 ID、待处理项或死信有变化")
    log(args, "replay_result", event_id=str(event), message_id=str(message), consumer_span_id=proof["span_id"])
