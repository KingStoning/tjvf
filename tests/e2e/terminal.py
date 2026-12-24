#!/usr/bin/env python3
"""终端验收：面板 → 真实的 JumpServer → 旧设备。需要 root、Docker 与 Playwright，约 5 分钟。

旧设备是容器中的 Dropbear 0.53.1（2011 年），运行未升级的旧版采集器；全程不重新注册，也不改动它。
前提：本机按 deploy/ 运行面板；JumpServer 容器及其 HTTPS 入口已启动，与设备在同一个 Docker 网络中，
并且 operations 容器能用 --bastion 的域名访问它。脚本会在 JumpServer 中建立测试用户、角色、资产与授权。

  python3 tests/e2e/terminal.py --bastion https://jms.test:8444 --ca ca.pem --container jms --network jmsnet --admin-password ...
"""
import argparse
import base64
import http.client
import json
import os
import pathlib
import re
import shutil
import subprocess
import tempfile
import time
import urllib.parse

from stack import DEPLOY, PANEL, ROOT, TLS, Client, Report, admin, compose, secret, wait

p = argparse.ArgumentParser()
p.add_argument("--bastion", required=True)
p.add_argument("--ca", type=pathlib.Path, required=True, help="签发堡垒机证书的 CA")
p.add_argument("--container", default="jms")
p.add_argument("--network", default="jmsnet")
p.add_argument("--admin-password", required=True)
p.add_argument("--old-version", default="1.1.0", help="旧设备上采集器的版本")
p.add_argument("--shots", type=pathlib.Path, default=pathlib.Path(tempfile.mkdtemp(prefix="terminal-")))
args = p.parse_args()
bastion = urllib.parse.urlsplit(args.bastion)
r = Report()
USER, PASSWORD, OTP = "panel-admin", "Panel-Admin-2026", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
OLD, NEW = "term-dropbear", "term-openssh"
RUN = time.strftime("%H%M%S")


def sh(*cmd, check=True, **kw):
    out = subprocess.run(cmd, text=True, capture_output=True, **kw)
    if check and out.returncode:
        raise SystemExit(f"{cmd[:5]}：{out.stderr[-600:]}")
    return out.stdout.strip()


# ---- JumpServer ----
token = None


def jms(method, path, body=None, org="00000000-0000-0000-0000-000000000002"):
    c = http.client.HTTPSConnection("127.0.0.1", bastion.port or 443, context=TLS, timeout=30)
    headers = {"Host": bastion.netloc, "Content-Type": "application/json", "Accept": "application/json", "X-JMS-ORG": org, "Referer": args.bastion + "/"}
    if token:
        headers["Authorization"] = "Bearer " + token
    c.request(method, path, json.dumps(body) if body is not None else None, headers)
    resp = c.getresponse()
    raw = resp.read()
    data = json.loads(raw) if raw else None
    if resp.status >= 300:
        raise SystemExit(f"JumpServer {method} {path} {resp.status}：{raw[:400]}")
    return data


def django(script):
    """在 JumpServer 容器中执行：设置验证码密钥、签发 AccessKey 与系统参数，这些没有对应的管理接口。"""
    env = r'p=$(pgrep -f gunicorn | head -1); while IFS= read -r -d "" l; do case "$l" in PATH=*|HOME=*|PWD=*) ;; *) export "$l";; esac; done < /proc/$p/environ; '
    return sh("docker", "exec", "-i", args.container, "bash", "-c", env + "cd /opt/jumpserver/apps; cat > /tmp/s.py; $(ls -d /opt/jumpserver/.venv/bin/python /opt/py3/bin/python 2>/dev/null | head -1) manage.py shell -c 'exec(open(\"/tmp/s.py\").read())' 2>/dev/null",
              input=script)


