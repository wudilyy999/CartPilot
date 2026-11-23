import json
import subprocess
import tempfile
import threading
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import notice
import orders
from common import parse_progress


class QueueTests(unittest.TestCase):
    def test_all_queues_required_and_cutoff_is_fixed(self):
        rows = [f"vc_order broker-a {i} 200 150 50 0 N/A" for i in range(8)]
        cutoff = parse_progress("\n".join(rows))
        observed = {k: {"broker": 250, "consumer": 201} for k in cutoff}
        self.assertTrue(orders.gate(cutoff, observed))
        observed["broker-a/7"]["consumer"] = 199
        self.assertFalse(orders.gate(cutoff, observed))
        for invalid in (rows[1:], rows + rows[:1]):
            with self.assertRaises(RuntimeError):
                parse_progress("\n".join(invalid))

    def test_replay_of_one_trade_is_not_a_burst(self):
        rows = [dict(trade="T1", order="O"+str(i), key="K"+str(i), buyer=i, code="ok")
                for i in range(1000)]
        with self.assertRaisesRegex(RuntimeError, "trade"):
            orders.validate(rows, 1000)
        for i, row in enumerate(rows):
            row["trade"] = "T"+str(i)
        orders.validate(rows, 1000)

    def test_agent_span_requires_matching_successful_consumer(self):
        s = dict(traceID="a", operationName="vc_order", processID="p", startTime=123,
                 duration=5, references=[dict(refType="CHILD_OF", traceID="a", spanID="parent")], tags=[dict(key="span.kind",value="consumer")])
        tr = dict(spans=[s], processes={"p":{"serviceName":"agent"}})
        self.assertEqual(orders.trace_end(tr,"a","parent",100), 128)
        self.assertIsNone(orders.trace_end(tr,"b","parent",100))
        s["tags"].append({"key":"otel.status_code","value":"ERROR"})
        self.assertIsNone(orders.trace_end(tr,"a","parent",100))


