#!/usr/bin/env python3
"""用运行中服务的真实响应核对 docs/openapi.yaml。需要 pip install pyyaml jsonschema。"""
import pathlib
import time

import yaml
from jsonschema import Draft202012Validator, FormatChecker

from stack import Client, Report, admin, approve, wait

doc = yaml.safe_load((pathlib.Path(__file__).resolve().parents[2] / "docs/openapi.yaml").read_text())
r = Report()
ad = admin()


def strict(s):
    """文档未列出的字段也视为不一致。"""
    if isinstance(s, dict):
        s = {k: strict(v) for k, v in s.items()}
        if "properties" in s:
            s["additionalProperties"] = False
    elif isinstance(s, list):
        s = [strict(v) for v in s]
    return s


def merged(s):
    """展开 allOf，使未知字段检查对合并后的整体生效。"""
    if "allOf" not in s:
        return s
    parts = [doc["components"]["schemas"][p["$ref"].rsplit("/", 1)[1]] if "$ref" in p else p for p in s["allOf"]]
    return {"type": "object", "required": sum((p["required"] for p in parts), []), "properties": {k: v for p in parts for k, v in p["properties"].items()}}


schemas = {k: strict(merged(v)) for k, v in doc["components"]["schemas"].items()}


def check(name, path, actual, client=ad, want=200):
    code, body = client.get(actual)
    spec = doc["paths"][path]["get"]["responses"]
    schema = spec["200"]["content"]["application/json"]["schema"] if want == 200 else {"$ref": "#/components/schemas/Error"}
    errors = list(Draft202012Validator({**strict(schema), "components": {"schemas": schemas}}, format_checker=FormatChecker()).iter_errors(body))
    documented = str(want) in spec
    r.check(name, code == want and documented and not errors, "; ".join(f"{'/'.join(map(str, e.path))}: {e.message[:120]}" for e in errors[:3]) or ("" if code == want else code))


terminal = ad.get("/operations/devices")[1]["features"]["terminal"]["status"] == "ok"  # 没有堡垒机时资产查询应答 503
node = time.strftime("contract-%H%M%S")
approve(ad, [node], lambda i: i, next(g["id"] for g in ad.get("/session")[1]["groups"] if g["name"] == "VPS"), "")
wait(lambda: all(ad.get(f"{p}/{node}")[0] == 200 for p in ("/nodes", "/operations/devices")), 30)  # 两个服务各有缓存
code, task = ad.post("/operations/diagnostics", {"operation": "disk", "deviceIds": [node]})
r.check("提交诊断", code == 201, task if code != 201 else "")
for path in doc["paths"]:
    spec = doc["paths"][path].get("get")
    if spec and "application/json" in spec["responses"]["200"]["content"]:
        target = task["id"] if "/tasks/" in path else node
        check(path, path, path.replace("{id}", target) + ("?range=1h&metrics=cpuPct,memPct" if path.endswith("history") else ""), want=503 if path == "/operations/assets" and not terminal else 200)
check("未登录", "/nodes", "/nodes", Client(), 401)
check("设备不存在", "/nodes/{id}", "/nodes/none", ad, 404)
check("参数无效", "/nodes", "/nodes?limit=x", ad, 400)
ad.post(f"/admin/devices/{node}/revoke", {"reason": "测试结束"})
r.finish()
