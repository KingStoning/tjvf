#!/usr/bin/env python3
"""采集器在不同指令集与用户空间中的运行证据，结果写成 JSON 供 docs/compatibility-evidence.csv 引用。

用法（在仓库根目录执行）：
  make -C collector release
  python3 tests/compat/userspace.py --report docs/evidence/collector-userspace.json [--zig zig程序] [--sh4-dir SH4工具链目录]

指令集部分用 qemu-user 执行发布产物，指定 --zig 或 --sh4-dir 时另外交叉编译并执行单元测试，以覆盖 32 位、大小端与软浮点的运算。
对没有构建目标的架构只编译并执行单元测试，说明源码能否移植，不代表提供该架构的产物。
容器部分在 Alpine、OpenWrt 与 Buildroot 构建的用户空间中执行采集器和安装检查，记录 libc、启动环境与可用指标。

两部分都使用宿主机的内核，只能证明指令集与用户空间，不能证明目标内核或硬件可用。
缺少工具或镜像时记为未执行，不计为通过。
"""
import argparse
import hashlib
import json
import pathlib
import platform
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import time

ROOT = pathlib.Path(__file__).resolve().parents[2]
BUILD = ROOT / "collector/build"
# 名称、发布产物、qemu 程序、CPU 型号、指令集、交叉编译目标（None 表示使用 --sh4-dir 提供的 SH-4 编译器）
EMULATED = (
    ("armv5te-soft-arm926", "armv5te-soft", "qemu-arm", "arm926", "ARMv5TE", ("arm-linux-musleabi", "arm926ej_s")),
    ("armv5te-soft-arm1176", "armv5te-soft", "qemu-arm", "arm1176", "ARMv6", ("arm-linux-musleabi", "arm926ej_s")),
    ("armv5te-soft-cortex-a9", "armv5te-soft", "qemu-arm", "cortex-a9", "ARMv7-A", ("arm-linux-musleabi", "arm926ej_s")),
    ("armv7a-hard-cortex-a7", "armv7a-hard", "qemu-arm", "cortex-a7", "ARMv7-A", ("arm-linux-musleabihf", "cortex_a5")),
    ("armv7a-hard-cortex-a9", "armv7a-hard", "qemu-arm", "cortex-a9", "ARMv7-A", ("arm-linux-musleabihf", "cortex_a5")),
    ("aarch64-cortex-a53", "aarch64", "qemu-aarch64", "cortex-a53", "AArch64", ("aarch64-linux-musl", None)),
    ("x86_64-native", "x86_64", None, platform.machine(), "x86_64", ("x86_64-linux-musl", None)),
    ("sh4-sh7750r", "sh4", "qemu-sh4", "sh7750r", "SH-4", ("sh4", None)),
    ("sh4-sh7785", "sh4", "qemu-sh4", "sh7785", "SH-4A", ("sh4", None)),
    ("sh4eb-sh7750r", "sh4eb", "qemu-sh4eb", "sh7750r", "SH-4", ("sh4eb", None)),
    ("sh4eb-sh7785", "sh4eb", "qemu-sh4eb", "sh7785", "SH-4A", ("sh4eb", None)),
)
# 没有构建目标的架构：名称、指令集、qemu 程序、交叉编译目标
SOURCE_ONLY = (
    ("source-i686", "i686", "qemu-i386", "x86-linux-musl"),
    ("source-mips-be", "MIPS32", "qemu-mips", "mips-linux-musleabi"),
    ("source-mips-le", "MIPS32", "qemu-mipsel", "mipsel-linux-musleabi"),
    ("source-rv64", "RV64", "qemu-riscv64", "riscv64-linux-musl"),
)
CONTAINERS = (
    ("alpine", "alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e"),
    ("openwrt", "openwrt/rootfs:x86-64-23.05.5@sha256:a44cce5d8f3619e30b0b7cf74e236d4e62cb3bf118953f57e044dc684d7cfc36"),
    # Docker 官方的 uclibc 版 BusyBox 镜像由 Buildroot 构建，但不含 Buildroot 的启动脚本。
    ("buildroot-uclibc", "busybox:1.36-uclibc@sha256:0872fb3a7632ba9d0ae46a8e832a62b30ce83a6f220b8bb52903d9cf477dabe3"),
)
METRICS = ("cpu", "mem", "rx", "tx", "uptime")
# 单元测试用到 malloc，而 zig 的分配器在 ARMv5 上需要这些函数。测试是单线程的，用普通读写即可。采集器本身不用 malloc。
ARMV5_SYNC = "".join(
    f"""{t} cas{w}(volatile {t} *p, {t} a, {t} b) __asm__("__sync_val_compare_and_swap_{w}");
{t} cas{w}(volatile {t} *p, {t} a, {t} b) {{ {t} v = *p; if (v == a) *p = b; return v; }}
{t} set{w}(volatile {t} *p, {t} b) __asm__("__sync_lock_test_and_set_{w}");
{t} set{w}(volatile {t} *p, {t} b) {{ {t} v = *p; *p = b; return v; }}
""" for w, t in ((1, "unsigned char"), (2, "unsigned short"), (4, "unsigned")))
CONFIG = "device_id=demo-userspace\nkey=" + "5a" * 32 + "\ngateway=127.0.0.1:8460\ndisk_mount=/\n"
PROBE = r"""
exec 2>&1
[ -r /etc/os-release ] && sed -n 's/^\(ID\|VERSION_ID\|VERSION\)="\{0,1\}\([^"]*\)"\{0,1\}$/@@os.\1=\2/p' /etc/os-release
echo "@@machine=$(uname -m)"
echo "@@kernel=$(uname -r)"
echo "@@busybox=$(sh --help 2>&1 | sed -n 's/^BusyBox v\([0-9.]*\).*/\1/p' | head -n 1)"
for f in /lib/ld-musl-*; do [ -e "$f" ] && echo "@@libc=musl $("$f" 2>&1 | sed -n 's/^Version //p')"; done
for f in /lib/ld-uClibc*; do [ -e "$f" ] && echo "@@libc=uClibc-ng"; done
for f in /etc/inittab /etc/init.d/rcS /etc/rc.common /etc/rc.d /etc/rc.local /sbin/procd /sbin/openrc; do [ -e "$f" ] && echo "@@boot=$f"; done
cp -r /pack /tmp/pack && cd /tmp/pack
./litemon-collector -t -c litemon.conf | sed 's/^{/@@sample={/'
sh install-on-device.sh --check | sed 's/^/@@install=/'
echo "@@end=1"
"""


