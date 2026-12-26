#!/usr/bin/env python3
"""AI 接入与一键安装的端到端验收。

用 AI 接入密钥经 MCP 生成安装命令，在带 systemd 的容器中真实执行，确认设备自动命名、入组并开始上报。
用法：python3 tests/e2e/assist.py --image 带有 systemd 与 curl 的镜像 [--agent-only] [--report 文件]
--report 把系统信息与结果写成 JSON，供 docs/compatibility-evidence.csv 引用。测试镜像见 tests/compat/agent.Dockerfile。
前提：deploy/.env 已设置 PUBLIC_URL、AGENT_SERVER=zabbix-server:10051，并启用采集网关：
  GATEWAY_BIND 为 litemon_collect 网桥的地址，LOCAL_GATEWAY_ADDR 为任意测试域名:8460，LOCAL_GATEWAY_PUBLIC=yes。
  测试在网桥地址上提供该域名的解析，设备经域名访问网关，与旧设备经公网上报的方式相同。
"""
import argparse
import hashlib
import http.client
import json
import os
import pathlib
import re
import subprocess
import time
import urllib.parse

from stack import DEPLOY, ENV, PANEL, TLS, Assistant, Report, admin, compose, fake_dns, wait

p = argparse.ArgumentParser()
p.add_argument("--image", required=True)
p.add_argument("--agent-only", action="store_true", help="只验证主机安装，不验证旧固件离线包")
p.add_argument("--docker-arg", action="append", default=[], help="传给 docker run 的额外参数，例如代理设置")
p.add_argument("--report", type=pathlib.Path, help="系统信息与结果写入这个 JSON 文件")
args = p.parse_args()
r = Report()
run = time.strftime("ai%H%M%S") + f"{os.getpid() % 100:02d}"  # 可以同时测试多个系统
box = f"litemon-e2e-{run}"
ad = admin()
groups = {g["name"]: g["id"] for g in ad.get("/session")[1]["groups"]}


def docker(*cmd, check=True, **kw):
    return subprocess.run(["docker", *cmd], check=check, capture_output=True, text=True, **kw)


def key(name, scopes, only):
    code, body = ad.post("/admin/assist/keys", {"name": name, "scopes": scopes, "groupIds": [groups[g] for g in only], "days": 1})
    assert code == 201, body
    return Assistant(body["key"])


ai = key(f"验收 {run}", ["read", "install", "organize"], ["VPS", "旧固件"])
code, hello = ai.rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "e2e", "version": "1"}})
r.check("MCP 握手", code == 200 and hello["result"]["protocolVersion"] == "2025-06-18" and ai.rpc("notifications/initialized", note=True)[0] == 202)
tools = set(ai.tools())
r.check("工具不含撤销、维护期与运维入口", len(tools) == 13 and not any(w in t for t in tools for w in ("revoke", "maintenance", "ops", "key")), len(tools))
r.check("无效密钥被拒", Assistant("lmk_x").rpc("ping")[0] == 401)
narrow = key(f"只读 {run}", ["read"], ["VPS"])
r.check("只读密钥不能生成安装命令", "error" in narrow.tool("create_install_command", kind="agent", group="VPS"))
r.check("密钥不能使用未授权的分组", "没有这个分组" in str(ai.tool("create_install_command", kind="agent", group="新固件")))

made = ai.tool("create_install_command", kind="agent", group="VPS", name=f"香港入口 {run}")
command = made["command"]
r.check("生成安装命令，安装码不在地址中", "lmi_" in command and all("lmi_" not in part for part in command.split() if part.startswith("https://")), "")
edge = docker("inspect", compose("ps", "-q", "edge").stdout.decode().strip(), "-f", '{{(index .NetworkSettings.Networks "litemon_public").IPAddress}}').stdout.strip()
host = urllib.parse.urlsplit(ENV["PUBLIC_URL"]).hostname
docker("run", "-d", "--name", box, "--hostname", "hk-node", "--privileged", "--cgroupns=host", "--tmpfs", "/run", "--network", "litemon_public",
       "-v", "/sys/fs/cgroup:/sys/fs/cgroup:rw", "-v", f"{DEPLOY}/certs/fullchain.pem:/panel.pem:ro", "--add-host", f"{host}:{edge}", *args.docker_arg, args.image)