def prepare_bastion():
    global token
    token = jms("POST", "/api/v1/authentication/auth/", {"username": "admin", "password": args.admin_password})["token"]
    zero = "00000000-0000-0000-0000-00000000000"
    first = lambda path: (lambda rows: rows[0]["id"] if rows else None)(jms("GET", path))
    # 接口账号只有五项权限，不能读取设备密码与系统设置。
    page = jms("GET", "/api/v1/rbac/permissions/?limit=3000")
    codes = {x["codename"]: x["id"] for x in (page["results"] if isinstance(page, dict) else page)}
    role = next((x["id"] for x in jms("GET", "/api/v1/rbac/system-roles/") if x["name"] == "LiteMon"), None) or jms("POST", "/api/v1/rbac/system-roles/", {
        "name": "LiteMon", "scope": "system", "permissions": [codes[k] for k in ("view_asset", "view_user", "view_userassets", "view_session", "terminate_session")]})["id"]

    def user(name, password, system, orgs):
        return first(f"/api/v1/users/users/?username={name}") or jms("POST", "/api/v1/users/users/", {
            "name": name, "username": name, "email": f"{name}@example.com", "password_strategy": "custom", "password": password, "need_update_password": False,
            "system_roles": [system], "org_roles": orgs})["id"]
    user("litemon-api", "Api-Account-2026", role, [])
    person = user(USER, PASSWORD, zero + "3", [zero + "7"])
    root = next(n for n in jms("GET", "/api/v1/assets/nodes/children/tree/"))["meta"]["data"]["id"]
    assets = {}
    for name in (OLD, NEW):
        assets[name] = first(f"/api/v1/assets/assets/?name={name}") or jms("POST", "/api/v1/assets/hosts/", {
            "name": name, "address": name, "platform": 1, "nodes": [root], "protocols": [{"name": "ssh", "port": 22}],
            "accounts": [{"name": n, "username": n, "secret_type": "password", "secret": f"{n}-Device-2026", "privileged": n == "root", "is_active": True, "push_now": False} for n in ("ops", "root")]})["id"]
    perm = first("/api/v1/perms/asset-permissions/?name=litemon-e2e")
    body = {"name": "litemon-e2e", "users": [person], "assets": list(assets.values()), "accounts": ["ops"], "protocols": ["all"], "actions": ["connect", "copy", "paste"], "is_active": True}
    jms("PUT", f"/api/v1/perms/asset-permissions/{perm}/", body) if perm else jms("POST", "/api/v1/perms/asset-permissions/", body)
    out = django(f"""
from users.models import User
u = User.objects.get(username="{USER}"); u.mfa_level = 1; u.otp_secret_key = "{OTP}"; u.save()
k = User.objects.get(username="litemon-api"); k = k.access_keys.first() or k.create_access_key(); print("KEY", k.id, k.secret)
""")
    _, key, value = next(line for line in out.splitlines() if line.startswith("KEY")).split()
    return assets, f"{key}:{value}"


def set_idle(minutes):
    jms("PATCH", "/api/v1/settings/setting/?category=security_session", {"SECURITY_MAX_IDLE_TIME": minutes})


# ---- 面板配置 ----
config, credentials = DEPLOY / "config", DEPLOY / "secrets/operations"
saved = {}


def write(path, text):
    if path not in saved:
        saved[path] = path.read_text() if path.exists() else None
    path.write_text(text)
    path.chmod(0o644)


def allow(*actions, **more):
    grants = [{"id": f"OPS-{RUN}", "user": USER, "actions": list(actions), "groups": ["旧固件", "VPS"], "expiresAt": "2099-01-01T00:00:00Z", **more}] if actions else []
    write(config / "operations.json", json.dumps({"terminal": {"enabled": True, "bastion": args.bastion, "ca": "bastion-ca.pem"}, "grants": grants}))


# ---- 设备 ----
work = pathlib.Path(tempfile.mkdtemp(prefix="terminal-device-"))


def start_devices(old_id):
    """旧设备运行旧版采集器；对照设备只有 OpenSSH，没有接入监控。"""
    made = json.loads(sh("docker", "compose", "run", "--rm", "--no-deps", "-T", "provision", "device", "--id", old_id, "--name", f"旧设备 {RUN}", "--group", "旧固件", "--gateway", "gw-01", cwd=DEPLOY))
    registry = DEPLOY / "secrets/registry/registry.json"
    data = json.loads(registry.read_text())
    data["devices"].append(made["registry"])
    write(registry, json.dumps(data))
    box = sh("docker", "create", f"litemon/edge:{args.old_version}")
    sh("docker", "cp", f"{box}:/usr/share/nginx/collector/x86_64/litemon-collector", str(work / "collector"))
    sh("docker", "rm", box)
    (work / "litemon.conf").write_text(re.sub("gateway=.*", f"gateway={gateway_ip()}:8460", made["config"]))
    for name, command in ((OLD, "cp /w/collector /c; chmod 755 /c; cp /w/litemon.conf /etc/; chmod 600 /etc/litemon.conf; dropbearkey -t rsa -f /etc/dropbear/rsa >/dev/null; "
                                "/c -c /etc/litemon.conf & exec dropbear -F -E -d /etc/dropbear/none -r /etc/dropbear/rsa -p 22"), (NEW, "exec /usr/sbin/sshd -D -e")):
        sh("docker", "rm", "-f", name, check=False)
        sh("docker", "run", "-d", "--name", name, "--network", args.network, "-v", f"{work}:/w:ro", "litemon/test-device", "sh", "-c",
           "echo ops:ops-Device-2026 | chpasswd 2>/dev/null; echo root:root-Device-2026 | chpasswd 2>/dev/null; " + command)
    sh("docker", "network", "connect", "litemon_collect", OLD)