def run(*cmd, **kw):
    return subprocess.run([str(c) for c in cmd], capture_output=True, text=True, timeout=300, **kw)


def elf(raw):
    """从 ELF 文件头读取位宽、端序与 ARM 浮点 ABI，作为产物的观测值。"""
    if raw[:4] != b"\x7fELF":
        return {}
    order = "<" if raw[5] == 1 else ">"
    machine = struct.unpack_from(order + "H", raw, 18)[0]
    out = {"userspace_bits": {1: 32, 2: 64}[raw[4]], "endian": "little" if raw[5] == 1 else "big",
           "machine": {40: "arm", 42: "sh", 183: "aarch64", 62: "x86_64", 3: "x86", 8: "mips", 243: "riscv"}.get(machine, str(machine))}
    if machine == 40:
        flags = struct.unpack_from(order + "I", raw, 36)[0]
        out["float_abi"] = "hard" if flags & 0x400 else "soft"
    return out


def sample_problems(text, need=METRICS):
    """检查 -t 输出的一条采样。返回 (可用指标, 问题)。"""
    try:
        record = json.loads(text)
    except ValueError:
        return [], [f"采样输出不是有效的 JSON：{text[:80]!r}"]
    available = [k for k in need if record.get(k) is not None]
    if isinstance(record.get("disk"), dict) and record["disk"].get("pct") is not None:
        available.append("disk")
    return available, [f"没有得到指标 {k}" for k in (*need, "disk") if k not in available]


