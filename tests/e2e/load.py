#!/usr/bin/env python3
"""压力验收：100 台模拟设备，20 个同时查看者。

用法：python3 tests/e2e/load.py [--minutes 30] [--devices 100] [--viewers 20]
查看者各自登录并保持独立连接，按页面的实际行为每 15 秒刷新列表，间或打开详情与曲线。
预热 2 分钟的样本不计入。需要以 root 在部署主机上运行，用于读取容器内存峰值。
"""
import argparse
import atexit
import json
import pathlib
import random
import subprocess
import threading
import time

from stack import Client, Report, admin, approve, sample, secret, trapper, wait

p = argparse.ArgumentParser()
p.add_argument("--minutes", type=float, default=30)
p.add_argument("--devices", type=int, default=100)
p.add_argument("--viewers", type=int, default=20)
args = p.parse_args()
WARMUP, REFRESH = 120, 15
rng = random.Random(1)
run = time.strftime("%H%M%S")
r = Report()
ad = admin()
groups = {g["name"]: g["id"] for g in ad.get("/session")[1]["groups"]}
ids = [f"load-{run}-{i:03d}" for i in range(args.devices)]
print("登记设备", flush=True)
for name, part in (("旧固件", ids[: args.devices * 6 // 10]), ("新固件", ids[args.devices * 6 // 10: args.devices * 9 // 10]), ("VPS", ids[args.devices * 9 // 10:])):
    approve(ad, part, lambda i: f"压测设备 {i[5:]}", groups[name], "" if name == "VPS" else "gw-01")

approved = time.time()
stop = threading.Event()
phase = {i: rng.random() * 60 for i in ids}
write_errors = []


@atexit.register
def cleanup():
    """中途停止时也撤销测试设备，避免影响其他验收。"""
    stop.set()
    for i in ids:
        ad.post(f"/admin/devices/{i}/revoke", {"reason": "测试结束"})


def feed():
    """每台设备 60 秒一次，发送时刻分散；网关心跳 15 秒一次。"""
    due = {i: time.time() + phase[i] for i in ids}
    beat = 0
    while not stop.wait(1):
        now, batch = time.time(), []
        if now >= beat:
            batch, beat = [{"host": "gw-01", "key": "lm.gw.heartbeat", "value": "1"}], now + 15
        for i in ids:
            if now >= due[i]:
                due[i] += 60
                batch += sample(i, cpu_pct=round(rng.uniform(2, 60), 1), mem_pct=round(rng.uniform(20, 80), 1),
                                net_rx=rng.randrange(10**4, 10**7), net_tx=rng.randrange(10**3, 10**6))
        if batch:
            try:
                reply = trapper(batch)
                if "failed: 0" not in reply["info"]:
                    write_errors.append((time.time(), reply["info"]))
            except OSError as e:
                write_errors.append((time.time(), str(e)))


threading.Thread(target=feed, daemon=True).start()

print("查看者登录（受登录限流约束，约需两分钟）", flush=True)
viewers = []
while len(viewers) < args.viewers:
    c = Client()
    code, _ = c.login("panel-admin", secret("panel_admin_password"))
    if code == 200:
        viewers.append(c)
    else:
        time.sleep(3)

samples, lock = [], threading.Lock()


def view(c):
    time.sleep(rng.random() * REFRESH)
    turn = rng.randrange(8)
    while not stop.is_set():
        paths = [("list", "/nodes?limit=100"), ("alerts", "/alerts?limit=50")]
        turn += 1
        if turn % 8 == 0:
            one = rng.choice(ids)
            span = rng.choice(["1h", "24h", "7d"])
            paths += [("node", f"/nodes/{one}"), ("history", f"/nodes/{one}/history?range={span}&metrics=cpuPct,memPct,rxBps,txBps")]
        for kind, path in paths:
            started = time.time()
            clock = time.perf_counter()
            try:
                code, body = c.get(path)
                ok = code == 200 and (kind != "list" or (len(body["items"]) >= args.devices and body["sourceHealth"]["status"] == "ok"))
                note = "" if ok else f"{code} {str(body)[:120]}"
            except Exception as e:  # 超时与断连都计为错误
                ok, note = False, repr(e)
            with lock:
                samples.append((started, kind, (time.perf_counter() - clock) * 1000, ok, note))
        stop.wait(REFRESH)


def memory(cid):
    """容器实际占用的字节数，不含可随时回收的文件缓存。兼容 cgroup v1 与 v2。"""
    root = pathlib.Path("/sys/fs/cgroup")
    for path, usage, cache in ((root / "memory/docker" / cid, "memory.usage_in_bytes", "total_inactive_file"),
                               (root / "docker" / cid, "memory.current", "inactive_file"),
                               (root / "system.slice" / f"docker-{cid}.scope", "memory.current", "inactive_file")):
        if (path / usage).exists():
            stat = dict(line.split() for line in (path / "memory.stat").read_text().splitlines())
            return int((path / usage).read_text()) - int(stat.get(cache, 0))
    raise SystemExit("找不到容器的内存统计，请在部署主机上以 root 运行")


boxes = dict(line.split() for line in subprocess.run(
    ["docker", "ps", "--no-trunc", "--filter", "label=com.docker.compose.project=litemon", "--format",
     '{{.Label "com.docker.compose.service"}} {{.ID}}'], capture_output=True, text=True, check=True).stdout.splitlines())
peak = dict.fromkeys(boxes, 0)
online_low = args.devices
print(f"开始 {time.strftime('%F %T')}，{args.viewers} 个查看者，{args.minutes:g} 分钟", flush=True)
begin = time.time()
threads = [threading.Thread(target=view, args=(c,), daemon=True) for c in viewers]
for t in threads:
    t.start()
end = begin + WARMUP + args.minutes * 60
while time.time() < end:
    time.sleep(min(5, max(0, end - time.time())))
    for service, cid in boxes.items():
        peak[service] = max(peak[service], memory(cid))
    if time.time() > begin + WARMUP:
        items = ad.get("/nodes?limit=100")[1]["items"]
        online_low = min(online_low, sum(n["state"] == "online" and n["id"].startswith(f"load-{run}") for n in items))
stop.set()
for t in threads:
    t.join()

measured = [s for s in samples if s[0] >= begin + WARMUP]
def stats(kind):
    values = sorted(s[2] for s in measured if s[1] == kind)
    at = lambda q: values[min(len(values) - 1, int(len(values) * q))]
    return {"count": len(values), "p50": round(at(.5), 1), "p95": round(at(.95), 1), "p99": round(at(.99), 1), "max": round(values[-1], 1)}


late_errors = [w for w in write_errors if w[0] >= begin + WARMUP]  # 刚审核的设备约 10 秒后才被采集服务接受
errors = [s for s in measured if not s[3]]
rate = len(errors) / len(measured) * 100
result = {"minutes": args.minutes, "devices": args.devices, "viewers": args.viewers,
          "latencyMs": {k: stats(k) for k in ("list", "alerts", "node", "history") if any(s[1] == k for s in measured)},
          "requests": len(measured), "errorPct": round(rate, 3), "writeErrors": len(late_errors), "writeErrorsBeforeWarmup": len(write_errors) - len(late_errors),
          "minOnline": online_low, "peakMemoryMiB": {k: round(v / 2**20, 1) for k, v in sorted(peak.items())}}
print(json.dumps(result, ensure_ascii=False, indent=2))
for s in errors[:5]:
    print("错误样本", s[1], s[4])
r.check("列表 P95 不超过 500 ms", result["latencyMs"]["list"]["p95"] <= 500)
r.check("错误率低于 0.5%", rate < 0.5)
r.check("预热后采样写入没有失败", not late_errors, late_errors[:2] or "")
r.check("预热前的写入失败只出现在审核后 15 秒内", all(w[0] < approved + 15 for w in write_errors), "")
r.check("预热后全部设备保持正常", online_low == args.devices, f"最低 {online_low}")
r.finish()
