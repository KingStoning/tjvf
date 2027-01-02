#!/usr/bin/env python3
"""核对 docs/compatibility-evidence.csv：每条结论都要与它引用的测试记录相符。只用标准库。

用法（在仓库根目录执行）：
  python3 tests/compat/evidence.py              逐行核对并汇总
  python3 tests/compat/evidence.py --markdown   输出 docs/compatibility.md 中的汇总表

规则：
- 目标版本与日志中的观测值不同时输出“版本不匹配”，既不计入通过，也不算该目标已执行。
- 按“通过数 / 实际执行数”汇总，未执行的数量另列。缺少样机、镜像或工具链的记为 blocked，不计为通过。
- 源码移植性、指令集与容器只证明各自的范围，与系统仿真、实机分开统计。
- 登记了而日志没有涉及的字段会列出，提醒这些字段没有证据。
- case_id 以 demo- 开头的是示例，不参与统计。未知值统一写 unknown；与该项测试无关的写 not-applicable。

退出码：0 没有问题，1 有结论与证据不符、字段矛盾、格式错误或疑似敏感内容。
"""
import argparse
import csv
import io
import json
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
CSV = ROOT / "docs/compatibility-evidence.csv"
FIELDS = ("case_id", "commit", "artifact_digest", "cpu", "abi", "endian", "kernel", "userspace_bits", "libc", "busybox", "os", "ram_mib",
          "test_type", "result", "evidence", "notes")
TYPES = {"source-test": "源码移植性（只编译并执行单元测试，没有产物）", "user-emulation": "指令集（发布产物，使用宿主机内核）",
         "container": "容器（只证明用户空间）", "simulation": "系统仿真", "device": "实机"}
EXECUTED = {"pass": "通过", "fail": "失败"}
PENDING = {"blocked": "阻塞", "not_run": "未执行", "unreviewed": "未复核", "mismatch": "版本不匹配"}

# 采集器各产物的位宽、端序与可运行的指令集。
ABIS = {"armv5te-soft": ("32", "little", {"ARMv5TE", "ARMv6", "ARMv7-A", "AArch64"}), "armv7a-hard": ("32", "little", {"ARMv7-A", "AArch64"}),
        "aarch64": ("64", "little", {"AArch64"}), "x86_64": ("64", "little", {"x86_64"}),
        "sh4": ("32", "little", {"SH-4", "SH-4A"}), "sh4eb": ("32", "big", {"SH-4", "SH-4A"})}
CPUS = {"ARMv5TE": "32", "ARMv6": "32", "ARMv7-A": "32", "AArch64": "32 64", "x86_64": "32 64", "i686": "32", "MIPS32": "32", "RV64": "64",
        "SH-4": "32", "SH-4A": "32"}
MACHINES = {"armv5tejl": "ARMv5TE", "aarch64": "AArch64", "x86_64": "x86_64", "sh4": "SH-4", "sh4a": "SH-4A", "sh4eb": "SH-4", "sh4aeb": "SH-4A"}  # 日志中的 uname -m
LIBC = {"alpine": "musl", "openwrt": "musl", "ubuntu": "glibc", "debian": "glibc", "centos": "glibc", "rocky": "glibc", "almalinux": "glibc"}
SENSITIVE = (("IP 地址", r"(?<![\w.])(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)(?![\w.])"),
             ("MAC 地址", r"\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\b"), ("接入密钥或安装码", r"\blm[ki]_\w+"), ("密钥", r"(?i)\b(?:key|psk|password|token)\s*="),
             ("64 位十六进制内容", r"\b[0-9a-f]{64}\b"))


def load(text):
    """读取证据表。表头必须完全一致，字段缺失时报错，不猜测。"""
    if text.startswith("\ufeff"):
        raise ValueError("文件应为不带 BOM 的 UTF-8")
    rows = list(csv.reader(io.StringIO(text)))
    if not rows or tuple(rows[0]) != FIELDS:
        raise ValueError(f"表头应为 {','.join(FIELDS)}")
    for n, row in enumerate(rows[1:], 2):
        if len(row) != len(FIELDS):
            raise ValueError(f"第 {n} 行有 {len(row)} 个字段，应为 {len(FIELDS)} 个")
    return [dict(zip(FIELDS, row)) for row in rows[1:]]


