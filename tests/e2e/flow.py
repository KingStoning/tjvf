#!/usr/bin/env python3
"""端到端验收：登录、接入审核、数据刷新、越权、维护期、运维入口、撤权与审计。约一分钟。"""
import json
import time

from stack import (DEPLOY, Client, Report, admin, approve, compose, sample, secret, super_token, trapper, wait, zabbix)

r = Report()
run = time.strftime("%H%M%S")
old, vps = [f"e2e-{run}-{i}" for i in range(1, 4)], f"e2e-{run}-vps"
viewer_name, viewer_password = f"viewer-{run}", "Visitor-Pass-2026"

nobody = Client()
r.check("未登录不能读取", all(nobody.get(p)[0] == 401 for p in ("/nodes", "/alerts", "/admin/devices")))
code, body = nobody.login("panel-admin", "wrong")
r.check("错误密码被拒", code == 401 and body["error"]["code"] == "invalid_credentials")

ad = admin()
code, session = ad.get("/session")
groups = {g["name"]: g["id"] for g in session["groups"]}
r.check("管理员登录", session["user"]["role"] == "admin")
r.check("Cookie 属性", all(x in ad.set_cookie for x in ("__Host-", "HttpOnly", "Secure", "SameSite=Strict")))

approve(ad, old, lambda i: f"旧机 {i[4:]}", groups["旧固件"], "gw-01", False)
approve(ad, [vps], lambda i: f"云主机 {run}", groups["VPS"])
mine = lambda c: {n["id"]: n for n in c.get("/nodes")[1]["items"] if n["id"].startswith(f"e2e-{run}")}
seen, _ = wait(lambda: len(mine(ad)) == 4, 30)
r.check("审核后可见，状态为待接入", seen and all(n["state"] == "pending" and n["cpuPct"] is None for n in mine(ad).values()))
r.check("重复审核被拒", ad.post(f"/admin/devices/{vps}/approve", {"name": "x", "groupId": groups["VPS"], "gateway": "", "verified": True})[0] == 409)

started = time.monotonic()
def push():
    trapper([{"host": "gw-01", "key": "lm.gw.heartbeat", "value": "1"}] + [v for i in [*old, vps] for v in sample(i)])
    return all(n["state"] == "online" and n["rxBps"] == 82400 for n in mine(ad).values())
online, took = wait(push, 60, 3)
node = mine(ad)[old[0]]
r.check("上报后转为正常并显示指标", online and node["cpuPct"] == 11.2 and node["memEstimated"] and node["diskMount"] == "/data", f"{took} 秒")
code, body = ad.get(f"/nodes/{old[0]}/history?range=1h&metrics=cpuPct,rxBps")
r.check("历史曲线", code == 200 and any(p[1] == 11.2 for p in body["series"][0]["points"]))

made = compose("run", "--rm", "--no-deps", "-T", "provision", "viewer", "--name", viewer_name, "--groups", "VPS",
               input=f"{viewer_password}\n".encode(), check=False)
r.check("创建访客", made.returncode == 0, made.stderr.decode()[-200:] if made.returncode else "")
v = Client()
code, body = v.login(viewer_name, viewer_password)
r.check("访客登录，只见授权分组", code == 200 and body["user"]["role"] == "viewer" and [g["name"] for g in body["groups"]] == ["VPS"])
r.check("访客列表不含其他分组", all(n["groups"][0]["name"] == "VPS" for n in v.get("/nodes")[1]["items"]))
r.check("越权与不存在返回相同的 404", v.get(f"/nodes/{old[0]}") == v.get("/nodes/none") and v.get("/nodes/none")[0] == 404)
r.check("越权历史 404", v.get(f"/nodes/{old[0]}/history?range=1h&metrics=cpuPct")[0] == 404)
r.check("访客访问管理接口 404", all(v.get("/admin/" + p)[0] == 404 for p in ("devices", "maintenance", "audit")))
r.check("访客不能撤销设备", v.post(f"/admin/devices/{vps}/revoke", {"reason": "x"})[0] == 404)
revoke = f"/admin/devices/{old[0]}/revoke"
r.check("缺少 CSRF 令牌被拒", ad.post(revoke, {"reason": "x"}, csrf=False)[0] == 403)
r.check("跨站请求被拒", ad.post(revoke, {"reason": "x"}, headers={"Sec-Fetch-Site": "cross-site"})[0] == 403)
forged = Client()
forged.cookie = v.cookie[:-4] + "AAAA"
r.check("被篡改的会话无效", forged.get("/nodes")[0] == 401)

code, body = ad.post("/admin/maintenance", {"nodeIds": [old[1]], "durationMin": 30, "reason": "更换电源"})
r.check("建立维护期", code == 200)
period = ad.get("/admin/maintenance")[1]["items"][0]
r.check("提前结束维护期", ad.post(f"/admin/maintenance/{period['id']}/end")[0] == 200)

