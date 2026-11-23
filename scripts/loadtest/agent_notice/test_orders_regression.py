import copy
import io
import json
import os
import sqlite3
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

import orders


RUN = "AN" + "a" * 32
TRACE = "1" * 32
PARENT = "2" * 16


def once(check, deadline, interval, message):
    value = check()
    if not value:
        raise RuntimeError(message)
    return value


class OrdersRegression(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.out = Path(tmp.name)
        self.args = SimpleNamespace(run=RUN, n=2, out=self.out, timeout=3, trace_timeout=1,
                                    queue_poll=1, max_drain_s=None, jaeger="http://jaeger.invalid",
                                    binary=Path(__file__), image="test")
        self.intent = orders.intent_rows(RUN, 2)
        self.rows = [dict(r, trade=f"T{i}", order=f"O{i}", code="ok", start_us=i, end_us=10+i)
                     for i, r in enumerate(self.intent)]
        self.burst = dict(stage="input_end", start_us=100, end_us=111, rows=self.rows)

    def logs(self, stage):
        return [row for line in (self.args.out / "events.jsonl").read_text().splitlines()
                if (row := json.loads(line))["stage"] == stage]

    def test_input_exact_identities_last_end_and_overlap(self):
        burst = copy.deepcopy(self.burst)
        burst["rows"].reverse()
        self.assertEqual(orders.validate_input(burst, self.rows), 2)
        burst["rows"][0]["start_us"] = 10
        self.assertEqual(orders.validate_input(burst, self.rows), 1)
        for field, value in (("key", "K"), ("buyer", 99), ("trade", "T0"), ("order", "O0"),
                             ("start_us", 11), ("end_us", 12), ("code", "")):
            with self.subTest(field=field), self.assertRaises(RuntimeError):
                invalid = copy.deepcopy(burst)
                invalid["rows"][0][field] = value
                orders.validate_input(invalid, self.rows)
        for rows in (self.rows[:1], self.rows[:1] * 2, self.rows + self.rows[:1]):
            with self.assertRaises(RuntimeError):
                orders.validate_input(dict(burst, rows=rows), self.rows)

    def test_partial_trace_keeps_success_retry_and_missing_parent_evidence(self):
        ref = dict(refType="CHILD_OF", traceID=TRACE, spanID=PARENT)
        base = dict(traceID=TRACE, processID="p", spanID="3"*16, operationName="vc_order",
                    startTime=110, duration=10, tags=[dict(key="span.kind", value="consumer")],
                    references=[ref])
        spans = [dict(base, startTime=99),
                 dict(base, references=[dict(ref, refType="FOLLOWS_FROM")]),
                 dict(base, references=[dict(ref, traceID="0"*32)]),
                 dict(base, references=[dict(ref, spanID="4"*16)]),
                 dict(base, references=[]),
                 dict(base, tags=base["tags"] + [dict(key="otel.status_code", value="ERROR")]),
                 dict(base, tags=base["tags"] + [dict(key="error", value=True)]),
                 base]
        tr = dict(processes={"p": dict(serviceName="agent")}, spans=spans)
        events = [["T0", "77", "1", f"00-{TRACE}-{PARENT}-01"], ["T1", "78", "1", "00-bad-parent-01"]]
        with patch.object(orders, "events_for", return_value=events), patch.object(orders, "wait", once), \
             patch.object(orders.urllib.request, "urlopen", return_value=io.BytesIO(json.dumps({"data": [tr]}).encode())), \
             self.assertRaisesRegex(RuntimeError, "跨度"):
            orders.agent_times(self.args, self.rows, self.burst, time.monotonic()+1)
        result, = self.logs("agent_success_us")
        self.assertEqual(result["by_trade"], {"T0": 120})
        coverage, = self.logs("trace_coverage")
        self.assertEqual(coverage["issues"], {"T1": "invalid_trace_parent"})
        self.assertEqual([s["accepted"] for s in coverage["spans"]["T0"]], [False]*7 + [True])

    def test_gates_run_independently_and_failures_survive(self):
        rendezvous = threading.Barrier(4, timeout=2)

        def agent(*_):
            rendezvous.wait()
            return 0.01

        def fail(*_):
            rendezvous.wait()
            raise RuntimeError("门禁未齐")

        with patch.object(orders, "agent_times", agent), patch.object(orders, "queues", fail), \
             patch.object(orders, "business", fail), patch.object(orders, "marketing", fail), \
             patch.object(orders, "notices", return_value=(2, 0)) as notices, self.assertRaisesRegex(RuntimeError, "门禁"):
            now = time.monotonic()
            orders.measure(self.args, self.rows, {}, self.burst, now, now, 2)
        notices.assert_called_once()
        result, = self.logs("close_result")
        self.assertEqual(result["agent_drain_s"], .01)
        self.assertEqual(result["marketing_mode"], "wait")
        self.assertEqual(set(result["errors"]), {"business", "queues", "marketing"})

    def test_observe_uses_one_marketing_sample_and_keeps_first_rpc_and_peak_gates(self):
        self.args.marketing_mode = "observe"
        with patch.object(orders, "agent_times", return_value=0), patch.object(orders, "queues", return_value=0), \
             patch.object(orders, "business"), patch.object(orders, "notices", return_value=(2, 0)), patch.object(orders, "sql", return_value=[]):
            now = time.monotonic()
            orders.measure(self.args, self.rows, {}, self.burst, now, now, 2)
            with self.assertRaises(RuntimeError):
                orders.measure(self.args, self.rows, {}, self.burst, now, now, 1)
            self.rows[0]["code"] = "rpc_error"
            with self.assertRaises(RuntimeError):
                orders.measure(self.args, self.rows, {}, self.burst, now, now, 2)
        self.assertEqual(self.logs("marketing_projection")[0]["missing"], ["T0", "T1"])
        self.assertEqual(self.logs("close_result")[-1]["rpc_failures"], 1)

    def test_notice_matches_exact_event_including_message_without_trigger(self):
        db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.executescript("""
          ATTACH ':memory:' AS agent_db; ATTACH ':memory:' AS notify_db;
          CREATE TABLE agent_db.mq_dead_letter(consumer_group,topic,tag,message_key);
          CREATE TABLE agent_db.automation_trigger(event_id);
          CREATE TABLE agent_db.automation_check(event_id);
          CREATE TABLE notify_db.message(type,idempotency_key);
          INSERT INTO notify_db.message VALUES ('assistant','agent-automation:3:177');
          INSERT INTO agent_db.automation_trigger VALUES ('1');""")
        db.create_function("SUBSTRING_INDEX", 3, lambda key, delim, count: key.split(delim)[count])

        def query(_, q):
            return [r for stmt in q.split(";") for r in db.execute(stmt)]
        events = [["T0", "77", "1", ""], ["T1", "78", "1", ""]]
        with patch.object(orders, "events_for", return_value=events), patch.object(orders, "sql", query):
            orders.notices(self.args, self.rows)
            db.execute("INSERT INTO notify_db.message VALUES ('assistant','agent-automation:3:77')")
            with self.assertRaisesRegex(RuntimeError, "助手通知"):
                orders.notices(self.args, self.rows)
            self.assertEqual(self.logs("notice_check")[-1]["notices_actual"], 1)

    def test_closed_trade_needs_its_own_released_sku_and_matching_ledger(self):
        db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.executescript("""
          ATTACH ':memory:' AS inventory_db;
          CREATE TABLE inventory_db.stock_reservation(trade_no,sku_id,quantity,status);
          CREATE TABLE inventory_db.stock_ledger(biz_no,sku_id,biz_type,delta_available,delta_reserved,delta_sold);
          INSERT INTO inventory_db.stock_reservation VALUES ('T0','9601500',1,3),('T1','9601501',1,3);
          INSERT INTO inventory_db.stock_ledger VALUES ('T0','9601500','release',1,-1,0),
                                                       ('T1','9601501','release',1,0,0);""")
        with patch.object(orders, "sql", side_effect=lambda _, q: list(db.execute(q))):
            self.assertEqual(orders.released_trades(self.args, self.rows), {"T0"})
            db.execute("INSERT INTO inventory_db.stock_reservation VALUES ('T0','wrong',1,1)")
            self.assertFalse(orders.released_trades(self.args, self.rows))

    def test_marketing_wait_requires_event_receipt_and_closed_result(self):
        def empty(_, q):
            for clause in ("consumed_message", "m.consumer_group='cg_marketing'", "m.message_key=CAST(o.id",
                           "v.status='closed'", "o.tag='closed'", "'T0','T1'"):
                self.assertIn(clause, q)
            return []
        with patch.object(orders, "sql", empty), patch.object(orders, "wait", once):
            with self.assertRaisesRegex(RuntimeError, "营销"):
                orders.marketing(self.args, self.rows, "wait", time.monotonic()+1)
            orders.marketing(self.args, self.rows, "observe", time.monotonic()+1)
        self.assertEqual([log["mode"] for log in self.logs("marketing_projection")], ["wait", "observe"])

    def test_business_observation_distinguishes_first_reason_payment_and_stock(self):
        owned = [dict(r, status="closed", order_status="closed", first=i == 0) for i, r in enumerate(self.rows)]
        with patch.object(orders, "primary_orders", return_value=(owned, [])), \
             patch.object(orders, "sql", return_value=[["T1"]]), \
             patch.object(orders, "released_trades", return_value={"T0"}), patch.object(orders, "wait", once), \
             self.assertRaisesRegex(RuntimeError, "库存释放"):
            orders.business(self.args, self.rows, time.monotonic(), time.monotonic()+1)
        record, = self.logs("business_progress")
        self.assertEqual(record["missing_close"], ["T1"])
        self.assertEqual(record["missing_payment"], ["T0"])
        self.assertEqual(record["missing_release"], ["T1"])

    def test_primary_matches_pairs_and_rejects_multiple_shops_and_wrong_owner(self):
        def record(i, shop="920010", buyer=None):
            r = self.rows[i]
            return [str(r["buyer"]), r["key"], r["trade"], "pending_payment", r["order"],
                    str(r["buyer"] if buyer is None else buyer), shop, "pending_payment", "0"]

        def read(_, query):
            for r in self.rows:
                self.assertIn(f"({r['buyer']},'{r['key']}')", query)
            self.assertNotIn("o.shop_id=920010", query)
            return [["0", "0", "验收样例店"], record(0), record(1), record(1, shop="123")]
        with patch.object(orders, "sql", read):
            owned, rejected = orders.primary_orders(self.args, self.intent, RUN)
            self.assertEqual([r["trade"] for r in owned], ["T0"])
            self.assertEqual(len(rejected), 2)
        with patch.object(orders, "sql", return_value=[["0", "0", "验收样例店"], record(0, buyer=1), record(1, shop="2")]):
            owned, rejected = orders.primary_orders(self.args, self.intent, RUN)
            self.assertFalse(owned)
            self.assertEqual(len(rejected), 2)
        with patch.object(orders, "sql", return_value=[["1", "1", "验收样例店"]]), self.assertRaisesRegex(RuntimeError, "主库"):
            orders.primary_orders(self.args, self.intent, RUN)

    def test_partial_recovery_with_rejection_and_lost_receipt_is_idempotent(self):
        (self.out / orders.INTENT).write_text(json.dumps(dict(run=RUN, rows=self.intent)))
        prepared = [dict(self.rows[0], code="INVENTORY_INSUFFICIENT"), dict(self.rows[1], code="rpc_error")]
        (self.out / "events.jsonl").write_text(json.dumps(dict(stage="prepared", rows=prepared))+"\n")
        self.args.from_out = self.out
        self.args.run = "different-recovery-run"
        self.args.out = self.out / "recovery"
        self.args.out.mkdir()
        owned = [dict(self.rows[1], status="pending_payment", order_status="pending_payment", first=False)]

        def cancel(cmd, input, **kwargs):
            self.assertIn("-recover", cmd)
            self.assertIn(RUN, cmd)
            self.assertNotIn("-n", cmd)
            rows = json.loads(input)
            self.assertEqual([r["key"] for r in rows], [self.intent[1]["key"]])
            owned[0].update(status="closed", order_status="closed")
            return SimpleNamespace(stdout=json.dumps(dict(stage="cleanup_rpc", rows=[dict(rows[0], code="rpc_error")])))
        with patch.object(orders.subprocess, "check_output", return_value=""), \
             patch.object(orders, "primary_orders", side_effect=lambda *a: (copy.deepcopy(owned), [])), \
             patch.object(orders.subprocess, "run", side_effect=cancel) as rpc, \
             patch.object(orders, "released_trades", side_effect=[set(), set(), {"T1"}, {"T1"}]), \
             patch.object(orders.time, "sleep"):
            orders.recover(self.args)
            orders.recover(self.args)
        self.assertEqual(rpc.call_count, 1)
        self.assertEqual(self.logs("cleanup_complete")[-1]["attempted"], 0)
        self.assertEqual(self.logs("cleanup_readback")[-1]["absent_keys"], [self.intent[0]["key"]])
        self.assertTrue(any(r["missing_release"] == ["T1"] for r in self.logs("cleanup_readback")))
        self.assertFalse(self.logs("close_result"))

    def test_recovery_rejects_missing_previously_prepared_order_after_crash(self):
        (self.out / orders.INTENT).write_text(json.dumps(dict(run=RUN, rows=self.intent)))
        (self.out / "events.jsonl").write_bytes(
            json.dumps(dict(stage="prepared", rows=self.rows)).encode() + b'\n{"stage":')
        self.args.from_out = self.out
        self.args.out = self.out / "recovery"
        self.args.out.mkdir()
        with patch.object(orders, "wait_for_producer"), patch.object(orders, "primary_orders", return_value=([], [])), \
             patch.object(orders.subprocess, "run") as rpc, self.assertRaisesRegex(RuntimeError, "缺失"):
            orders.recover(self.args)
        rpc.assert_not_called()
        self.assertEqual(len(self.logs("cleanup_scope")[0]["lost"]), 2)

    def test_first_and_cleanup_failures_are_both_reported(self):
        with patch.object(orders, "primary_orders", return_value=([], [])), \
             patch.object(orders.subprocess, "Popen", side_effect=OSError("process")), \
             patch.object(orders, "wait_for_producer"), \
             patch.object(orders, "cleanup_orders", side_effect=RuntimeError("读回失败")), \
             self.assertRaisesRegex(RuntimeError, "OSError.*读回失败"):
            orders.run(self.args)
        self.assertTrue(self.logs("first_run_failed"))
        self.assertTrue(self.logs("cleanup_failed"))

    def test_corrupt_manifest_and_active_round_are_rejected_before_rpc(self):
        self.args.from_out = self.out
        self.args.out = self.out / "recovery"
        self.args.out.mkdir()
        self.intent[0]["buyer"] += 8
        (self.out / orders.INTENT).write_text(json.dumps(dict(run=RUN, rows=self.intent)))
        with patch.object(orders, "cleanup_orders") as cleanup:
            with self.assertRaisesRegex(RuntimeError, "清单"):
                orders.recover(self.args)
            with orders.lock_round(self.out), self.assertRaises(BlockingIOError):
                orders.recover(self.args)
            cleanup.assert_not_called()

    def test_cancel_process_failure_reads_back_and_does_not_cancel_paid_order(self):
        owned = [dict(self.rows[0], status="pending_payment", order_status="pending_payment"),
                 dict(self.rows[1], status="paid", order_status="paid")]
        with patch.object(orders, "primary_orders", return_value=(owned, [])) as readback, \
             patch.object(orders.subprocess, "run", side_effect=subprocess.CalledProcessError(1, "burst")) as rpc, \
             patch.object(orders.time, "sleep"), self.assertRaisesRegex(RuntimeError, "未关闭"):
            orders.cleanup_orders(self.args, RUN, self.intent)
        self.assertGreaterEqual(readback.call_count, 2)
        self.assertEqual([r["trade"] for r in json.loads(rpc.call_args.kwargs["input"])], ["T0"])
        self.assertEqual(self.logs("cleanup_rpc_failed")[0]["reason"], "CalledProcessError")

    def test_interrupt_before_and_after_barrier_leaves_manifest_and_runs_cleanup(self):
        for stage in ("preparing", "at_barrier", "after_start"):
            with self.subTest(stage=stage):
                self.args.out = self.out / stage
                self.args.out.mkdir()
                proc = MagicMock()
                proc.__enter__.return_value = proc
                proc.returncode = 0
                rows = copy.deepcopy(self.rows)
                if stage == "at_barrier":
                    rows[1]["code"] = "rpc_error"
                replies = [RuntimeError("无建单回执") if stage == "preparing" else dict(stage="prepared", rows=rows),
                           RuntimeError("无关单回执")]
                owned = [dict(r, status="pending_payment", order_status="pending_payment") for r in rows]

                def launch(*args, **kwargs):
                    saved = json.loads((self.args.out / orders.INTENT).read_text())
                    self.assertEqual(saved, dict(run=RUN, rows=self.intent))
                    return proc
                with patch.object(orders, "wait_for_producer"), patch.object(orders.subprocess, "Popen", launch), \
                     patch.object(orders, "read_stage", side_effect=replies), \
                     patch.object(orders, "primary_orders", side_effect=[([], []), (owned, [])]), \
                     patch.object(orders, "sql", return_value=[["2"]]), patch.object(orders, "progress", return_value={}), \
                     patch.object(orders, "cleanup_orders") as cleanup, self.assertRaises((RuntimeError, ValueError)):
                    orders.run(self.args)
                self.assertEqual(proc.stdin.write.called, stage == "after_start")
                self.assertEqual(cleanup.call_args.args[2], self.intent)
                self.assertEqual(len(self.logs("first_run_failed")), 1)
                self.assertFalse(self.logs("close_result"))

    def test_unknown_first_empty_then_committed_is_cancelled_and_verified(self):
        row = self.rows[0]
        pending = dict(row, status="pending_payment", order_status="pending_payment")
        closed = dict(row, status="closed", order_status="closed")
        with patch.object(orders, "primary_orders", side_effect=[([], []), ([pending], []), ([closed], [])]), \
             patch.object(orders, "released_trades", side_effect=[set(), {"T0"}]), \
             patch.object(orders.time, "sleep"), patch.object(orders.subprocess, "run",
                 return_value=SimpleNamespace(stdout=json.dumps(dict(stage="cleanup_rpc", rows=[row])))) as rpc:
            orders.cleanup_orders(self.args, RUN, self.intent[:1])
        self.assertEqual(self.logs("cleanup_readback")[0]["absent_keys"], [row["key"]])
        self.assertEqual([r["key"] for r in json.loads(rpc.call_args.kwargs["input"])], [row["key"]])
        self.assertGreater(rpc.call_args.kwargs["timeout"], 0)
        self.assertEqual(self.logs("cleanup_complete")[0]["found"], 1)

    def test_still_absent_unknown_key_survives_repeated_recovery(self):
        self.args.timeout = 0.04
        (self.out / orders.INTENT).write_text(json.dumps(dict(run=RUN, rows=self.intent)))
        prepared = [dict(self.rows[0], code="PRICE_CHANGED"), dict(self.rows[1], code="OUTCOME_UNKNOWN")]
        (self.out / "events.jsonl").write_text(json.dumps(dict(stage="prepared", rows=prepared))+"\n")
        self.args.from_out = self.out
        for attempt in ("first", "second"):
            self.args.out = self.out / attempt
            self.args.out.mkdir()
            with patch.object(orders, "wait_for_producer"), patch.object(orders, "primary_orders",
                      return_value=([], [])) as reads, patch.object(orders.subprocess, "run") as rpc, \
                 self.assertRaisesRegex(RuntimeError, "建单结果未知"):
                orders.recover(self.args)
            rpc.assert_not_called()
            self.assertGreaterEqual(reads.call_count, 2)
            marker = json.loads((self.args.out/"orders-recovery-pending.json").read_text())
            self.assertEqual(marker["keys"], [self.rows[1]["key"]])
            self.assertEqual(marker["from_out"], str(self.out.resolve()))
            self.assertFalse(self.logs("cleanup_complete"))

    def test_unstarted_producer_is_proven_unsent_in_later_recovery(self):
        with patch.object(orders, "primary_orders", return_value=([], [])), \
             patch.object(orders.subprocess, "Popen", side_effect=FileNotFoundError), \
             patch.object(orders, "wait_for_producer") as inspect, self.assertRaises(FileNotFoundError):
            orders.run(self.args)
        self.args.from_out = self.out
        self.args.out = self.out / "recover"
        self.args.out.mkdir()
        with patch.object(orders, "primary_orders", return_value=([], [])), patch.object(orders, "wait_for_producer") as again:
            orders.recover(self.args)
        inspect.assert_not_called()
        again.assert_not_called()
        self.assertEqual(self.logs("submission_outcomes")[0]["not_sent"], [r["key"] for r in self.intent])
        self.assertEqual(self.logs("cleanup_complete")[0]["found"], 0)

    def test_full_thousand_row_reply_over_pipe_capacity(self):
        rows = [dict(row, trade=f"T{i}", order=f"O{i}", code="ok")
                for i, row in enumerate(orders.intent_rows(RUN, 1000))]
        payload = json.dumps(dict(stage="prepared", rows=rows))
        self.assertGreater(len(payload), 65536)
        path = self.out / "prepared"
        path.write_text(payload + "\n")
        with subprocess.Popen([sys.executable, "-c",
                "import sys; from pathlib import Path; sys.stdout.buffer.write(Path(sys.argv[1]).read_bytes())",
                str(path)], stdout=subprocess.PIPE) as proc:
            self.assertEqual(orders.read_stage(proc, "prepared", 3)["rows"], rows)
            self.assertEqual(proc.wait(timeout=3), 0)

    def test_hung_driver_stages_reap_local_client_and_leave_container_recovery(self):
        prepared = json.dumps(dict(stage="prepared", rows=self.rows))
        burst = json.dumps(self.burst)
        bodies = {
            "prepared": "print('partial', end='', flush=True)",
            "input_end": f"print({prepared!r}, flush=True); input(); print('{{', end='', flush=True)",
            "退出": f"print({prepared!r}, flush=True); input(); print({burst!r}, flush=True)",
        }
        self.args.timeout = .25
        owned = [dict(r, status="pending_payment", order_status="pending_payment") for r in self.rows]
        for i, (stage, body) in enumerate(bodies.items()):
            with self.subTest(stage=stage):
                self.args.out = self.out / str(i)
                self.args.out.mkdir()
                cmd = [sys.executable, "-c",
                       "import os,sys,time; from pathlib import Path; Path(sys.argv[1]).write_text(str(os.getpid())); "
                       + body + "; time.sleep(15)", str(self.args.out/"pid")]
                start = time.monotonic()
                with patch.object(orders, "command", return_value=cmd), \
                     patch.object(orders, "primary_orders", side_effect=[([], []), (owned, [])]), \
                     patch.object(orders, "sql", return_value=[["2"]]), patch.object(orders, "progress", return_value={}), \
                     patch.object(orders.subprocess, "check_output", return_value="still-active") as inspect, \
                     patch.object(orders, "cleanup_orders") as cleanup, self.assertRaisesRegex(RuntimeError, stage):
                    orders.run(self.args)
                self.assertLess(time.monotonic()-start, 3)
                cleanup.assert_not_called()
                name = orders.container_name(RUN)
                self.assertIn(name, " ".join(inspect.call_args.args[0]))
                marker = json.loads((self.args.out/"orders-recovery-pending.json").read_text())
                self.assertIn(name, marker["possible_containers"])
                self.assertEqual(marker["keys"], [r["key"] for r in self.intent])
                with self.assertRaises(ProcessLookupError):
                    os.kill(int((self.args.out/"pid").read_text()), 0)
                self.assertFalse(self.logs("cleanup_complete"))

    def test_hung_compensation_keeps_run_and_keys_for_recovery(self):
        self.args.timeout = .15
        pending = [dict(self.rows[0], status="pending_payment", order_status="pending_payment")]
        cmd = [sys.executable, "-c", "import time; time.sleep(15)"]
        with patch.object(orders, "command", return_value=cmd), \
             patch.object(orders, "primary_orders", return_value=(pending, [])) as reads, \
             self.assertRaisesRegex(RuntimeError, "补偿进程超时"):
            start = time.monotonic()
            orders.cleanup_orders(self.args, RUN, self.intent[:1])
        self.assertLess(time.monotonic()-start, 3)
        self.assertEqual(reads.call_count, 2)
        marker = json.loads((self.out/"orders-recovery-pending.json").read_text())
        self.assertEqual(marker["possible_containers"], [orders.container_name(RUN, cleanup=True)])
        self.assertEqual(marker["source_run"], RUN)
        self.assertFalse(self.logs("cleanup_complete"))


if __name__ == "__main__":
    unittest.main()