def unit_tests(zig, sh4_dir, target, tune, directory):
    """交叉编译单元测试，返回 (程序, 问题)。同一目标只编译一次。"""
    program = directory / f"test-{target}"
    if program.exists():
        return program, None
    sources = [ROOT / "collector/tests/test.c", *(s for s in sorted((ROOT / "collector/src").glob("*.c")) if s.name != "main.c")]
    if target in ("sh4", "sh4eb"):
        if not sh4_dir:
            return None, None
        cc = pathlib.Path(sh4_dir) / "bin" / f"{target}-litemon-cc"
        if not cc.exists():
            return None, f"找不到 SH-4 编译器：{cc}"
        built = run(cc, "-std=gnu99", "-D_GNU_SOURCE", "-D_FILE_OFFSET_BITS=64",
                    '-DVERSION="test"', "-O1", "-static", "-w", "-I", ROOT / "collector/src", "-o", program, *sources)
        return (None, "单元测试无法编译：" + built.stderr.strip()[-300:]) if built.returncode else (program, None)
    if not zig:
        return None, None
    if tune == "arm926ej_s":
        (directory / "sync.c").write_text(ARMV5_SYNC)
        sources.append(directory / "sync.c")
    built = run(*zig, "cc", "-target", target, *([f"-mcpu={tune}"] if tune else []), "-std=gnu99", "-D_GNU_SOURCE", "-D_FILE_OFFSET_BITS=64",
                '-DVERSION="test"', "-O1", "-static", "-w", "-I", ROOT / "collector/src", "-o", program, *sources)
    return (None, "单元测试无法编译：" + built.stderr.strip()[-300:]) if built.returncode else (program, None)


def emulated(report, zig, sh4_dir, work):
    for name, arch, qemu, cpu, isa, (target, tune) in EMULATED:
        binary = BUILD / arch / "litemon-collector"
        if not binary.exists():
            report["not_run"].append({"case": name, "reason": f"没有发布产物 {arch}"})
            continue
        if qemu and not shutil.which(qemu):
            report["not_run"].append({"case": name, "reason": f"缺少 {qemu}"})
            continue
        if not qemu and platform.machine() != arch:
            report["not_run"].append({"case": name, "reason": f"宿主机不是 {arch}"})
            continue
        prefix = [qemu, "-cpu", cpu] if qemu else []
        problems, seen = [], {**elf(binary.read_bytes()), "kernel": platform.release()}
        with tempfile.TemporaryDirectory() as tmp:
            conf = pathlib.Path(tmp, "litemon.conf")
            conf.write_text(CONFIG)
            version = run(*prefix, binary, "-V").stdout.strip()
            seen["version"] = version.removeprefix("litemon-collector ")
            if not re.fullmatch(r"litemon-collector \d+\.\d+\.\d+", version):
                problems.append(f"无法执行：{version!r}")
            done = run(*prefix, binary, "-t", "-c", conf)
            seen["metrics"], bad = sample_problems(done.stdout)
            problems += bad
            program, problem = unit_tests(zig, sh4_dir, target, tune, work)
            if problem:
                problems.append(problem)
            elif program:
                result = run(*prefix, program, cwd=ROOT / "collector/tests")
                seen["unit_tests"] = result.stdout.strip()
                if result.returncode:
                    problems.append("单元测试失败：" + result.stderr.strip()[-600:])
        report["results"].append({"case": name, "test": "user-emulation", "arch": arch, "specified": {"cpu": isa, "qemu_cpu": cpu, "abi": arch},
                                  "observed": seen, "sha256": hashlib.sha256(binary.read_bytes()).hexdigest(),
                                  "result": "fail" if problems else "pass", "problems": problems})


def source_only(report, zig, work):
    for name, isa, qemu, target in SOURCE_ONLY:
        if not zig or not shutil.which(qemu):
            report["not_run"].append({"case": name, "reason": "没有指定 --zig" if not zig else f"缺少 {qemu}"})
            continue
        program, problem = unit_tests(zig, None, target, None, work)
        seen, problems = {"kernel": platform.release(), "metrics": []}, [problem] if problem else []
        if not problem:
            result = run(qemu, program, cwd=ROOT / "collector/tests")
            seen.update(elf(program.read_bytes()), unit_tests=result.stdout.strip())
            if result.returncode:
                problems.append("单元测试失败：" + result.stderr.strip()[-600:])
        report["results"].append({"case": name, "test": "source-test", "arch": "not-applicable", "specified": {"cpu": isa, "target": target}, "observed": seen,
                                  "sha256": "not-applicable", "result": "fail" if problems else "pass", "problems": problems})


