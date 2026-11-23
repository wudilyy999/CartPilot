#!/usr/bin/env python3
import argparse
import pathlib
import subprocess
import os
import uuid

import notice
import orders
from common import lock_round, log


def main():
    p = argparse.ArgumentParser(description="vc-module-close 独立订单关单与买家物流提醒验收")
    p.add_argument("--out", required=True, type=pathlib.Path, help="尚不存在的证据目录")
    p.add_argument("--mysql", type=pathlib.Path, required=True, help="隔离验收栈的只读凭据 MySQL 包装脚本")
    p.add_argument("--timeout", type=float, default=300, help="输入结束后的追平或可见性观察秒数")
    sub = p.add_subparsers(dest="mode", required=True)
    order = sub.add_parser("orders", help="新建独立交易，同屏障正式 RPC 取消")
    order.add_argument("--binary", required=True, type=pathlib.Path, help="与现有验收镜像同架构的 Linux burst 二进制")
    order.add_argument("--marketing-mode", choices=("wait", "observe"), default="wait",
                       help="wait 同时要求营销投影到齐；observe 单列营销进度，助手、支付、库存、关单仍逐笔核验")
    order.add_argument("--image", default="voyacart-platform:round4-local")
    order.add_argument("-n", type=int, choices=range(1,1001), metavar="1..1000", default=1000)
    order.add_argument("--jaeger", default="http://127.0.0.1:19686")
    order.add_argument("--queue-poll", type=float, default=2, help="队列采样间隔秒")
    order.add_argument("--trace-timeout", type=float, default=90, help="独立的追踪导出复核窗口，秒")
    order.add_argument("--max-drain-s", type=float, help="最后一笔助手实际处理耗时上限，秒")
    sample = sub.add_parser("notice", help="新订单签名物流异常到买家站内信")
    sample.add_argument("--buyer-index", type=int,choices=range(1000), metavar="0..999", required=True)
    sample.add_argument("--buyer", default="http://127.0.0.1:18481")
    sample.add_argument("--merchant", default="http://127.0.0.1:18482")
    auth = sample.add_mutually_exclusive_group(required=True)
    auth.add_argument("--fixture", type=pathlib.Path, help="已准备新商家验证码的 fixture 根目录")
    auth.add_argument("--merchant-token-file", type=pathlib.Path, help="仅含已选店商家令牌的私有文件")
    sample.add_argument("--private-dir", type=pathlib.Path, help="Chrome 交接，使用工程和证据目录外新建的 0700 空目录")
    sample.add_argument("--ready-timeout", type=float, default=120, help="浏览器安装观察器后的就绪等待秒数")
    sample.add_argument("--poll-ms", type=float, default=200)
    sample.add_argument("--commit-clock", choices=("binlog","bracket"), default="bracket")
    sample.add_argument("--max-dom-ms",type=float,help="Chrome DOM 延迟上界门槛，毫秒")
    sample.add_argument("--max-latency-ms", type=float, help="用测量上界判定提醒延迟，毫秒")
    sample.add_argument("--replay-binary", type=pathlib.Path, help="增加同一物流事件重复投递验收，指定 Linux 回放客户端")
    sample.add_argument("--image", default="voyacart-platform:round4-local", help="回放客户端运行镜像")
    sample.add_argument("--jaeger", default="http://127.0.0.1:19686", help="验证重复投递的 Agent 消费跨度")
    recovery = sub.add_parser("recover-orders", help="只收尾指定证据目录中可核实的本轮订单")
    recovery.add_argument("--from-out", required=True, type=pathlib.Path)
    recovery.add_argument("--binary", required=True, type=pathlib.Path)
    recovery.add_argument("--image", default="voyacart-platform:round4-local")
    rule_recovery = sub.add_parser("recover-notice", help="复核样本归属并停用中断轮次的规则")
    rule_recovery.add_argument("--from-out", required=True, type=pathlib.Path)
    args = p.parse_args()
    for key in ("timeout","queue_poll","trace_timeout","ready_timeout","poll_ms","max_drain_s","max_latency_ms","max_dom_ms"):
        value = getattr(args,key,None)
        if value is not None and not 0 < value < float("inf"):
            p.error(f"{key} 必须是正的有限数值")
    args.mysql = args.mysql.resolve(strict=True)
    private = getattr(args, "private_dir", None)
    if getattr(args,"max_dom_ms",None) and not private:
        p.error("--max-dom-ms 需要 --private-dir")
    if private:
        private = private.resolve(strict=True)
        roots = (args.out.resolve(), pathlib.Path(__file__).resolve().parents[3])
        if (private.stat().st_uid != os.getuid() or private.stat().st_mode & 0o077
                or any(private.is_relative_to(root) or root.is_relative_to(private) for root in roots)
                or {"evidence","eval","verification"}.intersection(private.parts)
                or not private.is_dir() or any(private.iterdir())):
            p.error("--private-dir 须为独立、仅当前用户可读写的全新空目录")
        args.private_dir = private
    args.out.mkdir(mode=0o700, parents=True, exist_ok=False)
    args.run = "AN"+uuid.uuid4().hex
    control = {k:v for k,v in vars(args).items() if isinstance(v,(float,int,str))}
    log(args,"config",**control)
    try:
        if args.mode=="notice":
            with lock_round(args.out):
                notice.run(args)
        elif args.mode == "orders":
            orders.run(args)
        elif args.mode == "recover-notice":
            with lock_round(args.from_out):
                notice.recover(args)
        else:
            orders.recover(args)
    except (RuntimeError, OSError, ValueError, KeyError, IndexError, subprocess.SubprocessError) as exc:
        # 外部异常可能包含 HTTP URL、头部或命令；只保留内部阶段说明。
        reason = str(exc) if type(exc) is RuntimeError else type(exc).__name__
        log(args,"failed",reason=reason)
        p.exit(1,f"失败：{reason}。证据在 {args.out}\n")
    log(args,"passed")
    print(f"通过。证据在 {args.out}")


if __name__=="__main__":
    main()