class NoticeTests(unittest.TestCase):
    def test_poll_and_commit_uncertainty(self):
        self.assertEqual(notice.bounds(12_000,20_000,5_000,8_000),(4,15))
        self.assertEqual(notice.bounds(2_000,20_000,5_000,8_000),(0,15))
        with self.assertRaises(RuntimeError):
            notice.bounds(2,3,5,8)

    def test_binlog_selects_only_committed_tracking_transaction(self):
        text = ""
        for table, marker, commit, ts in [
                ("other","AN1","COMMIT",100),("tracking_event","AN2","COMMIT",200),
                ("tracking_event","AN1","COMMIT",300),("tracking_event","AN1","ROLLBACK",400)]:
            text += (f"# original_commit_timestamp={ts} (UTC)\n"
                     f"### INSERT INTO `logistics_db`.`{table}`\n### SET\n###   @4='{marker}' /* VARSTRING */\n"
                     f"{commit}/*!*/;\n")
        out = subprocess.check_output(["awk","-v","marker=AN1",notice.BINLOG_FILTER],text=True,input=text)
        self.assertEqual(out,"300\n")

    def test_private_handoff_contract(self):
        with tempfile.TemporaryDirectory() as tmp:
            args = SimpleNamespace(private_dir=Path(tmp)/"private",out=Path(tmp)/"evidence",
                                   ready_timeout=3,timeout=20,run="AN1",buyer="http://localhost")
            args.private_dir.mkdir()
            args.out.mkdir()
            session = dict(user={"id":"7"},access_token="dummy-access",refresh_token="dummy-refresh")
            def browser():
                manifest = args.private_dir/"browser-input.json"
                for _ in range(100):
                    if manifest.exists():
                        break
                    time.sleep(0.01)
                self.assertEqual(manifest.stat().st_mode & 0o777, 0o600)
                self.assertEqual(json.loads(manifest.read_text()),dict(order_no="O",timeout_s=23,session=session))
                (args.private_dir/"browser-ready").touch()
            from concurrent.futures import ThreadPoolExecutor
            with ThreadPoolExecutor(1) as pool:
                task = pool.submit(browser)
                notice.handoff(args,7,"O",session)
                task.result()
            self.assertFalse((args.private_dir/"browser-input.json").exists())
            self.assertNotIn("dummy",(args.out/"events.jsonl").read_text())

    def test_activation_receipt_loss_and_cleanup_failure_keep_both_causes(self):
        for cleanup_ok in (True, False):
            with self.subTest(cleanup_ok=cleanup_ok), tempfile.TemporaryDirectory() as tmp:
                args = SimpleNamespace(run="AN"+"1"*32, private_dir=None, out=Path(tmp))
                state = ["paused"]
                def buyer(path, expected, body, method):
                    self.assertEqual(path, "/agent/automations/11")
                    self.assertTrue((args.out/"rule-cleanup.json").is_file())
                    if body["status"] == "active":
                        state[0] = "active"
                        raise RuntimeError("启用回执丢失")
                    self.fail("回执未知时不能依赖另一次暂停请求")
                def sql(_, q):
                    for part in ("id=11", "buyer:9700001:0", args.run, "conversation_id=22", "order_no'='O1'"):
                        self.assertIn(part, q)
                    if "UPDATE" in q:
                        self.assertIn("SET status='completed'", q)
                        self.assertIn("status IN ('paused','active')", q)
                        if not cleanup_ok:
                            raise RuntimeError("终态写入失败")
                        state[0] = "completed"
                    return [[state[0]]]
                fixture = (buyer, 9700001, "O1", "WB", "11", "22", {})
                with patch.object(notice, "prepare", return_value=fixture), patch.object(notice, "sql", sql):
                    with self.assertRaisesRegex(RuntimeError,"启用回执丢失" if cleanup_ok else "终态写入失败"):
                        notice.run(args)
                evidence = (args.out/"events.jsonl").read_text()
                self.assertIn("启用回执丢失", evidence)
                self.assertEqual("rule_cleanup_verified" in evidence, cleanup_ok)
                self.assertEqual(state[0], "completed" if cleanup_ok else "active")

    def test_pause_receipt_loss_reads_back_terminal_state(self):
        plan = dict(request_key="AN"+"0"*32, buyer=9700000, automation="11", conversation="22", order="O1")
        with tempfile.TemporaryDirectory() as tmp:
            args = SimpleNamespace(out=Path(tmp))
            def buyer(*_):
                raise OSError("lost")
            with patch.object(notice, "sql", side_effect=[[["active"]], [["paused"]]]) as query:
                notice.pause_rule(args, plan, buyer)
            self.assertEqual(query.call_args_list[0], query.call_args_list[1])
            rows = [json.loads(line) for line in (args.out/"events.jsonl").read_text().splitlines()]
            self.assertEqual([r["stage"] for r in rows], ["rule_pause_receipt_failed", "rule_cleanup_verified"])
            self.assertEqual(rows[-1]["status"], "paused")

    def test_recovery_seals_initially_paused_rule(self):
        plan = dict(request_key="AN"+"0"*32,buyer=9700000,automation="11",conversation="22",order="O1")
        with tempfile.TemporaryDirectory() as tmp:
            args=SimpleNamespace(out=Path(tmp))
            with patch.object(notice,"sql",side_effect=[[["paused"]],[["completed"]]]) as db:
                notice.pause_rule(args,plan)
                update=db.call_args_list[-1].args[1]
                self.assertIn("SET status='completed'",update)
                self.assertIn("status IN ('paused','active')",update)
                self.assertIn(notice.rule_scope(plan),update)
            with patch.object(notice,"sql",side_effect=[[["paused"]],[["paused"]]]):
                with self.assertRaisesRegex(RuntimeError,"在途请求"):
                    notice.pause_rule(args,plan)

    def test_recovery_refuses_unowned_rule_before_update(self):
        plan = dict(request_key="AN"+"0"*32, buyer=9700000, automation="11", conversation="22", order="O1")
        with patch.object(notice, "sql", return_value=[]) as query:
            with self.assertRaisesRegex(RuntimeError, "归属"):
                notice.pause_rule(None, plan)
            self.assertEqual(query.call_count, 1)
            self.assertNotIn("UPDATE", query.call_args.args[1])

    def test_http_visibility_and_business_receipt_are_both_required(self):
        cases = ((True,True,"9",False), (True,False,None,False), (False,False,None,False),
                 (True,True,"8",False), (True,True,"9",True))
        for receipt,chrome,dom_id,late in cases:
            with self.subTest(receipt=receipt,chrome=chrome,dom_id=dom_id,late=late), tempfile.TemporaryDirectory() as tmp:
                args=SimpleNamespace(out=Path(tmp),run="AN",poll_ms=1,timeout=2,ready_timeout=3,replay_binary=None,commit_clock="bracket",
                                     max_latency_ms=None,private_dir=Path(tmp) if chrome else None,max_dom_ms=None)
                sent=threading.Event()
                monotonic = time.monotonic
                lag = [0]
                wall_clock = time.time_ns
                wall_lag_ns = [0]
                def inject(*_):
                    if late:
                        wall_lag_ns[0] = 3_000_000_000
                    if chrome:
                        (Path(tmp)/"browser-seen.json").write_text(json.dumps(dict(order_no="O",message_id=dom_id,seen_unix_ms=time.time_ns()//1_000_000)))
                    sent.set()
                    return time.monotonic_ns()//1000
                def buyer(path):
                    self.assertEqual(path,"/messages?type=assistant")
                    items=[dict(id="9",type="assistant",link="/assistant/2",body="订单 O 物流异常")]
                    return dict(items=items if sent.is_set() else [])
                def sql(_,q):
                    if "UNIX_TIMESTAMP(UTC" in q:
                        return [[str(time.time_ns()//1000)]]
                    if "tracking_event" in q:
                        return [["77","entry","tracking","outbox","0"]]
                    # notify 与 agent 的两种 utf8mb4 二进制排序规则在 MySQL 8.4 不能直接比较。
                    self.assertIn("m.idempotency_key=CAST('agent-automation:1:77' AS BINARY)",q)
                    for clause in ("t.automation_id=1","t.event_id='77'","t.outcome='fired'",
                                   "t.notified=1","t.subject='order:O'","m.user_type='buyer'",
                                   "m.user_id=7","m.type='assistant'","m.id=9"):
                        self.assertIn(clause,q)
                    # 数据库核验时人为越过 DOM 的两秒观察窗。
                    lag[0] = 3
                    return [["9"]] if receipt else []
                def check_once(fn,deadline,interval,reason):
                    if time.monotonic() >= deadline or not fn():
                        raise RuntimeError(reason)
                with patch.object(notice,"inject",inject),patch.object(notice,"sql",sql),patch.object(notice,"wait",check_once), \
                     patch.object(time,"monotonic",side_effect=lambda: monotonic()+lag[0]), \
                     patch.object(time,"time_ns",side_effect=lambda: wall_clock()+wall_lag_ns[0]):
                    if late:
                        with self.assertRaisesRegex(RuntimeError,"DOM 首现超过观察窗口"):
                            notice.measure(args,buyer,7,"O","WB","1","2")
                    elif chrome and dom_id != "9":
                        with self.assertRaisesRegex(RuntimeError,"消息 ID"):
                            notice.measure(args,buyer,7,"O","WB","1","2")
                    elif receipt:
                        notice.measure(args,buyer,7,"O","WB","1","2")
                        evidence=(args.out/"events.jsonl").read_text()
                        self.assertIn('"notice_result"',evidence)
                        self.assertEqual('"browser_result"' in evidence,chrome)
                        if chrome:
                            self.assertLess(evidence.index('"browser_result"'), evidence.index('"business_receipt_verified"'))
                    else:
                        with self.assertRaisesRegex(RuntimeError,"回执"):
                            notice.measure(args,buyer,7,"O","WB","1","2")


if __name__=="__main__":
    unittest.main()
