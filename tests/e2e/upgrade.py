#!/usr/bin/env python3
"""发布演练：在隔离的 Compose 项目中，按部署手册的步骤从旧版本升级、重复升级、退回、再升级。

需要 root 与 Docker，新旧两版镜像须已构建。使用单独的项目名、数据卷与地址（127.0.0.2），不影响本机其他部署。

  python3 tests/e2e/upgrade.py --old 0cd66a1 --old-version 1.1.0
  python3 tests/e2e/upgrade.py ... --from deploy --seed seed110   用已有部署的配置，以及 seed110-pgdata 等数据卷的副本

四种组合：旧面板与新面板，各同时接入旧采集器、新采集器和官方 Agent，全部使用真实程序。
中途从加密备份恢复到独立数据卷并切换，再逐项比较。约 14 分钟。
"""
import argparse
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import time

ROOT = pathlib.Path(__file__).resolve().parents[2]
PROJECT, ADDRESS = "litemon-rehearsal", "127.0.0.2"
VOLUMES = ("audit", "token", "assist-token", "assist", "enrolled", "operations", "operations-key")
KEEP = (".env", "secrets", "certs", "config")

p = argparse.ArgumentParser()
p.add_argument("--old", required=True, help="旧版本的提交号")
p.add_argument("--old-version", required=True)
p.add_argument("--new-version", default=re.search(r"^LITEMON_VERSION=(.*)$", (ROOT / "deploy/.env.sample").read_text(), re.M)[1])
p.add_argument("--from", dest="source", type=pathlib.Path, help="已有部署目录，沿用其 .env、secrets 与 certs")
p.add_argument("--seed", help="数据卷副本的前缀")
p.add_argument("--keep", action="store_true", help="结束后保留环境")
args = p.parse_args()

work = pathlib.Path(tempfile.mkdtemp(prefix="litemon-rehearsal-"))
site, backups = work / "site", work / "backup"
deploy = site / "deploy"
identity = work / "backup_identity"
restored_volumes = []
backups.mkdir()
(work / "isolated.yaml").write_text(json.dumps({
    "services": {"gateway": {"networks": {"backend": {}, "collect": {"aliases": ["gw.rehearsal.test"]}}}},
    "volumes": {v: {"name": f"{PROJECT}-{v}"} for v in VOLUMES}}))
os.environ.update(COMPOSE_PROJECT_NAME=PROJECT, COMPOSE_FILE=f"compose.yaml:{work}/isolated.yaml", LITEMON_DEPLOY=str(deploy),
                  PANEL_URL=f"https://{ADDRESS}:9443", ZABBIX_URL="http://127.0.0.1:8188/api_jsonrpc.php", TRAPPER=f"{ADDRESS}:10051")


def run(*cmd, check=True, **kw):
    kw.setdefault("capture_output", True)
    r = subprocess.run(cmd, text=True, **kw)
    if check and r.returncode:
        raise SystemExit(f"{' '.join(cmd[:6])} 失败：\n{(r.stdout or '')[-1500:]}{(r.stderr or '')[-1500:]}")
    return r


def compose(*cmd, **kw):
    return run("docker", "compose", *cmd, cwd=deploy, **kw)


def set_env(**values):
    f = deploy / ".env"
    lines = [line for line in f.read_text().splitlines() if line.split("=")[0] not in values]
    f.write_text("\n".join(lines + [f"{k}={v}" for k, v in values.items()]) + "\n")


