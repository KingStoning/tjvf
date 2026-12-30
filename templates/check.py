#!/usr/bin/env python3
"""检查模板导出是否满足约定，不依赖第三方库。

用法：python3 templates/check.py
约定：UUID 不重复；历史保留 7 天、趋势 90 天；面板依赖的指标标签齐全；读取文件内容的监控项仅限开机标识；
不出现远程命令、外部脚本等可执行类型的监控项；宏中没有默认凭据。
"""
import pathlib
import re
import sys

HERE = pathlib.Path(__file__).resolve().parent
VERSION = "7.0"
# 适配层按 metric 标签识别指标，名称见 adapter/internal/node。
REQUIRED = {
    "legacy-collector.yaml": {"heartbeat", "last_report", "cpu_pct", "mem_pct", "mem_estimated", "disk_pct", "disk_avail", "disk_state", "disk_mount", "net_rx", "net_tx", "uptime",
                              "boot_id", "probe", "srcip",
                              "load1", "load5", "load15", "swap_pct", "procs", "tcp_conns", "udp_conns", "temp", "cpu_cores", "mem_total", "disk_total"},
    "linux-agent.yaml": {"heartbeat", "last_report", "cpu_pct", "mem_pct", "disk_pct", "disk_avail", "disk_state", "disk_mount", "net_rx", "net_tx", "uptime",
                         "boot_id", "probe_version", "probe_variant", "probe_os", "probe_arch", "srcip",
                         "load1", "load5", "load15", "swap_pct", "procs", "tcp_conns", "mem_total", "disk_total", "udp_conns", "temp", "cpu_cores"},
    "snmpv3.yaml": {"heartbeat", "last_report", "cpu_pct", "mem_pct", "mem_estimated", "disk_pct", "disk_avail", "disk_state", "disk_mount", "net_rx", "net_tx", "uptime",
                    "load1", "load5", "load15", "swap_pct", "procs", "tcp_conns", "mem_total", "disk_total"},
    "reachability.yaml": {"reachable"},
    "gateway.yaml": {"heartbeat"},
    "center.yaml": {"heartbeat"},
}
EVENTS = {"legacy-collector.yaml": {"device_lost", "disk_full"}, "linux-agent.yaml": {"device_lost", "disk_full"},
          "snmpv3.yaml": {"device_lost", "disk_full"}, "reachability.yaml": {"device_lost"}, "gateway.yaml": {"gateway_lost"}}
FORBIDDEN_TYPES = {"EXTERNAL", "SSH", "TELNET", "SCRIPT", "ODBC", "JMX", "IPMI", "HTTP_AGENT", "BROWSER"}


def items(text):
    """按监控项拆分。导出格式固定，监控项以 8 个空格加连字符开头。"""
    body = re.search(r"^      items:\n(.*?)(?=^      \w|\Z)", text, re.S | re.M)
    return re.split(r"^        - uuid: ", body[1], flags=re.M)[1:] if body else []


def field(block, name):
    m = re.search(rf"^          {name}: (.*)$", block, re.M)
    return m[1].strip("'\"") if m else None


def main():
    problems, uuids = [], {}
    files = {p.name for p in HERE.glob("*.yaml")}
    if files != set(REQUIRED):
        problems.append(f"模板文件不符：{sorted(files ^ set(REQUIRED))}")
    for name in sorted(files & set(REQUIRED)):
        text = (HERE / name).read_text(encoding="utf-8")
        bad = lambda message: problems.append(f"{name}：{message}")
        if f"version: '{VERSION}'" not in text:
            bad(f"导出版本不是 {VERSION}")
        # 模板组在各文件中共用同一个 UUID，不计入重复检查。
        for value in re.findall(r"uuid: ([0-9a-f]{32})", text.split("\n  templates:\n", 1)[1]):
            if value in uuids:
                bad(f"UUID 重复 {value}，首次出现在 {uuids[value]}")
            uuids[value] = name
        metrics, blocks = set(), items(text)
        for b in blocks:
            key = field(b, "key")
            metric = re.search(r"- tag: metric\n\s+value: (\w+)", b)
            if metric:
                if metric[1] in metrics:
                    bad(f"指标标签重复 {metric[1]}")
                metrics.add(metric[1])
            if field(b, "type") in FORBIDDEN_TYPES or (key or "").startswith("system.run"):
                bad(f"{key} 使用了可执行类型")
            if (key or "").startswith("vfs.file.contents") and key != "vfs.file.contents[/proc/sys/kernel/random/boot_id]":
                bad(f"{key} 读取了文件内容")
            if metric and (metric[1].endswith("_pct") or metric[1].startswith("net_")):
                if field(b, "history") != "7d" or field(b, "trends") != "90d":
                    bad(f"{key} 的保留期应为 7d / 90d")
        if missing := REQUIRED[name] - metrics:
            bad(f"缺少指标 {sorted(missing)}")
        events = set(re.findall(r"- tag: event\n\s+value: (\w+)", text))
        if events != EVENTS.get(name, set()):
            bad(f"告警事件不符 {sorted(events)}")
        for macro, value in re.findall(r"- macro: '(\{\$[^}]+\})'\n(?:\s+type: \w+\n)?\s+value: (.*)", text):
            if re.search(r"PASS|AUTH|PRIV|SECRET|KEY|TOKEN", macro) and value.strip("'\""):
                bad(f"宏 {macro} 含默认凭据")
        print(f"{name:24} {len(blocks):3} 个监控项，{len(metrics):2} 个指标")
    for p in problems:
        print("错误：" + p)
    sys.exit(bool(problems))


if __name__ == "__main__":
    main()