def containers(report):
    if not shutil.which("docker") or run("docker", "info").returncode:
        report["not_run"] += [{"case": name, "reason": "Docker 不可用"} for name, _ in CONTAINERS]
        return
    arch = platform.machine()
    binary = BUILD / arch / "litemon-collector"
    for name, image in CONTAINERS:
        if not binary.exists():
            report["not_run"].append({"case": name, "reason": f"没有发布产物 {arch}"})
            continue
        if run("docker", "pull", "-q", image).returncode:
            report["not_run"].append({"case": name, "reason": f"无法取得镜像 {image}"})
            continue
        with tempfile.TemporaryDirectory() as tmp:
            pack = pathlib.Path(tmp)
            pack.chmod(0o755)
            for src in (binary, ROOT / "deploy/install/install-on-device.sh", ROOT / "collector/init/litemon-collector.init"):
                shutil.copy(src, pack / src.name)
            (pack / "litemon.conf").write_text(CONFIG)
            out = run("docker", "run", "--rm", "-v", f"{pack}:/pack:ro", "--entrypoint", "sh", image, "-c", PROBE).stdout
        lines = re.findall(r"^@@([\w.]+)=(.*)$", out, re.M)
        get = lambda key: next((v.strip() for k, v in lines if k == key and v.strip()), "unknown")
        shell = subprocess.run(["docker", "run", "--rm", "--entrypoint", "cat", image, "/bin/sh"], capture_output=True).stdout
        metrics, problems = sample_problems(get("sample"))
        if get("end") != "1":
            problems.append("检查没有执行完")
        install = [v for k, v in lines if k == "install"]
        method = next((v.removeprefix("开机启动：") for v in install if v.startswith("开机启动：")), None)
        refused = next((line.removeprefix("错误：") for line in out.splitlines() if line.startswith("错误：")), None)
        # 不能识别时必须说明原因，不能悄悄失败。
        if not method and not refused:
            problems.append("安装检查既没有识别开机方式，也没有说明原因")
        libc = get("libc")
        report["results"].append({
            "case": name, "test": "container", "arch": arch, "specified": {"image": image, "abi": arch},
            "observed": {"os": " ".join(v for v in (get("os.ID"), get("os.VERSION_ID")) if v != "unknown") or "unknown", "machine": get("machine"),
                         "kernel": get("kernel"), "libc": libc, "busybox": get("busybox"), "boot_files": [v for k, v in lines if k == "boot"],
                         "autostart": method or f"拒绝：{refused}", "metrics": metrics, "userspace_bits": elf(shell).get("userspace_bits", "unknown")},
            "sha256": hashlib.sha256(binary.read_bytes()).hexdigest(), "result": "fail" if problems else "pass", "problems": problems})


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--report", type=pathlib.Path, required=True)
    p.add_argument("--zig", nargs="+", help="zig 程序，例如 --zig python3 -m ziglang")
    p.add_argument("--sh4-dir", type=pathlib.Path, help="由 collector/scripts/setup-sh4.sh 安装的 SH-4 工具链目录")
    args = p.parse_args()
    git = lambda *a: run("git", *a, cwd=ROOT).stdout.strip()
    # 只看被测内容是否有未提交的改动。
    dirty = git("status", "--porcelain", "--", "collector", "deploy/install")
    qemu_bin = shutil.which("qemu-arm") or shutil.which("qemu-sh4")
    report = {"kind": "userspace", "time": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "commit": git("rev-parse", "HEAD") + ("-dirty" if dirty else ""),
              "qemu": (run(qemu_bin, "--version").stdout.splitlines() or ["unknown"])[0] if qemu_bin else "unknown",
              "installer_sha256": hashlib.sha256((ROOT / "deploy/install/install-on-device.sh").read_bytes()).hexdigest(), "results": [], "not_run": []}
    with tempfile.TemporaryDirectory() as tmp:
        emulated(report, args.zig, args.sh4_dir, pathlib.Path(tmp))
        source_only(report, args.zig, pathlib.Path(tmp))
    containers(report)
    for r in report["results"]:
        seen = r["observed"]
        detail = seen.get("unit_tests") or seen.get("autostart", "")
        print(f"{'通过' if r['result'] == 'pass' else '失败'}  {r['case']}  指标 {'、'.join(seen['metrics']) or '（只执行单元测试）'}  {detail}")
        for problem in r["problems"]:
            print("      " + problem)
    for r in report["not_run"]:
        print(f"未执行  {r['case']}：{r['reason']}")
    passed = sum(r["result"] == "pass" for r in report["results"])
    print(f"通过 {passed} / 实际执行 {len(report['results'])}，未执行 {len(report['not_run'])}")
    args.report.parent.mkdir(parents=True, exist_ok=True)
    args.report.write_text(json.dumps(report, ensure_ascii=False, indent=1) + "\n")
    return passed != len(report["results"])


if __name__ == "__main__":
    sys.exit(main())