def install_code(version):
    """与用户的做法相同：用新代码覆盖原目录，保留 .env、密钥、证书与配置，再改版本号。"""
    saved = {n: deploy / n for n in KEEP if (deploy / n).exists()}
    stash = pathlib.Path(tempfile.mkdtemp(dir=work))
    for n, path in saved.items():
        shutil.move(path, stash / n)
    shutil.rmtree(site, ignore_errors=True)
    site.mkdir()
    if version == args.old_version:
        archive = subprocess.run(["git", "archive", args.old], cwd=ROOT, check=True, capture_output=True).stdout
        subprocess.run(["tar", "-x", "-C", site], input=archive, check=True)
    else:
        files = run("git", "ls-files", "-co", "--exclude-standard", cwd=ROOT).stdout.split("\n")
        subprocess.run(["tar", "-c", "-T", "-"], cwd=ROOT, input="\n".join(f for f in files if f and (ROOT / f).exists()).encode(), stdout=(work / "new.tar").open("wb"), check=True)
        run("tar", "-xf", work / "new.tar", "-C", site)
    for n in saved:
        target = deploy / n
        if (stash / n).is_dir():
            shutil.copytree(stash / n, target, dirs_exist_ok=True)
        else:
            shutil.copy2(stash / n, target)
    if (deploy / ".env").exists():
        set_env(LITEMON_VERSION=version)


def up(label):
    started = time.monotonic()
    compose("up", "-d", "--wait", "--wait-timeout", "300", "--remove-orphans")
    print(f"---- {label}：{round(time.monotonic() - started)} 秒后全部健康", flush=True)


def prepare():
    clean()
    install_code(args.old_version)
    if args.source:
        for n in KEEP:
            src = args.source / n
            if src.is_dir():
                shutil.copytree(src, deploy / n, dirs_exist_ok=True)
            elif src.exists():
                shutil.copy2(src, deploy / n)
        # 旧版本的部署没有这些文件，来源目录中的可能是新版本测试时留下的。
        for n in ("config/operations.json", "config/releases.json"):
            (deploy / n).unlink(missing_ok=True)
        shutil.rmtree(deploy / "secrets/operations", ignore_errors=True)
        set_env(LITEMON_VERSION=args.old_version)
    else:
        run("scripts/setup.sh", "--backup-dir", backups, "--self-signed", "panel.test", cwd=deploy)
    # 演练使用自己的备份密钥，才能验证恢复。
    pair = run("docker", "run", "--rm", "--entrypoint", "age-keygen", f"litemon/backup:{args.new_version}").stdout
    identity.write_text(pair)
    identity.chmod(0o600)
    set_env(BACKUP_RECIPIENT=re.search(r"age1[0-9a-z]+", pair)[0])
    (deploy / "secrets/registry/registry.json").write_text('{"devices":[]}\n')
    set_env(EDGE_BIND=ADDRESS, EDGE_PORT="9443", MANAGE_PORT="8188", COLLECT_BIND=ADDRESS, GATEWAY_BIND=ADDRESS, BACKUP_DIR=backups, PG_VOLUME=f"{PROJECT}-pgdata",
            COMPOSE_PROFILES="gateway", GATEWAYS="gw-01=演练网关", GATEWAY_ID="gw-01", PUBLIC_URL="", AGENT_SERVER="zabbix-server:10051",
            LOCAL_GATEWAY_ADDR="gw.rehearsal.test:8460", LOCAL_GATEWAY_PUBLIC="yes")
    if args.seed:
        for v in ("pgdata", *VOLUMES):
            if run("docker", "volume", "inspect", f"{args.seed}-{v}", check=False).returncode == 0:
                run("docker", "volume", "create", f"{PROJECT}-{v}")
                run("docker", "run", "--rm", "-v", f"{args.seed}-{v}:/a:ro", "-v", f"{PROJECT}-{v}:/b", "alpine:3.25.1", "sh", "-c",
                    "cp -a /a/. /b/ && chown $(stat -c %u:%g /a) /b && chmod $(stat -c %a /a) /b")


def clean():
    for name in run("docker", "ps", "-aq", "--filter", "label=litemon.rehearsal").stdout.split():
        run("docker", "rm", "-f", name)
    for name in run("docker", "ps", "-aq", "--filter", f"label=com.docker.compose.project={PROJECT}").stdout.split():
        run("docker", "rm", "-f", name)
    for kind in ("network", "volume"):
        found = run("docker", kind, "ls", "-q", "--filter", f"name={PROJECT}").stdout.split()
        if found:
            run("docker", kind, "rm", *found, check=False)
    if restored_volumes:
        run("docker", "volume", "rm", *restored_volumes, check=False)