def field_problems(row):
    """单行自身的问题：取值、矛盾与敏感内容。"""
    out = []
    for f in FIELDS:
        if not row[f].strip() and f != "notes":
            out.append(f"{f} 为空，未知时应写 unknown")
        elif f != "notes" and row[f] != "unknown" and row[f].lower() in ("n/a", "na", "?", "-", "none", "未知", "unkown"):
            out.append(f"{f} 的未知值应写 unknown，而不是 {row[f]!r}")
    if row["test_type"] not in TYPES:
        out.append(f"test_type 应为 {'、'.join(TYPES)}")
    if row["result"] not in EXECUTED | PENDING:
        out.append(f"result 应为 {'、'.join(EXECUTED | PENDING)}")
    if row["artifact_digest"] not in ("unknown", "not-applicable") and not re.fullmatch(r"[0-9a-f]{64}", row["artifact_digest"]):
        out.append("artifact_digest 应为 64 位十六进制的 SHA-256")
    if row["commit"] != "unknown" and not re.fullmatch(r"[0-9a-f]{7,40}", row["commit"]):
        out.append("commit 应为提交号")
    cpu, abi, bits, endian = row["cpu"], row["abi"], row["userspace_bits"], row["endian"]
    free = ("unknown", "not-applicable")
    if endian not in ("little", "big", *free) or bits not in ("32", "64", *free):
        out.append("endian 应为 little 或 big，userspace_bits 应为 32 或 64")
    if cpu not in free and cpu not in CPUS:
        out.append(f"不认识的指令集 {cpu}")
    elif cpu not in free and bits not in free and bits not in CPUS[cpu].split():
        out.append(f"字段矛盾：{cpu} 不能运行 {bits} 位的用户空间")
    if abi not in free:
        if abi not in ABIS:
            out.append(f"没有定义构建目标 {abi}")
        else:
            want_bits, want_endian, cpus = ABIS[abi]
            if bits not in (want_bits, *free):
                out.append(f"字段矛盾：{abi} 是 {want_bits} 位，而 userspace_bits 为 {bits}")
            if endian not in (want_endian, *free):
                out.append(f"字段矛盾：{abi} 是 {want_endian} 端序，而 endian 为 {endian}")
            if cpu not in free and cpu not in cpus:
                out.append(f"字段矛盾：{abi} 不能在 {cpu} 上运行")
    distro = row["os"].split()[0].lower()
    if distro in LIBC and row["libc"] not in free and row["libc"].split()[0] != LIBC[distro]:
        out.append(f"字段矛盾：{row['os']} 使用 {LIBC[distro]}，而 libc 为 {row['libc']}")
    for what, pattern in SENSITIVE:
        for f in FIELDS:
            # 四段的内核版本号与 IP 地址同形，摘要与提交号本来就是十六进制。
            if f in ("artifact_digest", "commit") or (what == "IP 地址" and f in ("kernel", "libc", "busybox")):
                continue
            if re.search(pattern, row[f]):
                out.append(f"{f} 疑似含有{what}")
    return out


def unknown_fields(row):
    return [f for f in ("cpu", "abi", "endian", "kernel", "userspace_bits", "libc", "busybox", "os", "ram_mib") if row[f] == "unknown"]


def same_version(target, seen):
    """内核的观测值可能带有发行版后缀，例如目标 2.6.39 对应 2.6.39-2-versatile。"""
    return seen == target or seen.startswith(target + "-")


