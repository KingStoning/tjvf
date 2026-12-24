#!/usr/bin/env python3
"""更新中心验收：面板 → 模拟更新平台 → 设备。需要 root、Docker 与 Go，约 4 分钟。

更新平台是模拟的，只能证明面板的流程正确，不能推断真实平台。大部分设备由脚本代为上报；
其中一台是容器中真实运行的旧版采集器，脚本扮演设备侧的更新组件，把程序换成新版本，用来核对设备编号与数据是否连续。
"""
import argparse
import csv
import http.client
import io
import json
import pathlib
import re
import shutil
import subprocess
import tempfile
import threading
import time

from stack import DEPLOY, PANEL, ROOT, TLS, Client, Report, admin, approve, compose, sample, secret, super_token, trapper, wait, zabbix

p = argparse.ArgumentParser()
p.add_argument("--old-version", default="1.1.0", help="旧设备上采集器的版本")
p.add_argument("--new-version", default="1.2.0")
args = p.parse_args()
r = Report()
RUN = time.strftime("%H%M%S")
TOKEN, APPROVER, PASSWORD = "demo-updater-token", f"approver-{RUN}", "Approver-Pass-2026"
PLATFORM, REAL = "litemon-updates", f"up-{RUN}-real"
ten = [f"up-{RUN}-{i:02d}" for i in range(1, 11)]
late, gone, lost, back, behind, idle = (f"up-{RUN}-{x}" for x in ("late", "gone", "lost", "back", "behind", "idle"))
simulated = [*ten, late, gone, lost, back, behind, idle]
RELEASE, OTHER = f"collector-{args.new_version}-armv5te-soft", f"collector-{args.new_version}-4.1.0"
PROFILE = {"cpu": "ARMv5TE", "bits": 32, "endian": "little", "floatAbi": "soft", "kernel": "2.6.39", "busybox": "1.18.5", "firmware": "DEMO-1.0"}
work = pathlib.Path(tempfile.mkdtemp(prefix="updates-"))
config, credentials = DEPLOY / "config", DEPLOY / "secrets/operations"
saved = {}


def sh(*cmd, check=True, **kw):
    out = subprocess.run(cmd, text=True, capture_output=True, **kw)
    if check and out.returncode:
        raise SystemExit(f"{cmd[:5]}：{out.stderr[-600:]}")
    return out.stdout.strip()


def write(path, text):
    if path not in saved:
        saved[path] = path.read_text() if path.exists() else None
    path.write_text(text)
    path.chmod(0o644)


# ---- 模拟平台 ----
def control(**change):
    """调整平台的行为，返回平台看到的任务与各设备实际执行的次数。"""
    return json.loads(sh("docker", "exec", PLATFORM, "wget", "-qO-", "--post-data", json.dumps(change), "http://127.0.0.1:8444/"))