prepare()
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import stack  # noqa: E402  须在部署目录就绪后读取
from stack import Client, Report, admin, wait  # noqa: E402

r = Report()


def probe(name, kind, version=None):
    """登记一台设备并启动真实的采集程序。"""
    made = json.loads(compose("run", "--rm", "--no-deps", "-T", "provision", "device", "--id", name, "--name", f"演练 {name}", "--type", kind,
                              "--group", "旧固件" if kind == "collector" else "VPS", *(("--gateway", "gw-01") if kind == "collector" else ())).stdout)
    folder = work / name
    folder.mkdir()
    base = ["docker", "run", "-d", "--name", f"rehearsal-{name}", "--label", "litemon.rehearsal", "--network", f"{PROJECT}_collect", "--restart", "unless-stopped"]
    if kind == "collector":
        registry = deploy / "secrets/registry/registry.json"
        data = json.loads(registry.read_text())
        data["devices"].append(made["registry"])
        registry.write_text(json.dumps(data))
        conf = re.sub("gateway=.*", "gateway=gw.rehearsal.test:8460\nallow_public=yes", made["config"])
        (folder / "litemon.conf").write_text(conf)
        (folder / "litemon.conf").chmod(0o600)
        box = run("docker", "create", f"litemon/edge:{version}").stdout.strip()
        run("docker", "cp", f"{box}:/usr/share/nginx/collector/x86_64/litemon-collector", folder / "collector")
        run("docker", "rm", box)
        run(*base, "-v", f"{folder}:/w:ro", "alpine:3.25.1", "sh", "-c", "cp /w/collector /c && chmod 755 /c && exec /c -c /w/litemon.conf")
    else:
        (folder / "psk").write_text(re.search(r"^# ([0-9a-f]{64})$", made["config"], re.M)[1])
        (folder / "psk").chmod(0o644)
        (folder / "agent.conf").write_text(f"Hostname={name}\nServerActive=zabbix-server:10051\nStartAgents=0\nTLSConnect=psk\nTLSAccept=psk\nTLSPSKIdentity=litemon-{name}\n"
                                           "TLSPSKFile=/w/psk\nLogType=console\n")
        folder.chmod(0o755)
        run(*base, "-v", f"{folder}:/w:ro", "--entrypoint", "zabbix_agentd", "zabbix/zabbix-agent:ubuntu-7.0.33", "-f", "-c", "/w/agent.conf")


MINE = {"re-old": "collector", "re-new": "collector", "re-agent": "agent"}


def mine(client):
    return {n["id"]: n for n in client.get("/nodes?limit=100")[1]["items"] if n["id"] in MINE}


def all_online(client, since=0):
    """三台真实设备都正常，且最近上报晚于 since。"""
    stamp = lambda n: time.mktime(time.strptime(n["asOf"], "%Y-%m-%dT%H:%M:%SZ")) - time.timezone if n["asOf"] else 0
    nodes = mine(client)
    return len(nodes) == len(MINE) and all(n["state"] == "online" and stamp(n) > since for n in nodes.values())


def reporting(label, client):
    since = time.time()
    ok, took = wait(lambda: all_online(client, since), 240, 5)
    r.check(f"{label}：旧采集器、新采集器与 Agent 都有新上报", ok, f"{took} 秒" if ok else {k: (v["state"], v["asOf"]) for k, v in mine(client).items()})


def tool(key, name=None, arguments=None):
    body = {"jsonrpc": "2.0", "id": 1, "method": "tools/call" if name else "tools/list", "params": {"name": name, "arguments": arguments or {}} if name else {}}
    import http.client
    c = http.client.HTTPSConnection(ADDRESS, 9443, context=stack.TLS, timeout=45)
    c.request("POST", "/mcp", json.dumps(body), {"Content-Type": "application/json", "Authorization": f"Bearer {key}"})
    out = json.loads(c.getresponse().read())["result"]
    return out if not name else out["structuredContent"]


