"""访问 Compose 部署的公共工具。只使用标准库，全部请求都经过正式入口。

环境变量：LITEMON_DEPLOY（部署目录，默认为本仓库的 deploy）、PANEL_URL（默认读取 .env 的端口）、ZABBIX_URL、TRAPPER。
仅用于预发布环境：脚本会登记和撤销设备，并且不校验自签名证书。
"""
import http.client
import json
import os
import pathlib
import socket
import ssl
import struct
import subprocess
import threading
import time
import urllib.parse
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[2]
DEPLOY = pathlib.Path(os.environ.get("LITEMON_DEPLOY", ROOT / "deploy"))
ENV = dict(line.split("=", 1) for line in (DEPLOY / ".env").read_text().splitlines() if "=" in line and line[0] != "#")
PANEL = urllib.parse.urlsplit(os.environ.get("PANEL_URL", f"https://127.0.0.1:{ENV['EDGE_PORT']}"))
ZABBIX = os.environ.get("ZABBIX_URL", f"http://127.0.0.1:{ENV['MANAGE_PORT']}/api_jsonrpc.php")
TRAPPER = os.environ.get("TRAPPER", "127.0.0.1:10051")
TLS = ssl.create_default_context()
TLS.check_hostname, TLS.verify_mode = False, ssl.CERT_NONE


def secret(name):
    return (DEPLOY / "secrets" / name).read_text().strip()


def compose(*args, **kw):
    kw.setdefault("check", True)
    return subprocess.run(["docker", "compose", *args], cwd=DEPLOY, capture_output=True, **kw)


