import hashlib
import io
import json
import sqlite3
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import replay


def trace(trace_id, parent):
    return {"processes": {"p": {"serviceName": "agent"}}, "spans": [{
        "traceID": trace_id, "spanID": "123", "processID": "p", "operationName": "vc_logistics",
        "references": [{"refType": "CHILD_OF", "traceID": trace_id, "spanID": parent}],
        "tags": [{"key": "span.kind", "value": "consumer"}], "startTime": 100, "duration": 10,
    }]}


class ReplayTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.args = SimpleNamespace(run="AN1", timeout=0.1, out=Path(tmp.name), replay_binary=Path(__file__),
                                    image="acceptance", jaeger="http://offline")
        self.db = sqlite3.connect(":memory:")
        self.addCleanup(self.db.close)
        for name in ("agent_db", "logistics_db", "notify_db", "order_db_0"):
            self.db.execute(f"ATTACH ':memory:' AS {name}")
        self.db.create_function("SHA2", 2, lambda value, bits: hashlib.sha256(value.encode()).hexdigest())
        self.db.create_function("UNIX_TIMESTAMP", 1, lambda stamp: stamp)
        self.db.executescript("""
            CREATE TABLE logistics_db.outbox(id,topic,tag,sharding_key,payload,status,delivered_at,deliver_at);
            CREATE TABLE logistics_db.shipment(id,order_no,carrier,waybill_no);
            CREATE TABLE logistics_db.tracking_event(shipment_id,event_time,event_code,description);
            CREATE TABLE order_db_0.shop_order_07(order_no,buyer_id);
            CREATE TABLE agent_db.agent_automation(id,owner_key,principal,request_key,conversation_id,
                                                  kind,status,rule_json,trigger_count);
            CREATE TABLE agent_db.automation_watch(automation_id,key_type,key_id);
            CREATE TABLE agent_db.automation_trigger(automation_id,event_id,owner_key,subject,outcome,notified);
            CREATE TABLE agent_db.automation_check(automation_id,event_id);
            CREATE TABLE agent_db.mq_dead_letter(topic,tag,message_key);
            CREATE TABLE notify_db.message(id,user_type,user_id,type,link,idempotency_key);
            INSERT INTO shipment VALUES (10,'O1','sf','WB1');
            INSERT INTO tracking_event VALUES (10,42,'exception','AN1');
            INSERT INTO shop_order_07 VALUES ('O1',7);
            INSERT INTO agent_automation VALUES (1,'buyer:7:0','{"id":"7","role":"buyer"}','AN1',2,
                'logistics_follow','active','{"order_no":"O1"}',1);
            INSERT INTO automation_watch VALUES (1,'order','O1');
            INSERT INTO automation_trigger VALUES (1,'77','buyer:7:0','order:O1','fired',1);
            INSERT INTO automation_trigger VALUES (9,'66','buyer:7:0','order:old','fired',1);
            INSERT INTO automation_check VALUES (1,'scheduled:future');
            INSERT INTO message VALUES (8,'buyer',7,'assistant','/assistant/2','agent-automation:1:77');
        """)
        self.original = dict(event_id="77", producer="logistics", event_type="logistics.exception",
                             occurred_at="2026-11-21T01:02:03Z", schema_version=1,
                             trace_parent="00-" + "a"*32 + "-" + "b"*16 + "-01",
                             data=dict(order_no="O1", waybill_no="WB1", carrier="sf", event_code="exception",
                                       status="exception", event_time_ms=42000, extra=2**62+1))
        self.db.execute("INSERT INTO outbox VALUES (77,'vc_logistics','exception','O1',?,1,43,NULL)",
                        (json.dumps(self.original),))
        self.change_after_span = None
        self.trace_parent = None
        patch_sql = patch.object(replay, "sql", side_effect=self.sql)
        patch_sql.start()
        self.addCleanup(patch_sql.stop)
        publish = patch.object(replay.subprocess, "run", side_effect=self.publish)
        self.run_producer = publish.start()
        self.addCleanup(publish.stop)
        lookup = patch.object(replay.urllib.request, "urlopen", side_effect=self.lookup)
        self.urlopen = lookup.start()
        self.addCleanup(lookup.stop)

    def sql(self, _, query):
        self.assertTrue(query.lstrip().startswith("SELECT "))
        query = query.replace(" AS CHAR)", " AS TEXT)").replace(" AS BINARY)", " AS TEXT)")
        return self.db.execute(query.replace("JSON_ARRAYAGG", "json_group_array")).fetchall()

    def publish(self, command, *, input, **kwargs):
        self.assertEqual(command[command.index("--network")+1], "vc-module-close_default")
        self.assertIn("--rm", command)
        self.assertEqual(command[-3:], ["acceptance", "77", "O1"])
        copy = json.loads(input)
        self.trace_parent = copy.pop("trace_parent")
        self.assertRegex(self.trace_parent, r"^00-[0-9a-f]{32}-[0-9a-f]{16}-01$")
        self.assertNotEqual(self.trace_parent, self.original["trace_parent"])
        self.assertEqual(copy, {k: v for k, v in self.original.items() if k != "trace_parent"})
        return SimpleNamespace(returncode=0)

    def lookup(self, url, **kwargs):
        _, tid, parent, _ = self.trace_parent.split("-")
        self.assertEqual(url, "http://offline/api/traces/" + tid)
        if self.change_after_span:
            self.db.execute(self.change_after_span)
        return io.BytesIO(json.dumps({"data": [trace(tid, parent)]}).encode())

    def verify(self):
        replay.verify(self.args, 7, "O1", "WB1", "1", "2", "77", "8")

    def test_replay_tracks_delivery_and_both_snapshots(self):
        self.verify()
        self.run_producer.assert_called_once()
        stages = [json.loads(line) for line in (self.args.out / "events.jsonl").read_text().splitlines()]
        self.assertEqual([r["stage"] for r in stages], ["replay_scope", "replay_source", "replay_before",
                         "replay_publish", "replay_consumer", "replay_after", "replay_result"])
        self.assertEqual(stages[2]["message_ids"], ["8"])
        self.assertEqual(stages[5]["task_checks"], ["scheduled:future"])
        self.assertEqual(stages[5]["owner_notices"], 2)

    def test_wrong_source_owner_or_first_receipt_blocks_publication(self):
        for change in ("UPDATE outbox SET status=0", "UPDATE outbox SET sharding_key='o1'",
                       """UPDATE outbox SET payload=json_set(payload,'$.event_id','78')""",
                       "UPDATE tracking_event SET description='old'", "UPDATE tracking_event SET event_time=0",
                       "UPDATE shop_order_07 SET buyer_id=8", "UPDATE agent_automation SET owner_key='buyer:8:0'",
                       "UPDATE agent_automation SET status='paused'", "DELETE FROM automation_watch",
                       "UPDATE message SET user_id=8", "UPDATE automation_trigger SET notified=0"):
            with self.subTest(change=change):
                self.db.execute("SAVEPOINT invalid")
                self.db.execute(change)
                with self.assertRaises(RuntimeError):
                    self.verify()
                self.run_producer.assert_not_called()
                self.db.execute("ROLLBACK TO invalid")
                self.db.execute("RELEASE invalid")

    def test_second_consume_without_idempotency_fails(self):
        for change in ("UPDATE agent_automation SET trigger_count=2", "UPDATE message SET id=9",
                       "INSERT INTO message VALUES (9,'buyer',7,'assistant','/assistant/2','other')",
                       "INSERT INTO automation_check VALUES (1,'77')", "INSERT INTO automation_check VALUES (1,'other')",
                       "INSERT INTO automation_trigger VALUES (1,'other','buyer:7:0','other','skipped',1)",
                       "INSERT INTO automation_trigger VALUES (0,'77','buyer:7:0','other','fired',1)",
                       "INSERT INTO automation_trigger VALUES (0,'new','buyer:7:0','other','fired',0)",
                       "INSERT INTO mq_dead_letter VALUES ('vc_logistics','exception','77')"):
            with self.subTest(change=change):
                self.db.execute("SAVEPOINT duplicate")
                self.change_after_span = change
                with self.assertRaisesRegex(RuntimeError, "重投后"):
                    self.verify()
                self.db.execute("ROLLBACK TO duplicate")
                self.db.execute("RELEASE duplicate")

    def test_publish_failure_or_missing_second_span_fails(self):
        self.run_producer.side_effect = None
        self.run_producer.return_value = SimpleNamespace(returncode=1)
        with self.assertRaisesRegex(RuntimeError, "重投进程失败"):
            self.verify()
        self.urlopen.assert_not_called()
        self.run_producer.side_effect = self.publish
        self.urlopen.side_effect = replay.urllib.error.HTTPError("http://offline", 404, "missing", {}, None)
        with self.assertRaisesRegex(RuntimeError, "未观察到"):
            self.verify()

    def test_consumer_proof_requires_exact_successful_direct_child(self):
        for field, value in (("traceID", "original"), ("operationName", "vc_order"), ("service", "notify"),
                             ("refType", "FOLLOWS_FROM"), ("refTrace", "other"), ("refSpan", "first"),
                             ("span.kind", "producer"), ("otel.status_code", "ERROR"), ("error", True)):
            with self.subTest(field=field):
                tr = trace("replay", "parent")
                span = tr["spans"][0]
                if field == "service":
                    tr["processes"]["p"]["serviceName"] = value
                elif field in ("refType", "refTrace", "refSpan"):
                    span["references"][0][{"refType":"refType", "refTrace":"traceID", "refSpan":"spanID"}[field]] = value
                elif field in ("traceID", "operationName"):
                    span[field] = value
                else:
                    span["tags"].append(dict(key=field, value=value))
                self.assertIsNone(replay.consumer_span([tr], "replay", "parent"))


if __name__ == "__main__":
    unittest.main()