def original_calls(key):
    """升级前已有的 MCP 调用，结果只比较与时间无关的部分。"""
    tools = [t["name"] for t in tool(key)["tools"]]
    devices = {d["deviceId"]: (d["name"], d.get("group")) for d in tool(key, "list_devices")["devices"]}
    history = tool(key, "get_history", {"deviceId": "re-agent", "range": "1h"})["series"]
    return {"tools": tools, "devices": devices, "groups": tool(key, "list_groups")["groups"], "metrics": sorted(s["metric"] for s in history),
            "alerts": isinstance(tool(key, "list_alerts")["alerts"], list), "installs": len(tool(key, "list_installs")["installs"])}


def script(*cmd, **kw):
    return run("scripts/upgrade.sh", *cmd, cwd=deploy, check=False, **kw)


def script_restore(*cmd):
    return run("scripts/restore.sh", *cmd, cwd=deploy, check=False)


def compared(label):
    """升级后逐项比较。设备需要一两个周期才会有新上报，期间重试。"""
    out, took = None, time.monotonic()
    while True:
        out = script("after")
        if out.returncode == 0 or time.monotonic() - took > 300:
            break
        time.sleep(15)
    lines = out.stdout.strip().splitlines()
    r.check(f"{label}：设备、编号、分组、告警规则、权限、密钥、登记与历史抽样不变", out.returncode == 0, lines[-1] if lines else out.stderr[-300:])
    return out