token = super_token()
user = zabbix("user.get", {"filter": {"username": [viewer_name]}, "output": ["userid"]}, token)[0]["userid"]
gid = lambda name: zabbix("usergroup.get", {"filter": {"name": [name]}, "output": ["usrgrpid"]}, token)[0]["usrgrpid"]

# 运维入口：未配置、未核验、已授权、已过期四种情况。
policy = DEPLOY / "config" / "ops-policy.json"
assert not policy.exists(), "已有运维入口配置，为避免覆盖，请在预发布环境运行"
ops = f"/ops/nodes/{old[0]}"
r.check("未配置时没有运维入口", ad.get(ops)[1] == {"available": False} and ad.post(ops + "/sessions", {"ticket": "OPS-1"})[0] == 403)
try:
    def grant(expires):
        policy.write_text(json.dumps({"portalUrl": "https://bastion.example.com/?asset={nodeId}&audit={auditId}", "grants": [
            {"user": u, "nodes": [], "groups": ["旧固件", "VPS"], "expiresAt": expires} for u in ("panel-admin", viewer_name)]}))
        policy.chmod(0o644)
    grant("2099-01-01T00:00:00Z")
    r.check("未核验旧机被拒", ad.post(ops + "/sessions", {"ticket": "OPS-1"})[0] == 403)
    host = zabbix("host.get", {"filter": {"host": [old[0]]}, "selectTags": ["tag", "value"], "output": ["hostid"]}, token)[0]
    tags = [t for t in host["tags"] if t["tag"] != "verified"] + [{"tag": "verified", "value": "yes"}]
    zabbix("host.update", {"hostid": host["hostid"], "tags": tags}, token)
    opened, _ = wait(lambda: ad.get(ops)[1]["available"], 30)
    code, body = ad.post(ops + "/sessions", {"ticket": "OPS-1"})
    r.check("核验并授权后给出外部地址", opened and code == 201 and body["url"].startswith("https://bastion.example.com/") and body["auditId"] in body["url"], body if code != 201 else "")
    zabbix("user.update", {"userid": user, "usrgrps": [{"usrgrpid": gid(n)} for n in ("面板 访客 VPS", "面板 访客 旧固件")]}, token)
    r.check("只读用户即使在名单中也被拒", v.get(ops) == (200, {"available": False}) and v.post(ops + "/sessions", {"ticket": "OPS-1"})[0] == 403)
    grant("2020-01-01T00:00:00Z")
    r.check("授权到期立即失效", ad.get(ops)[1] == {"available": False} and ad.post(ops + "/sessions", {"ticket": "OPS-1"})[0] == 403)
finally:
    policy.unlink(missing_ok=True)

r.check("调整分组", ad.post(f"/admin/devices/{old[2]}/group", {"groupId": groups["新固件"]})[0] == 200)
r.check("撤销设备", ad.post(f"/admin/devices/{old[2]}/revoke", {"reason": "退役"})[0] == 200)
rejected = trapper(sample(old[2]))
r.check("撤销后写入被拒", wait(lambda: "failed: 11" in trapper(sample(old[2]))["info"], 30, 3)[0], rejected["info"])
events = ad.get("/admin/audit")[1]["items"]
found = {(e["event"], e["result"]) for e in events}
expected = {(e, "success") for e in ("device.approve", "device.group", "device.revoke", "maintenance.create", "maintenance.end", "ops.open")} | {("ops.open", "denied")}
r.check("审计记录包含成功与拒绝", expected <= found, expected - found or "")

# 撤权在下一次请求生效。
zabbix("user.update", {"userid": user, "usrgrps": [{"usrgrpid": gid("面板 访客 旧固件")}]}, token)
r.check("改组后下一次请求即生效", all(n["groups"][0]["name"] == "旧固件" for n in v.get("/nodes")[1]["items"]) and v.get(f"/nodes/{vps}")[0] == 404)
zabbix("user.update", {"userid": user, "usrgrps": [{"usrgrpid": gid("Disabled")}]}, token)
r.check("停用账号后下一次请求 401", v.get("/nodes")[0] == 401)

logs = compose("logs", "--no-log-prefix", "edge", "adapter", "identity").stdout.decode()
leaks = [n for n in ("panel_admin_password", "zabbix_admin_password", "session_key", "postgres_password") if secret(n) in logs]
r.check("日志不含密码、会话与 CSRF 令牌", not leaks and viewer_password not in logs and ad.cookie.split("=", 1)[1] not in logs and ad.csrf not in logs)
verified = compose("run", "--rm", "--no-deps", "-T", "identity", "audit-verify", check=False)
r.check("审计日志完整性核验", verified.returncode == 0, (verified.stdout + verified.stderr).decode().strip()[-120:])

# 清理本次创建的账号与设备。
zabbix("user.delete", [user], token)
for i in [*old[:2], vps]:
    ad.post(f"/admin/devices/{i}/revoke", {"reason": "测试结束"})
r.check("退出后会话失效", ad.post("/auth/logout")[0] == 200 and ad.get("/nodes")[0] == 401)
r.finish()
