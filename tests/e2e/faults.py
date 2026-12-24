#!/usr/bin/env python3
"""故障注入：断网、满盘、采集网关停止、上游超时、服务重启。约七分钟。

断网与满盘使用周期 20 秒的直连设备缩短等待，判定规则与 60 秒设备相同。
网关停止使用经网关采集时允许的最短周期 40 秒，并在最不利的时刻停止。
会短暂暂停 zabbix-web 并重启 zabbix-server，只能在预发布环境运行。
"""
import json
import threading
import time

from stack import Report, admin, compose, sample, trapper, wait

T, G = 20, 40
r = Report()
run = time.strftime("%H%M%S")
names = {k: f"flt-{run}-{k}" for k in ("steady", "cut", "disk", "late")}
behind = ("steady", "late")  # 经网关采集
period = {k: G if k in behind else T for k in names}
phase = {"steady": 0, "cut": 0, "disk": 0, "late": G // 2}
ad = admin()

for k, i in names.items():
    made = compose("run", "--rm", "--no-deps", "-T", "provision", "device", "--id", i, "--name", i, "--group", "旧固件",
                   "--gateway", "gw-01" if k in behind else "", "--interval", str(period[k]), "--mount", "/data")
    json.loads(made.stdout)

live = dict.fromkeys(names, True)
values = {k: {} for k in names}
HEARTBEAT = {"host": "gw-01", "key": "lm.gw.heartbeat", "value": "1"}
gateway_up, stop, sent = True, threading.Event(), {}


def feed():
    """按各自周期上报。网关心跳每 15 秒一次，网关停止后它下面的设备也不再上报。"""
    beat, due = 0, {}
    while not stop.wait(0.5):
        now, batch = time.time(), []
        if gateway_up and now - beat >= 15:
            beat = now
            batch.append(HEARTBEAT)
        for key, i in names.items():
            slot = int((now - phase[key]) // period[key])
            if due.get(key) != slot and live[key] and (gateway_up or key not in behind):
                due[key] = slot
                batch += sample(i, **values[key])
                sent[key] = time.time()
        if batch:
            try:
                trapper(batch)
            except OSError:
                pass  # 服务重启期间丢弃，与“只保留最新一条”一致


threading.Thread(target=feed, daemon=True).start()
node = lambda key: ad.get(f"/nodes/{names[key]}")[1]
state = lambda key: node(key).get("state")
alerts = lambda key, active=True: [a for a in ad.get(f"/alerts?node={names[key]}")[1]["items"] if (a["resolvedAt"] is None) == active]

ok, took = wait(lambda: all(state(k) == "online" for k in names), 90)
r.check("四台设备上线", ok, f"{took} 秒")

# 断网与满盘互不影响，同时进行。
live["cut"] = False
values["disk"] = {"disk_pct": 97}
cut_at = sent["cut"]
ok, _ = wait(lambda: state("cut") == "delayed", 3 * T)
r.check("超过 2T 显示延迟", ok, f"最后上报后 {time.time() - cut_at:.0f} 秒")
ok, _ = wait(lambda: state("cut") == "offline", 3 * T)
r.check("超过 3T 显示失联", ok, f"最后上报后 {time.time() - cut_at:.0f} 秒")
last = node("cut")
r.check("失联后不更新上报时间", abs(cut_at - time.mktime(time.strptime(last["asOf"], "%Y-%m-%dT%H:%M:%SZ")) + time.timezone) < T + 2, last["asOf"])
ok, took = wait(lambda: len(alerts("cut")) == 1, 90)
r.check("失联只产生一条告警", ok, f"{took} 秒")
others = (state("steady"), len(alerts("steady")))
r.check("其他设备不受影响", others == ("online", 0), others)
ok, _ = wait(lambda: alerts("disk"), 60)
r.check("磁盘连续两次达到 95% 产生告警", ok)
values["disk"] = {"disk_pct": 92}
time.sleep(2.5 * T)
r.check("回落到 92% 时告警保持", bool(alerts("disk")))
values["disk"] = {"disk_pct": 80}
live["cut"] = True
back = time.time()
ok, took = wait(lambda: state("cut") == "online", 60)
r.check("恢复上报后两个周期内更新状态", ok and time.time() - back <= 2 * T + 10, f"{took} 秒（含最多 10 秒缓存）")
ok, took = wait(lambda: not alerts("cut") and alerts("cut", False), 90)
r.check("连续两次心跳后失联告警恢复", ok, f"{took} 秒")
ok, _ = wait(lambda: not alerts("disk"), 60)
r.check("连续两次低于 90% 后磁盘告警恢复", ok)
points = ad.get(f"/nodes/{names['cut']}/history?range=1h&metrics=cpuPct")[1]["series"][0]["points"]
r.check("断网期间曲线留空，不补造", any(p[1] is None for p in points), f"{len(points)} 个点")

# 采集网关停止：显示采集异常，不逐台产生失联告警。
own_gateway = bool(compose("ps", "-q", "--status", "running", "gateway").stdout.strip())
if own_gateway:
    compose("stop", "gateway")  # 部署栈自带的网关也会发送 gw-01 的心跳
# 最不利的时刻：设备即将上报，而网关刚发出最后一次心跳。
wait(lambda: time.time() - sent["late"] >= G - 2, 2 * G, 0.2)
gateway_up = False
trapper([HEARTBEAT])
halted = time.time()
ok, took = wait(lambda: all(state(k) == "source_error" for k in behind), 90)
r.check("网关停止后其设备显示采集异常", ok, f"{took} 秒")
r.check("直连设备不受影响", state("cut") == "online")
r.check("来源说明列出受影响网关", ad.get("/nodes")[1]["sourceHealth"]["affected"] != [])
raised = []
while time.time() - halted < 3 * G + 40:  # 覆盖全部设备的失联判定时刻
    raised += [k for k in behind if alerts(k)]
    time.sleep(3)
r.check("网关停止不产生批量失联告警", not raised, raised[:1] or "")
gateway_up = True
if own_gateway:
    compose("start", "gateway")
ok, took = wait(lambda: all(state(k) == "online" for k in names), 2 * G + 10)
r.check("网关恢复后设备恢复正常", ok, f"{took} 秒")

# 上游超时：保留旧值与时间戳。
before = node("steady")["asOf"]
compose("pause", "zabbix-web")
try:
    time.sleep(12)
    started = time.monotonic()
    code, body = ad.get("/nodes")
    held = {n["id"]: n for n in body.get("items", [])}.get(names["steady"])
    r.check("上游超时仍返回旧值并说明异常", code == 200 and held and held["cpuPct"] == 11.2 and held["asOf"] and body["sourceHealth"]["status"] != "ok",
            f"{time.monotonic() - started:.1f} 秒，{body.get('sourceHealth', body)}")
finally:
    compose("unpause", "zabbix-web")
ok, took = wait(lambda: ad.get("/nodes")[1].get("sourceHealth", {}).get("status") == "ok" and node("steady").get("asOf", "") > before, 90)
r.check("上游恢复后继续更新", ok, f"{took} 秒")

# 重启后历史仍可读取。
count = len(points)
compose("restart", "-t", "20", "zabbix-server")
ok, took = wait(lambda: state("steady") == "online" and node("steady")["asOf"] > time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - G - T)), 150)
r.check("重启采集服务后继续更新", ok, f"{took} 秒")
again = ad.get(f"/nodes/{names['cut']}/history?range=1h&metrics=cpuPct")[1]["series"][0]["points"]
r.check("重启后历史仍可读取", len(again) >= count, f"{len(again)} 个点")

stop.set()
for i in names.values():
    ad.post(f"/admin/devices/{i}/revoke", {"reason": "测试结束"})
r.finish()