def start_platform():
    ssl = ["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "2"]
    sh(*ssl, "-subj", "/CN=litemon-test-ca", "-keyout", "ca.key", "-out", "ca.pem", cwd=work)
    sh(*ssl, "-subj", "/CN=updates.test", "-addext", "subjectAltName=DNS:updates.test", "-addext", "basicConstraints=critical,CA:FALSE", "-CA", "ca.pem", "-CAkey", "ca.key",
       "-keyout", "tls.key", "-out", "tls.pem", cwd=work)
    (work / "tls.key").chmod(0o644)
    sh("go", "build", "-o", str(work / "simulator"), "./internal/updater/updatertest/simulator", cwd=ROOT / "adapter", env={**__import__("os").environ, "CGO_ENABLED": "0"})
    sh("docker", "rm", "-f", PLATFORM, check=False)
    sh("docker", "run", "-d", "--name", PLATFORM, "--network", "litemon_integrations", "--network-alias", "updates.test", "-v", f"{work}:/w:ro", "alpine:3.25.1",
       "/w/simulator", "-cert", "/w/tls.pem", "-key", "/w/tls.key")
    assert wait(lambda: subprocess.run(["docker", "exec", PLATFORM, "wget", "-qO-", "http://127.0.0.1:8444/"], capture_output=True).returncode == 0, 20)[0], "模拟平台没有启动"
    managed = lambda i, **more: {"nodeId": i, "component": "litemon-collector", "version": args.old_version, "online": True, "freeBytes": 50 << 20, "power": "ok", "rollback": True, "profile": PROFILE, **more}
    release = lambda i: {"id": i, "component": "litemon-collector", "version": args.new_version, "sha256": "a" * 64, "signature": "valid", "requiredBytes": 1 << 20}
    # ten[8]、ten[9] 没有登记：平台不管理它们。
    control(queueSec=2, runSec=5, releases=[release(RELEASE), release(OTHER)], devices=[managed(i, online=i not in ten[6:8]) for i in [*ten[:8], late, gone, lost, back, behind, idle, REAL]],
            behavior={ten[4]: "fail", ten[5]: "unknown_version", gone: "goes_offline", back: "rollback", REAL: "external"})


def configure(enabled=True):
    now = json.loads((config / "operations.json").read_text()) if (config / "operations.json").exists() else {}
    grant = lambda i, user, action: {"id": f"{i}-{RUN}", "user": user, "actions": [action], "groups": ["旧固件"], "expiresAt": "2099-01-01T00:00:00Z"}
    write(config / "operations.json", json.dumps({**now, "updates": {"enabled": enabled, "api": "https://updates.test:8443", "ca": "updater-ca.pem"},
                                                  "grants": [grant("CHG", "panel-admin", "request"), grant("APR", APPROVER, "approve")]}))


def releases():
    evidence = lambda **more: [{"level": "device", "source": f"DEMO-{RUN}", "profile": {**PROFILE, **more}}]
    release = lambda i, note, verified: {"id": i, "component": "litemon-collector", "version": args.new_version, "sha256": "a" * 64, "note": note, "verified": verified}
    write(config / "releases.json", json.dumps({"releases": [release(RELEASE, "演示：2.6.39", evidence()), release(OTHER, "演示：4.1.0", evidence(kernel="4.1.0"))]}))


# ---- 真实运行的旧版采集器 ----
def binary(version):
    box = sh("docker", "create", f"litemon/edge:{version}")
    sh("docker", "cp", f"{box}:/usr/share/nginx/collector/x86_64/litemon-collector", str(work / f"collector-{version}"))
    sh("docker", "rm", box)


def start_real():
    for v in (args.old_version, args.new_version):
        binary(v)
    made = json.loads(sh("docker", "compose", "run", "--rm", "--no-deps", "-T", "provision", "device", "--id", REAL, "--name", f"真实采集器 {RUN}", "--group", "旧固件", "--gateway", "gw-01", "--interval", "40", cwd=DEPLOY))
    registry = DEPLOY / "secrets/registry/registry.json"
    data = json.loads(registry.read_text())
    data["devices"].append(made["registry"])
    write(registry, json.dumps(data))
    networks = json.loads(sh("docker", "inspect", "-f", "{{json .NetworkSettings.Networks}}", sh("docker", "compose", "ps", "-q", "gateway", cwd=DEPLOY)))
    (work / "litemon.conf").write_text(re.sub("gateway=.*", f"gateway={networks['litemon_collect']['IPAddress']}:8460", made["config"]))
    sh("docker", "rm", "-f", REAL, check=False)
    sh("docker", "run", "-d", "--name", REAL, "--network", "litemon_collect", "-v", f"{work}:/w:ro", "alpine:3.25.1", "sh", "-c",
       f"cp /w/collector-{args.old_version} /c; cp /w/litemon.conf /etc/; chmod 755 /c; chmod 600 /etc/litemon.conf; while :; do /c -c /etc/litemon.conf; sleep 1; done")


def replace_real():
    """设备侧的更新组件：平台开始执行后替换程序并重启采集器，然后报告实际版本。"""
    key = lambda: next((k for k, j in control()["jobs"].items() if j["Request"]["nodeId"] == REAL and j["state"] == "running"), None)
    found, _ = wait(key, 90, 1)
    sh("docker", "exec", REAL, "sh", "-c", f"cp /w/collector-{args.new_version} /c.new && chmod 755 /c.new && mv /c.new /c && pkill -x c")
    actual = sh("docker", "exec", REAL, "/c", "-V", check=False).split()
    control(finish=[{"key": found, "version": args.new_version}])
    return actual


# ---- 代为上报 ----
silent, stop = set(ten[6:8]), threading.Event()


def feed():
    while not stop.is_set():
        try:
            trapper([v for i in simulated if i not in silent for v in sample(i)])
        except OSError:
            pass
        stop.wait(8)


def main():
    started = time.monotonic()
    credentials.mkdir(exist_ok=True)
    start_platform()
    write(config / "updater-ca.pem", (work / "ca.pem").read_text())
    write(credentials / "updater", TOKEN + "\n")
    releases()
    configure()
    ad = admin()
    group = next(g["id"] for g in ad.get("/session")[1]["groups"] if g["name"] == "旧固件")
    approve(ad, simulated, lambda i: f"演示 {i[3:]}", group, "gw-01", True)
    start_real()
    compose("run", "--rm", "--no-deps", "-T", "provision", "admin", "--name", APPROVER, input=PASSWORD.encode())
    ap = Client()
    r.check("审批人使用独立的管理员账号", ap.login(APPROVER, PASSWORD)[0] == 200)
    trapper([v for i in ten[6:8] for v in sample(i, clock=int(time.time()) - 3600)])
    threading.Thread(target=feed, daemon=True).start()
    table = lambda c=ad: {d["id"]: d for d in c.get("/operations/devices")[1]["items"]}
    ready = lambda: all(table()[i]["update"]["state"] == "ready" for i in [*ten[:6], late, gone, lost, back, behind, idle, REAL])
    ok, took = wait(ready, 150, 3)
    r.check("受管且条件齐全的设备显示可以升级", ok, f"{took} 秒" if ok else {i: d["update"] for i, d in table().items() if i in simulated})
    state = lambda i: (table()[i]["update"]["state"], [x["code"] for x in table()[i]["update"]["reasons"]])
    r.check("没有受管的显示需首次迁移，离线的显示阻塞", state(ten[8]) == ("needs_migration", ["no_updater"]) and state(ten[6])[0] == "blocked" and "offline" in state(ten[6])[1], [state(ten[8]), state(ten[6])])

    def preview(ids, release=RELEASE, **more):
        code, body = ad.post("/operations/preflight", {"releaseId": release, "deviceIds": ids, "batchSize": 10, **more})
        assert code == 200, body
        return body

    def request(ids, **more):
        seen = preview(ids, **more)
        code, body = ad.post("/operations/upgrades", {"releaseId": RELEASE, "deviceIds": ids, "reason": "修复上报问题", **{k: seen[k] for k in ("startsAt", "endsAt", "batchSize", "digest")}})
        assert code in (200, 201), body
        return body

    allow = lambda t, wave=1, client=ap: client.post(f"/operations/tasks/{t['id']}/approve", {"digest": t["digest"], "wave": wave})
    items = lambda t: {i["device_id"]: i for i in ad.get(f"/operations/tasks/{t['id']}")[1]["items"]}
    status = lambda t, i: f"{items(t)[i]['status']}/{items(t)[i]['error_code']}"
    executed = lambda i: control()["executed"].get(i, 0)
    soon = lambda seconds: {"startsAt": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + seconds - 660)), "endsAt": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + seconds))}

    wrong = preview([ten[0]], OTHER)["items"][0]
    r.check("2.6.39 的设备不能选用只在 4.1.0 上验证的版本", wrong["error_code"] == "not_verified_here", wrong["error_message"])

    # 应答丢失：平台已经受理，面板没有收到应答。
    lost_task = request([lost])
    control(mute=1)
    allow(lost_task)
    unknown, _ = wait(lambda: status(lost_task, lost) == "verifying/submit_unknown", 15, 0.3)
    r.check("提交时应答丢失，先标为待核验", unknown)

    # 同时进行的各项任务。
    big = request(ten)
    r.check("申请覆盖全部 10 台，逐台说明不能升级的原因", big["total"] == 10 and big["summary"] == {"awaiting_approval": 6, "blocked": 2, "needs_migration": 2}, big["summary"])
    r.check("申请人不能审批自己的申请", allow(big, 1, ad)[0] == 403)
    r.check("没有审批时平台收不到任务", not any(j["Request"]["nodeId"] in ten for j in control()["jobs"].values()))
    r.check("摘要不符时拒绝审批", ap.post(f"/operations/tasks/{big['id']}/approve", {"digest": "0" * 64, "wave": 1})[0] == 409)
    again = request(ten)
    r.check("重复提交返回同一个任务", again["id"] == big["id"] and again["repeated"])
    real, late_task, gone_task, roll = request([REAL]), request([late], **soon(25)), request([gone], **soon(60)), request([back, behind])
    for t, wave in ((big, 1), (big, 2), (real, 1), (gone_task, 1), (roll, 1), (roll, 2)):
        code, body = allow(t, wave)
        assert code == 200, body
    r.check("分批审批后开始执行", wait(lambda: status(real, REAL).startswith("running"), 40, 1)[0])
    compose("restart", "-t", "5", "operations")  # 执行途中重启，任务应继续且不重复执行
    before = ad.get(f"/nodes/{REAL}")[1]
    version = replace_real()
    r.check("执行途中重启运维服务，监控不中断", ad.get("/nodes")[0] == 200)

    done, took = wait(lambda: ad.get(f"/operations/tasks/{big['id']}")[1]["summary"] == {"succeeded": 4, "needs_migration": 2, "blocked": 2, "failed": 1, "verifying": 1}, 150, 2)
    result = ad.get(f"/operations/tasks/{big['id']}")[1]
    r.check("10 台：4 成功、2 需首次迁移、2 离线阻塞、1 失败、1 待核验", done and result["total"] == 10 and len(result["items"]) == 10, result["summary"] if not done else f"{took} 秒")
    one = items(big)[ten[1]]
    r.check("逐台结果带有版本、时间、用时与审计编号", (one["previous_version"], one["target_version"], one["observed_version"]) == (args.old_version, args.new_version, args.new_version) and one["duration_ms"] and one["audit_id"] and one["stdout"] is None)
    r.check("报告完成但版本不明的，标为待核验", status(big, ten[5]) == "verifying/version_unknown")
    r.check("离线与没有受管的设备没有执行", not any(executed(i) for i in ten[6:]))

    conn = http.client.HTTPSConnection(PANEL.hostname, PANEL.port, context=TLS, timeout=20)
    conn.request("GET", f"/api/v1/operations/tasks/{big['id']}/report", headers={"Cookie": ad.cookie})
    resp = conn.getresponse()
    rows = list(csv.DictReader(io.StringIO(resp.read().decode("utf-8-sig"))))
    r.check("导出的报告覆盖全部 10 台", resp.status == 200 and [x["device_id"] for x in rows] == ten and [x["状态"] for x in rows].count("成功") == 4)

    ok, took = wait(lambda: status(real, REAL) == "succeeded/None", 120, 2)
    after = ad.get(f"/nodes/{REAL}")[1]
    r.check("真实的旧采集器升级成功，设备编号、名称与分组不变", ok and all(before[k] == after[k] for k in ("id", "name", "groups")), status(real, REAL))
    r.check("设备自己上报的版本从未知变为新版本", before["probeVersion"] is None and wait(lambda: ad.get(f"/nodes/{REAL}")[1]["probeVersion"] == args.new_version, 60, 3)[0], f"{version}")
    token = super_token()
    item = zabbix("item.get", {"host": REAL, "filter": {"key_": "lm.uptime"}, "output": ["itemid", "value_type"]}, token)[0]
    clocks = sorted(int(h["clock"]) for h in zabbix("history.get", {"itemids": item["itemid"], "history": int(item["value_type"]), "output": ["clock"]}, token))
    gap = max((b - a for a, b in zip(clocks, clocks[1:])), default=999)
    r.check("升级前后数据连续", len(clocks) >= 4 and gap <= 80, f"{len(clocks)} 个采样，最大间隔 {gap} 秒（周期 40 秒）")

    r.check("回退单独记录，后续批次自动暂停且没有执行", status(roll, back) == "rolled_back/health_check_failed" and items(roll)[back]["rolled_back_at"] and status(roll, behind) == "approved/None" and executed(behind) == 0
            and ad.get(f"/operations/tasks/{roll['id']}")[1]["paused"]["by"] == "系统")
    r.check("应答丢失的任务对账后成功，只执行了一次", wait(lambda: status(lost_task, lost) == "succeeded/None", 60, 2)[0] and executed(lost) == 1)
    r.check("到期没有审批的自动取消", wait(lambda: status(late_task, late) == "canceled/approval_expired", 40, 2)[0] and allow(late_task)[0] == 409)
    ok, _ = wait(lambda: status(gone_task, gone) == "canceled/window_expired", 90, 2)
    control(devices=[{"nodeId": gone, "component": "litemon-collector", "version": args.old_version, "online": True, "freeBytes": 50 << 20, "power": "ok", "rollback": True, "profile": PROFILE}])
    time.sleep(15)
    r.check("受理后离线、过期后恢复在线，不会补执行", ok and executed(gone) == 0 and status(gone_task, gone) == "canceled/window_expired")
    r.check("重启后没有任何设备被重复执行", max(control()["executed"].values()) == 1, control()["executed"])

    viewer = f"uv-{RUN}"
    compose("run", "--rm", "--no-deps", "-T", "provision", "viewer", "--name", viewer, "--groups", "旧固件", input=PASSWORD.encode())
    v = Client()
    v.login(viewer, PASSWORD)
    r.check("只读用户不能查看任务或提交申请", all(v.get("/operations/" + x)[0] == 404 for x in ("tasks", "releases", f"tasks/{big['id']}")) and v.post("/operations/upgrades", {})[0] == 404)

    control(down=True)
    down, took = wait(lambda: state(idle) == ("unknown", ["service_unavailable"]), 90, 3)
    nodes = {n["id"]: n["state"] for n in ad.get("/nodes?limit=100")[1]["items"]}
    r.check("更新平台停止时只有升级不可用", down and nodes[idle] == "online" and nodes[REAL] == "online", f"{took} 秒后显示无法判断")
    control(down=False)
    r.check("恢复后自动恢复", wait(lambda: state(idle)[0] == "ready", 90, 3)[0])
    configure(enabled=False)
    code, body = ad.post("/operations/upgrades", {"releaseId": RELEASE, "deviceIds": [idle], "reason": "x"})
    r.check("关闭升级功能后不能申请，已有结果仍可查看", code == 503 and items(big)[ten[0]]["status"] == "succeeded", body)

    events = [(e["event"], e["actor"], e["target"], e["result"]) for e in ad.get("/admin/audit")[1]["items"]]
    want = [("update.request", "panel-admin", big["id"], "success"), ("update.approve", "panel-admin", big["id"], "failed"), ("update.approve", APPROVER, big["id"], "success"),
            ("update.dispatch", "panel-admin", ten[1], "requested"), ("update.result", "系统", ten[1], "success"), ("update.result", "系统", ten[4], "failed"),
            ("update.expire", "系统", late, "success"), ("update.pause", "系统", roll["id"], "success")]
    r.check("申请、审批、提交与结果都有审计记录", all(w in events for w in want), [w for w in want if w not in events] or "")
    logs = compose("logs", "--no-log-prefix", "--since", "15m", "operations", "identity", "edge").stdout.decode()
    r.check("日志不含访问令牌", TOKEN not in logs and PASSWORD not in logs)
    print(f"用时 {time.monotonic() - started:.0f} 秒")


try:
    main()
finally:
    stop.set()
    ad = admin()
    for i in [*simulated, REAL]:
        ad.post(f"/admin/devices/{i}/revoke", {"reason": "测试结束"})
    token = super_token()
    users = zabbix("user.get", {"filter": {"username": [APPROVER, f"uv-{RUN}"]}, "output": ["userid"]}, token)
    if users:
        zabbix("user.delete", [u["userid"] for u in users], token)
    for path, text in saved.items():
        path.unlink(missing_ok=True) if text is None else path.write_text(text)
    for name in (PLATFORM, REAL):
        sh("docker", "rm", "-f", name, check=False)
    shutil.rmtree(work, ignore_errors=True)
r.finish()