completed, system = False, {}
SYSTEM = """. /etc/os-release; echo "os=$ID $VERSION_ID"; echo "machine=$(uname -m)"; echo "kernel=$(uname -r)"; echo "userspace_bits=$(getconf LONG_BIT)"
echo "libc=$(ldd --version 2>&1 | sed -n '1s/.*[ )]\\([0-9][0-9.]*\\)$/glibc \\1/p')"; echo "init=$(systemctl --version | head -n 1)"
echo "agent=$(zabbix_agentd -V 2>/dev/null | head -n 1)\""""
try:
    docker("network", "connect", "litemon_collect", box)
    wait(lambda: docker("exec", box, "systemctl", "is-system-running", check=False).stdout.strip() in ("running", "degraded"), 60)
    trusted = command.replace("curl -fsSL", "cat /panel.pem $(ls /etc/ssl/certs/ca-certificates.crt /etc/pki/tls/certs/ca-bundle.crt 2>/dev/null) > /root/panel-ca.pem; export CURL_CA_BUNDLE=/root/panel-ca.pem; curl -fsSL", 1)
    started = time.monotonic()
    done = docker("exec", box, "sh", "-c", trusted, check=False)
    print("    " + (done.stdout + done.stderr).strip().replace("\n", "\n    "))
    r.check("在目标系统上执行安装命令", done.returncode == 0, f"{time.monotonic() - started:.0f} 秒")
    device = ai.tool("list_installs")["installs"][0]["devices"][0]
    mine = lambda: next((d for d in ai.tool("list_devices", query=run)["devices"]), {})
    ok, took = wait(lambda: mine().get("state") == "online" and mine().get("cpuPct") is not None and mine().get("diskPct") is not None and mine().get("rxBps") is not None, 240, 5)
    d = mine()
    r.check("设备自动命名、入组并上报数据", ok and d["name"] == f"香港入口 {run}" and d["group"] == "VPS", f"{took} 秒 {d}")
    conf = docker("exec", box, "cat", "/etc/zabbix/zabbix_agentd.conf").stdout
    ports = docker("exec", box, "sh", "-c", "cat /proc/net/tcp /proc/net/tcp6 2>/dev/null || true").stdout
    r.check("Agent 不监听端口且只允许只读键", "StartAgents=0" in conf and "DenyKey=*" in conf and ":2742 " not in ports)
    source = docker("inspect", box, "-f", '{{(index .NetworkSettings.Networks "litemon_public").IPAddress}}').stdout.strip()
    told = docker("exec", box, "zabbix_agentd", "-c", "/etc/zabbix/zabbix_agentd.conf", "-t", "lm.srcip", check=False).stdout
    other = docker("exec", box, "zabbix_agentd", "-c", "/etc/zabbix/zabbix_agentd.conf", "-t", f"web.page.get[{ENV['PUBLIC_URL']}/]", check=False).stdout
    r.check("Agent 能取得自己的来源地址，且不能访问其他网址", f"\nip={source}" in told and mine().get("ip") == source and "ZBX_NOTSUPPORTED" in other, mine().get("ip"))
    ok, _ = wait(lambda: mine().get("probeVersion"), 60, 5)
    r.check("Agent 报告版本", ok and mine()["probe"] == "agent", mine().get("probeVersion"))
    detail = lambda: ai.tool("get_device_status", deviceId=device["deviceId"])
    cores, total = docker("exec", box, "nproc").stdout.strip(), docker("exec", box, "awk", "/^MemTotal/ { print $2 * 1024 }", "/proc/meminfo").stdout.strip()
    ok, _ = wait(lambda: detail().get("load1") is not None and detail().get("processCount") and detail().get("cpuCores") and detail().get("memTotalBytes"), 90, 5)
    d = detail()
    r.check("Agent 报告负载、进程与连接个数、核数与内存总量", ok and d["tcpConns"] is not None and d["cpuCores"] == int(cores) and d["memTotalBytes"] == int(float(total)),
            {k: d.get(k) for k in ("load1", "processCount", "tcpConns", "udpConns", "cpuCores", "memTotalBytes")})
    updated = docker("exec", box, "sh", "-c", f"CURL_CA_BUNDLE=/root/panel-ca.pem curl -fsSL {ENV['PUBLIC_URL']}/install.sh | sh -s -- --server {ENV['PUBLIC_URL']} --update", check=False)
    r.check("更新已安装的 Agent 时配置不变", updated.returncode == 0 and docker("exec", box, "cat", "/etc/zabbix/zabbix_agentd.conf").stdout == conf, updated.stderr.strip()[-120:])
    modes = docker("exec", box, "stat", "-c", "%a %U:%G", "/etc/zabbix/litemon.psk", "/etc/zabbix/zabbix_agentd.conf").stdout.split("\n")[:2]
    r.check("凭据文件权限", modes == ["640 root:zabbix"] * 2, modes)
    again = docker("exec", box, "sh", "-c", trusted, check=False)
    r.check("同一台机器可重复执行，不产生重复设备", again.returncode == 0 and device["deviceId"] in again.stdout and ai.tool("list_devices", query=run)["count"] == 1)
    stolen = docker("exec", box, "sh", "-c", "echo other > /proc/sys/kernel/hostname; " + trusted, check=False)
    r.check("安装码不能用于第二台机器", stolen.returncode != 0 and "410" in stolen.stderr, stolen.stderr.strip())

    # 旧固件离线包：在能访问面板的电脑上生成，再复制到设备。
    if not args.agent_only:
        pack = ai.tool("create_install_command", kind="collector", group="旧固件", name=f"旧机 {run}", arch="x86_64", mount="/")
        done = docker("exec", "-w", "/tmp", box, "sh", "-c", pack["command"].replace("curl -fsSL", "export CURL_CA_BUNDLE=/root/panel-ca.pem; curl -fsSL", 1), check=False)
        r.check("生成旧固件离线安装包", done.returncode == 0, (done.stdout + done.stderr).strip().split("\n")[0])
        conf = docker("exec", box, "cat", "/tmp/litemon-pack/litemon.conf").stdout
        domain = ENV["LOCAL_GATEWAY_ADDR"].split(":")[0]
        r.check("离线包写入域名与公网许可", f"gateway={ENV['LOCAL_GATEWAY_ADDR']}\n" in conf and "allow_public=yes\n" in conf)
        fake_dns(ENV["GATEWAY_BIND"], domain, ENV["GATEWAY_BIND"])
        docker("exec", box, "sh", "-c", f"echo dns={ENV['GATEWAY_BIND']} >> /tmp/litemon-pack/litemon.conf")
        # 自启动在 collector/tests/qemu 的仿真固件中验证，容器不是固件环境。
        device_install = lambda *opts: docker("exec", "-w", "/tmp/litemon-pack", box, "sh", "install-on-device.sh", "--no-autostart", *opts, check=False)
        check = device_install("--check")
        r.check("设备端检查不写入内容，并确认可以连接网关",
                check.returncode == 0 and "可以连接网关" in check.stderr and docker("exec", box, "test", "-e", "/etc/litemon.conf", check=False).returncode != 0,
                check.stderr.strip()[-200:])
        refuse = device_install()
        r.check("未确认恢复手段时拒绝安装", refuse.returncode != 0 and "恢复" in refuse.stderr)
        plain = docker("exec", "-w", "/tmp/litemon-pack", box, "sh", "install-on-device.sh", "--check", check=False)
        r.check("无法识别开机方式时说明原因", plain.returncode != 0 and "--hook" in plain.stderr, plain.stderr.strip()[-120:])
        done = device_install("--i-can-recover")
        r.check("设备端安装并启动", done.returncode == 0, (done.stdout + done.stderr).strip().split("\n")[-2:])
        old = lambda: next((d for d in ai.tool("list_devices", query=f"旧机 {run}")["devices"]), {})
        ok, took = wait(lambda: old().get("state") == "online", 180, 5)
        r.check("旧固件设备经域名上报", ok, f"{took} 秒 {old()}")
        gone = device_install("--uninstall")
        r.check("设备端卸载", gone.returncode == 0 and docker("exec", box, "sh", "-c", "ls /etc/litemon* /usr/sbin/litemon*", check=False).stdout == "", gone.stderr.strip())

    edited = ai.tool("update_devices", devices=[{"deviceId": device["deviceId"], "name": f"东京入口 {run}", "group": "旧固件"}, {"deviceId": "gw-01", "name": "x"}])
    ok, _ = wait(lambda: mine().get("name") == f"东京入口 {run}" and any(d["group"] == "旧固件" and d["deviceId"] == device["deviceId"] for d in ai.tool("list_devices")["devices"]), 30)
    r.check("AI 改名与调整分组，网关不可修改", edited["changed"] == 1 and edited["failed"] == 1 and ok)
    r.check("总体情况与历史", ai.tool("get_overview")["total"] >= 1 and ai.tool("get_history", deviceId=device["deviceId"], range="1h")["series"][0]["sampleCount"] > 0)

    keys = ad.get("/admin/assist")[1]["keys"]
    mine_id = next(k["id"] for k in keys if k["name"] == f"验收 {run}")
    r.check("撤销密钥后立即失效", ad.post(f"/admin/assist/keys/{mine_id}/revoke")[0] == 200 and ai.rpc("ping")[0] == 401)
    events = {(e["event"], e["actor"]) for e in ad.get("/admin/audit")[1]["items"]}
    r.check("审计记录 AI 的操作", {("assist.install.create", f"AI:验收 {run}"), ("device.enroll", f"AI:验收 {run}"), ("device.group", f"AI:验收 {run}")} <= events)
    logs = compose("logs", "--no-log-prefix", "edge", "adapter", "identity", "gateway").stdout.decode()
    r.check("日志不含密钥、安装码与设备密钥", ai.key not in logs and not re.search(r"lm[ki]_[0-9a-f]{8}", logs))
    system = dict(line.split("=", 1) for line in docker("exec", box, "sh", "-c", SYSTEM, check=False).stdout.splitlines() if "=" in line)
    gone = docker("exec", box, "sh", "-c", "curl -fsSL --cacert /panel.pem " + ENV["PUBLIC_URL"] + "/install.sh | sh -s -- --uninstall", check=False)
    r.check("卸载", gone.returncode == 0 and docker("exec", box, "test", "-e", "/etc/zabbix/litemon.psk", check=False).returncode != 0, gone.stderr.strip())
    completed = True
finally:
    if args.report:
        system = system or dict(line.split("=", 1) for line in docker("exec", box, "sh", "-c", SYSTEM, check=False).stdout.splitlines() if "=" in line)
        git = lambda *a: subprocess.run(["git", *a], cwd=DEPLOY, capture_output=True, text=True).stdout.strip()
        script = docker("exec", "litemon-edge-1", "cat", "/usr/share/nginx/install/install.sh").stdout
        args.report.parent.mkdir(parents=True, exist_ok=True)
        args.report.write_text(json.dumps({
            "case": args.report.stem, "test": "container", "time": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "commit": git("rev-parse", "HEAD"),
            "arch": system.get("machine"), "specified": {"image": args.image}, "observed": system, "sha256": hashlib.sha256(script.encode()).hexdigest(),
            "result": "pass" if completed and not r.failed else "fail", "passed": r.passed, "problems": r.failed + ([] if completed else ["没有执行完"])},
            ensure_ascii=False, indent=1) + "\n")
    docker("rm", "-f", box, check=False)
for item in ad.get("/admin/devices")[1]["items"]:
    if run in item["name"] and item["status"] == "active":
        ad.post(f"/admin/devices/{item['id']}/revoke", {"reason": "测试结束"})
r.finish()