def fake_dns(address, name, answer):
    """在 address:53 提供测试用的域名解析：name 指向 answer，其他名称答复不存在。需要 root。"""
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind((address, 53))
    question = b"".join(bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\0\0\x01\0\x01"

    def serve():
        while True:
            query, peer = sock.recvfrom(512)
            if query[12:].lower() == question:
                record = b"\xc0\x0c\0\x01\0\x01\0\0\0\x3c\0\x04" + socket.inet_aton(answer)
                sock.sendto(query[:2] + b"\x81\x80\0\x01\0\x01\0\0\0\0" + query[12:] + record, peer)
            else:
                sock.sendto(query[:2] + b"\x81\x83\0\x01\0\0\0\0\0\0" + query[12:], peer)

    threading.Thread(target=serve, daemon=True).start()


class Client:
    """保持一个 HTTPS 连接的面板用户。"""

    def __init__(self, timeout=45):
        self.cookie = self.csrf = self.conn = None
        self.timeout = timeout

    def request(self, method, path, body=None, csrf=True, headers=None):
        send = {"Sec-Fetch-Site": "same-origin"}
        if self.cookie:
            send["Cookie"] = self.cookie
        data = None
        if method == "POST":
            data = json.dumps(body or {})
            send["Content-Type"] = "application/json"
            if csrf and self.csrf:
                send["X-CSRF-Token"] = self.csrf
        send.update(headers or {})
        for attempt in (0, 1):
            fresh = self.conn is None
            if fresh:
                self.conn = http.client.HTTPSConnection(PANEL.hostname, PANEL.port or 443, timeout=self.timeout, context=TLS)
            try:
                self.conn.request(method, "/api/v1" + path, data, send)
                resp = self.conn.getresponse()
                raw = resp.read()
                break
            except (http.client.HTTPException, OSError):
                self.conn = None
                if fresh or attempt:  # 只在复用的连接失效时重试一次
                    raise
        if resp.getheader("Set-Cookie"):
            self.set_cookie = resp.getheader("Set-Cookie")
            self.cookie = self.set_cookie.split(";")[0]
        return resp.status, json.loads(raw) if raw and "json" in resp.getheader("Content-Type", "") else None

    def get(self, path, **kw):
        return self.request("GET", path, **kw)

    def post(self, path, body=None, **kw):
        return self.request("POST", path, body, **kw)

    def login(self, user, password):
        code, body = self.post("/auth/login", {"username": user, "password": password})
        if code == 200:
            self.csrf = body["csrfToken"]
        return code, body


class Assistant:
    """最小的 MCP 客户端。"""

    def __init__(self, key):
        self.key = key

    def rpc(self, method, params=None, note=False):
        conn = http.client.HTTPSConnection(PANEL.hostname, PANEL.port or 443, timeout=45, context=TLS)
        body = {"jsonrpc": "2.0", "method": method, "params": params or {}} | ({} if note else {"id": 1})
        conn.request("POST", "/mcp", json.dumps(body), {"Authorization": f"Bearer {self.key}", "Content-Type": "application/json",
                                                       "Accept": "application/json, text/event-stream"})
        resp = conn.getresponse()
        raw = resp.read()
        return resp.status, json.loads(raw) if raw else None

    def tool(self, name, /, **arguments):
        code, body = self.rpc("tools/call", {"name": name, "arguments": arguments})
        if code != 200 or "error" in body:
            return {"error": body}
        result = body["result"]
        return {"error": result["content"][0]["text"]} if result.get("isError") else result["structuredContent"]

    def tools(self):
        return [t["name"] for t in self.rpc("tools/list")[1]["result"]["tools"]]


def admin():
    client = Client()
    code, body = client.login(ENV.get("PANEL_ADMIN_USER", "panel-admin"), secret("panel_admin_password"))
    assert code == 200, body
    return client


def zabbix(method, params, token=None):
    headers = {"Content-Type": "application/json-rpc"}
    if token:
        headers["Authorization"] = "Bearer " + token
    body = json.dumps({"jsonrpc": "2.0", "method": method, "params": params, "id": 1}).encode()
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    data = json.loads(opener.open(urllib.request.Request(ZABBIX, body, headers), timeout=60).read())
    if "error" in data:
        raise RuntimeError(f"{method}: {data['error']['data']}")
    return data["result"]


def super_token():
    return zabbix("user.login", {"username": "Admin", "password": secret("zabbix_admin_password")})


def trapper(data=None, request="sender data", **extra):
    """以 Zabbix trapper 协议写入。"""
    body = {"request": request, **extra}
    if data is not None:
        body["data"] = data
    raw = json.dumps(body).encode()
    host, port = TRAPPER.rsplit(":", 1)
    with socket.create_connection((host, int(port)), 15) as s:
        s.sendall(b"ZBXD\x01" + struct.pack("<II", len(raw), 0) + raw)
        reply = b""
        while chunk := s.recv(65536):
            reply += chunk
    return json.loads(reply[13:])


def sample(host, clock=None, **values):
    """一台设备的一次采样。"""
    metrics = {"cpu.pct": 11.2, "mem.pct": 56.8, "mem.estimated": 1, "disk.pct": 42, "disk.avail": 123456789,
               "disk.state": 0, "disk.mount": "/data", "net.rx": 82400, "net.tx": 9600, "uptime": 86400, "heartbeat": 1}
    metrics.update({k.replace("_", "."): v for k, v in values.items()})
    clock = clock or int(time.time())
    return [{"host": host, "key": "lm." + k, "value": str(v), "clock": clock} for k, v in metrics.items() if v is not None]


def wait(check, timeout=30, step=1.0):
    """等待条件成立，返回 (结果, 用时)。超时返回最后一次结果。"""
    started = time.monotonic()
    while True:
        result = check()
        elapsed = time.monotonic() - started
        if result or elapsed > timeout:
            return result, round(elapsed, 1)
        time.sleep(step)


def approve(client, ids, name, group, gateway="", verified=False):
    """模拟设备首次出现并由管理员审核。name 为 id -> 别名 的函数。"""
    for i in ids:
        trapper(request="active checks", host=i, host_metadata="litemon-collector")
    pending = lambda: {d["id"] for d in client.get("/admin/devices")[1]["items"] if d["status"] == "pending"} >= set(ids)
    found, _ = wait(pending, 60)
    assert found, "设备没有进入待审核"
    for i in ids:
        code, body = client.post(f"/admin/devices/{i}/approve",
                                 {"name": name(i), "groupId": group, "gateway": gateway, "verified": verified})
        assert code == 200, body


class Report:
    def __init__(self):
        self.passed, self.failed = 0, []

    def check(self, name, ok, detail=""):
        if ok:
            self.passed += 1
        else:
            self.failed.append(name)
        print(("通过  " if ok else "失败  ") + name + (f"  {detail}" if detail != "" else ""), flush=True)

    def finish(self):
        print(f"合计：通过 {self.passed}，失败 {len(self.failed)}")
        raise SystemExit(1 if self.failed else 0)