try:
    up(f"旧版本 {args.old_version}")
    for name, kind, version in (("re-old", "collector", args.old_version), ("re-new", "collector", args.new_version), ("re-agent", "agent", None)):
        probe(name, kind, version)
    ad = admin()
    groups = {g["name"]: g["id"] for g in ad.get("/session")[1]["groups"]}
    key = ad.post("/admin/assist/keys", {"name": "演练", "scopes": ["read", "install", "organize"], "groupIds": list(groups.values()), "days": 1})[1]["key"]
    reporting("旧面板", ad)
    before = original_calls(key)
    r.check("旧面板没有版本字段", "probeVersion" not in mine(ad)["re-new"])

    install_code(args.new_version)
    out = script("status")
    r.check("升级前可以查看版本与探针类型", out.returncode == 0 and "Zabbix 库结构" in out.stdout and args.old_version in out.stdout, (out.stdout + out.stderr).strip().splitlines()[-1][:200])
    print(out.stdout.strip())
    out = script("before")
    r.check("升级前备份与清单", out.returncode == 0, out.stdout.strip().splitlines()[-1][:120] if out.returncode == 0 else out.stderr[-400:])
    text = out.stdout + out.stderr
    secrets = [f.read_text().strip() for f in (deploy / "secrets").iterdir() if f.is_file() and f.name != "README.md"]
    r.check("屏幕输出不含密钥与设备编号", not any(s in text for s in secrets) and "re-old" not in text)
    listed = json.loads(sorted(backups.glob("litemon-upgrade-*.inventory.json"))[-1].read_text())
    r.check("清单包含设备、告警规则、密钥、网关登记与历史抽样", set(MINE) <= set(listed["devices"]) and len(listed["keys"]) >= 1 and set(listed["gateway"]) >= {"re-old", "re-new"} and
            len(listed["history"]) > 10 and len(listed["rules"]) > 10, {k: len(v) for k, v in listed.items() if isinstance(v, (dict, list))})
    host = sorted(backups.glob("litemon-upgrade-*.host.age"))[-1]
    r.check("部署配置已加密", host.read_bytes().startswith(b"age-encryption.org/v1") and not any(s.encode() in host.read_bytes() for s in secrets), f"{host.stat().st_size} 字节")

    up(f"新版本 {args.new_version}")
    r.check("升级后原会话仍有效", ad.get("/session")[0] == 200)
    compared("第一次升级")
    ad.post("/admin/devices/re-agent/group", {"name": "被改过的名称", "groupId": ""})
    out = script("after")
    r.check("设备被改动时比较会报告并返回失败", out.returncode != 0 and "设备信息变化：re-agent" in out.stdout, out.stdout.strip()[-120:])
    ad.post("/admin/devices/re-agent/group", {"name": "演练 re-agent", "groupId": ""})
    reporting("新面板", ad)
    wait(lambda: mine(ad)["re-new"]["probeVersion"] and mine(ad)["re-agent"]["probeVersion"], 660, 15)
    seen = {k: (n["probe"], n["probeVersion"]) for k, n in mine(ad).items()}
    r.check("旧采集器显示版本未知，新采集器与 Agent 显示实际版本",
            seen["re-old"] == ("collector", None) and seen["re-new"] == ("collector", args.new_version) and seen["re-agent"][0] == "agent" and seen["re-agent"][1], seen)
    now = original_calls(key)
    added = [t for t in now["tools"] if t not in before["tools"]]
    r.check("原 MCP 密钥的工具与结果不变，只多出两个只读工具", {**now, "tools": before["tools"]} == before and set(before["tools"]) <= set(now["tools"]) and added == ["get_device_status", "check_upgrade_readiness"], added)
    code, ops = ad.get("/operations/devices")
    states = {d["id"]: (d["terminal"]["state"], d["terminal"]["access"], d["update"]["state"]) for d in ops["items"] if d["id"] in MINE}
    r.check("旧设备无需重新注册即可看到终端与升级条件", code == 200 and set(states.values()) == {("unknown", "no_grant", "needs_migration")}, states)
    total = len(ops["items"])

    compose("restart", "operations")
    up("再次执行升级")
    compose("up", "-d", "--force-recreate", "--no-deps", "--wait", "provision", check=False)
    compared("第二次升级")
    state = json.loads(compose("run", "--rm", "--no-deps", "-T", "--entrypoint", "sh", "-v", "operations:/o:ro", "backup", "-c", "cat /o/devices.json").stdout)
    r.check("迁移只执行一次，没有重复记录", len(state["migrations"]) == state["schema"] and len(ad.get("/operations/devices")[1]["items"]) == total, state["migrations"])

    compose("exec", "-T", "backup", "backup", "now")
    name = sorted(backups.glob("litemon-2*.sha256"))[-1].stem
    out = script_restore(name, "--identity", identity, "--files", work / "restored", "--switch")
    text = out.stdout + out.stderr
    restored_volumes.extend(re.findall(r"独立卷 (\S+) 已就绪", text))
    r.check("加密备份在独立数据卷中恢复并切换", out.returncode == 0 and "服务已恢复" in text, "；".join(line for line in text.splitlines() if "核验" in line) or text[-300:])
    records = json.loads((work / "restored/operations/devices.json").read_text())
    r.check("审计、密钥摘要与设备能力记录可以取回", records == state and (work / "restored/audit/audit.jsonl").stat().st_size > 0 and (work / "restored/assist/assist.json").exists())
    compared("从备份恢复后")

    compose("stop", "operations")
    code, body = ad.get("/operations/devices")
    r.check("停掉运维服务后监控照常", code == 503 and "监控不受影响" in body["error"]["message"] and ad.get("/nodes")[0] == 200 and ad.get("/alerts")[0] == 200)
    compose("start", "operations")

    install_code(args.old_version)
    up(f"退回 {args.old_version}")
    r.check("退回后没有运维接口", ad.get("/operations/devices")[0] == 404 and ad.get("/session")[0] == 200)
    reporting("退回后的旧面板", ad)
    r.check("退回后原 MCP 调用不变", original_calls(key) == before)

    install_code(args.new_version)
    up(f"再次升级到 {args.new_version}")
    compared("退回后再升级")
    logs = compose("logs", "--no-log-prefix", "operations", "identity", "edge").stdout
    r.check("日志不含密钥", not any(s in logs for s in secrets) and key not in logs)
    checked = compose("run", "--rm", "--no-deps", "-T", "operations", "audit-verify", check=False)
    r.check("运维服务的审计链完整", checked.returncode == 0, (checked.stdout + checked.stderr).strip()[-80:])
finally:
    if args.keep:
        print(f"环境保留在 {work}，项目名 {PROJECT}")
    else:
        clean()
        shutil.rmtree(work, ignore_errors=True)
r.finish()