def judge(row, report):
    """对照测试记录，返回 (实际结论, 说明)。report 是证据文件的内容。"""
    selector = row["evidence"].partition("#")[2]
    picked = [r for r in report["results"] if r["case"] == selector or r["case"].startswith(selector + "-")]
    if not picked:
        return "unreviewed", f"证据中没有 {selector or '（未指定）'} 的记录"
    differences, silent = [], set()
    for r in picked:
        seen = dict(r["observed"])
        seen["cpu"] = MACHINES.get(seen.get("machine")) or r["specified"].get("cpu")
        seen["abi"] = r.get("arch") or (report.get("artifact") or {}).get("arch")
        fields = ("cpu", "abi", "kernel", "busybox", "libc", "os", "userspace_bits", "endian")
        pairs = [(f, row[f], str(seen[f])) for f in fields if seen.get(f)]
        silent |= {f for f in fields if not seen.get(f) and row[f] not in ("unknown", "not-applicable")}
        if "mem_kb" in seen and row["ram_mib"].isdigit():
            # 内核会保留一部分内存，观测值略小于标称值。
            nominal, actual = int(row["ram_mib"]), int(seen["mem_kb"]) / 1024
            pairs.append(("ram_mib", row["ram_mib"], row["ram_mib"] if 0.85 * nominal <= actual <= nominal else f"{actual:.0f}"))
        for f, target, value in pairs:
            # 目标明确而日志没有观测到，或观测到的不同，都不能作为该目标的证据。
            if target not in ("unknown", "not-applicable") and not (same_version(target, value) if f == "kernel" else target == value):
                differences.append(f"目标 {f} {target}，日志为 {value}")
    if differences:
        return "mismatch", "；".join(sorted(set(differences)))
    commits = {r.get("commit") or report.get("commit", "unknown") for r in picked}
    digests = {r.get("sha256") or (report.get("artifact") or {}).get("sha256", "unknown") for r in picked}
    if any(not c.startswith(row["commit"]) or c.endswith("-dirty") for c in commits):
        return "unreviewed", f"提交号与证据不符，或测试时有未提交的改动：{'、'.join(sorted(commits))}"
    if digests != {row["artifact_digest"]}:
        return "unreviewed", "产物摘要与证据不符"
    failed = [r["case"] for r in picked if r["result"] != "pass"]
    if failed:
        return "fail", "证据中有失败项：" + "、".join(failed)
    return "pass", f"{len(picked)} 项记录全部通过" + (f"。日志没有涉及 {'、'.join(sorted(silent))}" if silent else "")


def review(rows, read):
    """核对全部行，返回 [(行, 实际结论, 说明, 问题)]。read 按路径返回证据文件内容，不存在时抛出 OSError。"""
    out, seen = [], set()
    for row in rows:
        problems = field_problems(row)
        if row["case_id"] in seen:
            problems.append("case_id 重复")
        seen.add(row["case_id"])
        actual, note = row["result"], ""
        if row["result"] in EXECUTED:
            path = row["evidence"].partition("#")[0]
            try:
                actual, note = judge(row, json.loads(read(path)))
            except (OSError, ValueError, KeyError) as e:
                actual, note = "unreviewed", f"无法读取证据 {path}：{e.__class__.__name__}"
            if actual != row["result"]:
                problems.append(f"登记为“{EXECUTED[row['result']]}”，核对结果为“{(EXECUTED | PENDING)[actual]}”")
        out.append((row, actual, note, problems))
    return out


def summarize(reviewed):
    """按测试类型统计，不含示例。返回 {类型: (通过, 实际执行, 未执行)}。"""
    out = {}
    for kind in TYPES:
        results = [actual for row, actual, _, _ in reviewed if row["test_type"] == kind and not row["case_id"].startswith("demo-")]
        passed, executed = results.count("pass"), sum(r in EXECUTED for r in results)
        out[kind] = (passed, executed, len(results) - executed)
    return out


def markdown(summary):
    lines = ["| 测试类型 | 通过 / 实际执行 | 未执行 |", "| --- | --- | --- |"]
    lines += [f"| {TYPES[k]} | {p} / {e} | {n} |" for k, (p, e, n) in summary.items()]
    return "\n".join(lines)


def main():
    p = argparse.ArgumentParser()
    p.add_argument("csv", nargs="?", type=pathlib.Path, default=CSV)
    p.add_argument("--markdown", action="store_true")
    args = p.parse_args()
    try:
        rows = load(args.csv.read_text(encoding="utf-8"))
    except (OSError, ValueError) as e:
        print(f"无法读取证据表：{e}")
        return 1
    reviewed = review(rows, lambda path: (ROOT / path).read_text(encoding="utf-8"))
    if args.markdown:
        print(markdown(summarize(reviewed)))
        return 0
    for row, actual, note, problems in reviewed:
        demo = "（示例，不计入）" if row["case_id"].startswith("demo-") else ""
        print(f"{(EXECUTED | PENDING).get(actual, actual)}  {row['case_id']}{demo}" + (f"  {note}" if note else ""))
        if unknown := unknown_fields(row):
            print(f"      未确认：{'、'.join(unknown)}")
        for problem in problems:
            print(f"      问题：{problem}")
    print()
    for kind, (passed, executed, pending) in summarize(reviewed).items():
        print(f"{TYPES[kind]}：通过 {passed} / 实际执行 {executed}，未执行 {pending}")
    demos = sum(row["case_id"].startswith("demo-") for row, *_ in reviewed)
    if demos:
        print(f"示例 {demos} 行，不计入以上统计")
    return int(any(problems for *_, problems in reviewed))


if __name__ == "__main__":
    sys.exit(main())