def gateway_ip():
    networks = json.loads(sh("docker", "inspect", "-f", "{{json .NetworkSettings.Networks}}", sh("docker", "compose", "ps", "-q", "gateway", cwd=DEPLOY)))
    return networks["litemon_collect"]["IPAddress"]


def on_device(name, command):
    return sh("docker", "exec", name, "sh", "-c", command, check=False)


# ---- 浏览器 ----
class Browser:
    def __init__(self):
        options = {"panel": f"https://panel.test:{PANEL.port}", "bastion": args.bastion, "shots": str(args.shots)}
        self.p = subprocess.Popen(["node", ROOT / "tests/e2e/terminal.mjs", json.dumps(options)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                                  env={**os.environ, "NO_PROXY": "*", "no_proxy": "*"})

    def __call__(self, run, **options):
        self.p.stdin.write(json.dumps({"run": run, **options}) + "\n")
        self.p.stdin.flush()
        out = json.loads(self.p.stdout.readline())
        if not out["ok"]:
            raise SystemExit(f"浏览器 {run}：{out['error']}（截图在 {args.shots}）")
        return out


args.shots.mkdir(parents=True, exist_ok=True)
old_id = f"term-{RUN}"
browser = None
try:
    assets, credential = prepare_bastion()
    set_idle(30)
    write(config / "bastion-ca.pem", args.ca.read_text())
    credentials.mkdir(exist_ok=True)
    write(credentials / "bastion", credential + "\n")
    allow("terminal")
    start_devices(old_id)
    ad = admin()
    detail = lambda: ad.get(f"/operations/devices/{old_id}")[1]
    missing = lambda: [c["code"] for c in detail()["checks"] if not c["ok"]]
    online, took = wait(lambda: ad.get(f"/nodes/{old_id}")[0] == 200 and ad.get(f"/nodes/{old_id}")[1]["state"] == "online", 150, 3)
    r.check(f"旧设备用 {args.old_version} 采集器上报，版本未知", online and ad.get(f"/nodes/{old_id}")[1]["probeVersion"] is None, f"{took} 秒")
    ready, _ = wait(lambda: detail()["features"]["terminal"]["status"] == "ok" and detail()["bootId"], 60, 3)
    r.check("堡垒机已接通，旧采集器带有开机标识", ready, detail()["features"])
    base = f"/operations/devices/{old_id}"
    r.check("没有登记时终端状态为未知", detail()["device"]["terminal"]["state"] == "unknown" and "bound" in missing())
    found = ad.get(f"/operations/assets?q={OLD}")[1]["items"]
    r.check("可以查到堡垒机资产，应答不含地址与密码", [a["id"] for a in found] == [assets[OLD]] and set(found[0]) == {"id", "name", "platform", "ssh"})
    r.check("绑定资产", ad.post(base + "/terminal", {"service": "dropbear", "assetId": assets[OLD]})[0] == 200 and detail()["device"]["terminal"]["state"] == "unverified")
    code, body = ad.post(base + "/sessions", {"ticket": "OPS-1"})
    r.check("未核验时不能打开", code == 403 and "还没有确认" in body["error"]["message"])
    code, body = ad.post(base + "/terminal/verify", {"bootId": "f" * 32})
    r.check("开机标识不一致时拒绝核验", code == 409 and "不一致" in body["error"]["message"])
    boot = on_device(OLD, "su ops -c 'cat /proc/sys/kernel/random/boot_id'")
    code, body = ad.post(base + "/terminal/verify", {"bootId": boot})
    r.check("普通账号读出的开机标识与上报一致，核验通过", code == 200 and missing() == [], missing() or "")

    browser = Browser()
    browser("login", user="panel-admin", password=secret("panel_admin_password"))
    opened = browser("open", name=f"旧设备 {RUN}", ticket=f"OPS-{RUN}")
    r.check("从设备列表打开堡垒机，地址不含凭据", opened["opener"] and urllib.parse.urlsplit(opened["url"]).netloc == bastion.netloc and credential.split(":")[1] not in opened["url"], opened["url"].split("?")[0])
    browser("signIn", tab=0, user=USER, password=PASSWORD, secret=OTP)
    seen = browser("connect", tab=0)
    browser("type", tab=0, text="id -un > /tmp/who; stty size > /tmp/size; uname -r >> /tmp/who")
    r.check("经 MFA 登录后进入旧设备，身份为普通账号", on_device(OLD, "head -1 /tmp/who") == "ops", seen["accounts"])
    r.check("设备上的 SSH 服务是 2011 年的 Dropbear", "0.53.1" in on_device(OLD, "dropbear -h 2>&1 | head -1"))
    r.check("普通账号读不到采集器密钥", "Permission denied" in on_device(OLD, "su ops -c 'cat /etc/litemon.conf' 2>&1"))
    browser("shot", tab=0, name="terminal")
    small = on_device(OLD, "cat /tmp/size")
    browser("resize", tab=0, width=900, height=500)
    browser("type", tab=0, text="stty size > /tmp/size2")
    r.check("窗口缩放同步到设备", small and small != on_device(OLD, "cat /tmp/size2"), f"{small} → {on_device(OLD, 'cat /tmp/size2')}")
    browser("paste", tab=0, text="echo 粘贴-Paste-123 > /tmp/pasted")
    r.check("粘贴（含中文）", on_device(OLD, "cat /tmp/pasted") == "粘贴-Paste-123")
    browser("again", url=opened["url"])
    browser("connect", tab=1)
    live, took = wait(lambda: detail()["sessions"][0]["state"] == "connected" and detail()["sessions"][0]["count"] == 2, 30, 1)
    r.check("面板显示已连接，两个标签页分别计数", live, f"{took} 秒")
    text = browser("dialog", name=f"旧设备 {RUN}")["text"]
    browser("shot", name="dialog")
    r.check("面板分别显示入口、设备服务、账号权限与会话", all(x in text for x in ("已开启", "可用", "已具备", "已连接 1 个", "2 个窗口")), text.replace("\n", " ")[:160])
    r.check("浏览器存储中没有终端信息", not re.search(r"jms|asset|OPS-|term-", browser("storage")["text"]))

    started = time.monotonic()
    allow()
    gone, _ = wait(lambda: "ops" not in on_device(OLD, "ps -o user,comm | grep -w ops"), 60, 0.5)
    killed = round(time.monotonic() - started, 1)
    ended, _ = wait(lambda: detail()["sessions"][0]["state"] == "ended", 30, 1)
    r.check("撤销授权后，两个窗口的会话都被终止", gone and ended and detail()["sessions"][0]["reason"] == "grant_revoked", f"设备上的登录在 {killed} 秒后消失")
    browser("shot", tab=0, name="revoked")
    code, body = ad.post(base + "/sessions", {"ticket": ""})
    r.check("撤权后不能再打开", code == 403 and missing()[0] == "grant")

    allow("terminal")
    set_idle(1)
    time.sleep(3)
    opened = browser("open", name=f"旧设备 {RUN}", ticket="")
    browser("connect", tab=2)
    r.check("再次授权后可重新连接", wait(lambda: detail()["sessions"][0]["state"] == "connected", 30, 1)[0])
    idle, took = wait(lambda: detail()["sessions"][0]["state"] == "ended", 200, 3)
    r.check("空闲超时后自动断开", idle and detail()["sessions"][0]["reason"] == "closed", f"堡垒机设为 1 分钟，{took} 秒后面板显示已结束")
    set_idle(30)

    opened = browser("open", name=f"旧设备 {RUN}", ticket="")
    browser("connect", tab=3)
    wait(lambda: detail()["sessions"][0]["state"] == "connected", 30, 1)
    session = detail()["sessions"][0]["id"]
    started = time.monotonic()
    code, _ = ad.post(f"/operations/sessions/{session}/end")
    ended, _ = wait(lambda: detail()["sessions"][0]["state"] == "ended", 30, 0.5)
    r.check("在面板上主动结束", code == 200 and ended and detail()["sessions"][0]["reason"] == "ended_in_panel", f"{round(time.monotonic() - started, 1)} 秒")

    # 堡垒机把 root 授权给该用户时，面板拒绝。
    perm = jms("GET", "/api/v1/perms/asset-permissions/?name=litemon-e2e")[0]["id"]
    jms("PATCH", f"/api/v1/perms/asset-permissions/{perm}/", {"accounts": ["@ALL"]})
    r.check("堡垒机放开 root 时面板拒绝", missing() == ["account"] and ad.post(base + "/sessions", {})[0] == 403, missing())
    jms("PATCH", f"/api/v1/perms/asset-permissions/{perm}/", {"accounts": ["ops"]})
    jms("PATCH", f"/api/v1/users/users/{jms('GET', '/api/v1/users/users/?username=' + USER)[0]['id']}/", {"mfa_level": 0})
    r.check("关闭 MFA 后面板拒绝", missing() == ["mfa"], missing())
    jms("PATCH", f"/api/v1/users/users/{jms('GET', '/api/v1/users/users/?username=' + USER)[0]['id']}/", {"mfa_level": 1})
    asset = jms("GET", f"/api/v1/assets/hosts/{assets[OLD]}/")
    jms("PATCH", f"/api/v1/assets/hosts/{assets[OLD]}/", {"address": NEW})
    r.check("资产改为指向别的机器后，核验自动失效", "verified" in missing() and detail()["device"]["terminal"]["asset"]["issue"] == "asset_changed")
    jms("PATCH", f"/api/v1/assets/hosts/{assets[OLD]}/", {"address": asset["address"]})

    viewer, password = f"tv-{RUN}", "Visitor-Pass-2026"
    compose("run", "--rm", "--no-deps", "-T", "provision", "viewer", "--name", viewer, "--groups", "旧固件", input=password.encode())
    v = Client()
    v.login(viewer, password)
    r.check("只读用户看不到入口，接口返回 404", v.get(f"/nodes/{old_id}")[0] == 200 and v.get(base)[0] == 404 and v.post(base + "/sessions", {})[0] == 404)

    sh("docker", "pause", args.container)
    try:
        down, took = wait(lambda: detail()["features"]["terminal"]["status"] == "unavailable", 60, 2)
        code, body = ad.post(base + "/sessions", {})
        nodes = ad.get("/nodes?limit=100")
        r.check("堡垒机停止时只有终端不可用", down and code in (403, 503) and nodes[0] == 200 and any(n["id"] == old_id and n["state"] == "online" for n in nodes[1]["items"]), f"{took} 秒后显示不可用")
    finally:
        sh("docker", "unpause", args.container)
    back, took = wait(lambda: detail()["features"]["terminal"]["status"] == "ok", 90, 2)
    r.check("堡垒机恢复后自动恢复", back, f"{took} 秒")

    events = {(e["event"], e["result"], e["ticket"]) for e in ad.get("/admin/audit")[1]["items"] if e["target"] == old_id}
    expected = {("terminal.register", "success", ""), ("terminal.verify", "failed", ""), ("terminal.verify", "success", ""), ("terminal.open", "denied", "OPS-1"), ("terminal.open", "success", f"OPS-{RUN}"),
                ("terminal.connect", "success", f"OPS-{RUN}"), ("terminal.terminate", "requested", f"OPS-{RUN}"), ("terminal.end", "success", f"OPS-{RUN}"), ("terminal.close", "success", "")}
    r.check("审计记录完整，与面板的其他记录一起显示", expected <= events, sorted(expected - events) or "")
    logs = compose("logs", "--no-log-prefix", "--since", "20m", "operations", "identity", "edge").stdout.decode()
    r.check("日志不含凭据", credential.split(":")[1] not in logs and PASSWORD not in logs and "ops-Device-2026" not in logs)
finally:
    admin().post(f"/admin/devices/{old_id}/revoke", {"reason": "测试结束"})
    if browser:
        browser.p.stdin.write('{"run":"close"}\n')
        browser.p.stdin.close()
        browser.p.wait(20)
    for path, text in saved.items():
        path.unlink(missing_ok=True) if text is None else path.write_text(text)
    for name in (OLD, NEW):
        sh("docker", "rm", "-f", name, check=False)
    shutil.rmtree(work, ignore_errors=True)
    print(f"截图在 {args.shots}")
r.finish()
