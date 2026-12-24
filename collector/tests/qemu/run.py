#!/usr/bin/env python3
"""在 QEMU 中用真实的 2.6.39 与 4.1.0 内核验证旧固件采集器和网关。

用法：python3 collector/tests/qemu/run.py [场景 ...]
依赖：qemu-system-arm、go，以及 make release 生成的 armv5te-soft 产物。
首次运行从 snapshot.debian.org 与 busybox.net 下载约 40 MB，按 SHA-256 校验后缓存。

各场景并行执行，约一分半钟。仿真机是通用开发板，结果不能代替实机验收。
"""
import gzip
import hashlib
import io
import json
import os
import pathlib
import re
import secrets
import shutil
import socket
import struct
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
CACHE = ROOT / "build" / "qemu"
COLLECTOR = ROOT / "build" / "armv5te-soft" / "litemon-collector"
INTERVAL = 10

KERNELS = {
    "2.6.39": ("https://snapshot.debian.org/file/75be5de114e84fd4f1fb6f319dbabc7a72f121b4",
               "cdf9570649e163bbbecf8bb7711687b26d338fc1af19d5bcf45e234bcdcc2ad2"),
    "4.1.0": ("https://snapshot.debian.org/file/8a0d94e8c6a8131a46061bd8acf6b59d1b3c767a",
              "0770efaba305543047bd3f451d3559af7f25c859ffd7a20c12c88e8d08f782e0"),
}
BUSYBOX = ("https://busybox.net/downloads/binaries/1.18.4/busybox-armv5l",
           "8ae7df39f37753f27160f48d6601b55c9347d977d45cfac2c4a4ba02bbb7d421")
MODULES = {f"{m}.ko" for m in ("mii", "smc91x", "loop", "mbcache", "crc16", "jbd2", "ext2", "ext4")}


def fetch(url, digest):
    path = CACHE / digest
    if not path.exists():
        print(f"下载 {url}", flush=True)
        CACHE.mkdir(parents=True, exist_ok=True)
        with urllib.request.urlopen(url, timeout=120) as r:
            data = r.read()
        if hashlib.sha256(data).hexdigest() != digest:
            sys.exit(f"校验失败：{url}")
        path.write_bytes(data)
    return path.read_bytes()


def unpack_deb(raw):
    """返回内核镜像和所需模块。.deb 是 ar 归档，内含 data.tar.*。"""
    pos, image, modules = 8, None, {}
    while pos < len(raw):
        name, size = raw[pos:pos + 16].decode().strip().rstrip("/"), int(raw[pos + 48:pos + 58])
        body, pos = raw[pos + 60:pos + 60 + size], pos + 60 + size + size % 2
        if name.startswith("data.tar"):
            with tarfile.open(fileobj=io.BytesIO(body)) as tar:
                for m in tar:
                    base = os.path.basename(m.name)
                    if m.isfile() and "/boot/vmlinuz-" in m.name:
                        image = tar.extractfile(m).read()
                    elif m.isfile() and base in MODULES:
                        modules[base] = tar.extractfile(m).read()
    return image, modules


def patch_debug_port(image):
    """把解压程序中的 JTAG 调试口指令换成空操作。

    Debian 4.1.0-2-versatile 启用了 ICEDCC，解压时经 p14 协处理器输出字符，QEMU 不支持该指令。
    只改动压缩数据之前的解压程序，内核本体不变。
    """
    data = bytearray(image)
    end = data.find(b"\xfd7zXZ\x00")
    for off in range(0, max(end, 0) & ~3, 4):
        word = struct.unpack_from("<I", data, off)[0]
        if word & 0xFFFF0FFF == 0xEE100E10:  # mrc p14 -> mov Rd, #0
            struct.pack_into("<I", data, off, 0xE3A00000 | (word & 0xF000))
        elif word & 0xFFFF0FFF == 0xEE010E10:  # mcr p14 -> nop
            struct.pack_into("<I", data, off, 0xE1A00000)
    return bytes(data)


def initramfs(files):
    """生成 newc 格式的 cpio。files 为 {路径: (权限, 内容)}，内容为 None 表示目录。"""
    out = io.BytesIO()

    def add(ino, name, mode, body):
        fields = (ino, mode, 0, 0, 1, 0, len(body), 0, 0, 0, 0, len(name) + 1, 0)
        out.write(b"070701" + b"".join(b"%08X" % f for f in fields) + name.encode() + b"\0")
        out.write(b"\0" * (-out.tell() % 4) + body)
        out.write(b"\0" * (-out.tell() % 4))

    dirs = sorted({str(p) for f in files for p in pathlib.PurePath(f).parents if str(p) != "."})
    ino = 0
    for name in [".", *dirs]:
        ino += 1
        add(ino, name, 0o040755, b"")
    for name, (mode, body) in files.items():
        ino += 1
        add(ino, name, 0o100000 | mode, body)
    add(0, "TRAILER!!!", 0, b"")
    return gzip.compress(out.getvalue(), 1)


class Trapper(threading.Thread):
    """记录网关写入的数据，代替 Zabbix。"""

    def __init__(self):
        super().__init__(daemon=True)
        self.sock = socket.create_server(("127.0.0.1", 0))
        self.port = self.sock.getsockname()[1]
        self.values = []

    def run(self):
        while True:
            conn, _ = self.sock.accept()
            with conn, conn.makefile("rwb") as f:
                head = f.read(13)
                if len(head) < 13:
                    continue
                req = json.loads(f.read(struct.unpack("<I", head[5:9])[0]))
                data = req.get("data", [])
                at = time.time()
                self.values += [(at, v["host"], v["key"], v["value"], v["clock"]) for v in data]
                body = json.dumps({"response": "success", "info": f"processed: {len(data)}; failed: 0; total: {len(data)}; seconds spent: 0.0"}).encode()
                f.write(b"ZBXD\x01" + struct.pack("<II", len(body), 0) + body)

    def of(self, host, key, since=0.0, until=float("inf")):
        return [v[3] for v in self.values if v[1] == host and v[2] == key and since <= v[0] <= until]

    def times(self, host, key):
        return [v[0] for v in self.values if v[1] == host and v[2] == key]


class Machine(threading.Thread):
    def __init__(self, work, device, key, port, kernel, modules, busybox, scenario, boots):
        super().__init__()
        self.device, self.boots, self.lines, self.marks = device, boots, [], {}
        conf = "\n".join([f"device_id={device}", f"key={key}", f"gateway=10.0.2.2:{port}", f"interval={INTERVAL}",
                          "disk_mount=/data", "disk_interval=60", "interface=", ""])
        files = {
            "init": (0o755, (HERE / "init").read_bytes()),
            "scenario.sh": (0o755, (HERE / "scenarios" / f"{scenario}.sh").read_bytes()),
            "bin/busybox": (0o755, busybox),
            "bin/litemon-collector": (0o755, COLLECTOR.read_bytes()),
            "usr/sbin/litemon-collector": (0o755, COLLECTOR.read_bytes()),
            "etc/init.d/litemon-collector": (0o755, (ROOT / "init" / "litemon-collector.init").read_bytes()),
            "etc/litemon.conf": (0o600, conf.encode()),
        } | {f"lib/{n}": (0o644, b) for n, b in modules.items()}
        self.kernel, self.initrd = work / f"{device}.zImage", work / f"{device}.cpio.gz"
        self.kernel.write_bytes(kernel)
        self.initrd.write_bytes(initramfs(files))

    def run(self):
        for boot in range(self.boots):
            self.marks[f"boot{boot}"] = time.time()
            proc = subprocess.Popen(
                ["qemu-system-arm", "-M", "versatilepb", "-cpu", "arm926", "-m", "128", "-audio", "none", "-nographic",
                 "-no-reboot", "-kernel", self.kernel, "-initrd", self.initrd, "-nic", "user,model=smc91c111",
                 "-append", "console=ttyAMA0 quiet rdinit=/init"],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            watchdog = threading.Timer(150, proc.kill)
            watchdog.start()
            for raw in proc.stdout:
                line = raw.decode(errors="replace").replace("\0", "").strip()
                if m := re.search(r"@@ (.*)", line):
                    self.lines.append(m[1])
                    if m[1].startswith("mark "):
                        self.marks[m[1][5:]] = time.time()
                    if m[1] == "end" or (m[1].startswith("usage") and boot + 1 < self.boots):
                        proc.kill()  # 该开发板没有软关机；提前结束等同于断电
            proc.wait()
            watchdog.cancel()

    def usage(self):
        for line in self.lines:
            if line.startswith("usage "):
                yield dict(p.split("=", 1) for p in line.split()[1:])


def check(m, trapper, scenario, fails, gateway_log):
    d, values = m.device, trapper.of
    say = lambda ok, text: ok or fails.append(f"{d}: {text}")
    beats = trapper.times(d, "lm.heartbeat")
    say(any(line.startswith("end") for line in m.lines), "场景未执行完")
    say(len(beats) >= 2, "没有收到上报")
    say(all(abs(v[4] - v[0]) <= 2 * INTERVAL for v in trapper.values if v[1] == d), "数据时间没有以网关为准")
    say(all(0 <= float(v) <= 100 for v in values(d, "lm.cpu.pct")), "CPU 超出范围")
    say(set(values(d, "lm.mem.estimated")) == {"1" if "-2639-" in d else "0"}, "内存口径标记错误")
    worst = 0
    for u in m.usage():
        rss, cpu = int(u["rss_kb"]), int(u["ticks"]) / max(int(u["uptime"]), 1)
        worst = max(worst, rss)
        say(0 < rss <= 3072, f"RSS {rss} KiB")
        say(cpu <= 1, f"CPU {cpu:.2f}%")
        say(u["uid"] == "65534", "未放弃特权")
        say(u["written"] == "0", f"写入了 {u['written']} 字节")
        say(not re.search(r"/(data|etc|usr)/", u["files"]), f"持有文件 {u['files']}")
    say(worst > 0, "没有资源记录")

    pct, state, avail = values(d, "lm.disk.pct"), values(d, "lm.disk.state"), values(d, "lm.disk.avail")
    if scenario == "network":
        say(state and set(state) == {"0"}, "磁盘状态应为正常")
        down, up = m.marks.get("down", 0), m.marks.get("up", 0)
        say(not [t for t in beats if down + 2 < t < up], "断网期间出现数据")
        after = [t - up for t in beats if t >= up]
        say(bool(after) and after[0] <= 2 * INTERVAL, f"恢复耗时 {after[:1]}")
        say(bool(values(d, "lm.net.rx", up + INTERVAL)), "更名后的网卡没有数据")
    elif scenario == "full":
        say(pct and float(pct[0]) >= 99 and avail[0] == "0", f"磁盘 {pct} {avail}")
        say("unchanged" in m.lines, "数据分区发生变化")
    elif scenario == "readonly":
        say(state and set(state) == {"1"}, f"磁盘状态 {state}")
        say("stopped" in m.lines, "启停脚本未能停止采集器")
    elif scenario == "missing":
        say(state and set(state) == {"2"} and not pct and not avail, f"磁盘状态 {state} {pct}")
    elif scenario == "reboot":
        up = [int(v) for v in values(d, "lm.uptime")]
        say(any(b < a for a, b in zip(up, up[1:])), f"没有观察到重启 {up}")
        say(all(int(v) < 10**7 for v in values(d, "lm.net.rx")), "重启后出现异常流量值")
        say("相同编号" not in gateway_log, "重启被误判为重复设备")
    return worst


def main():
    if not COLLECTOR.exists():
        sys.exit("请先执行 make -C collector release")
    if not shutil.which("qemu-system-arm"):
        sys.exit("缺少 qemu-system-arm")
    scenarios = sys.argv[1:] or [p.stem for p in sorted((HERE / "scenarios").glob("*.sh"))]
    busybox = fetch(*BUSYBOX)
    images = {v: unpack_deb(fetch(*src)) for v, src in KERNELS.items()}
    trapper = Trapper()
    trapper.start()
    with tempfile.TemporaryDirectory() as tmp:
        work = pathlib.Path(tmp)
        with socket.create_server(("127.0.0.1", 0)) as s:
            port = s.getsockname()[1]
        names = [(v, s, f"q-{v.replace('.', '')}-{s}") for v in KERNELS for s in scenarios]
        keys = {n: secrets.token_hex(32) for *_, n in names}
        (work / "registry.json").write_text(json.dumps({"devices": [{"id": n, "key": k, "interval": INTERVAL} for n, k in keys.items()]}))
        subprocess.run(["go", "build", "-o", work / "gateway", "./cmd/gateway"], cwd=ROOT / "gateway", check=True)
        with open(work / "gateway.log", "w") as log:
            gateway = subprocess.Popen([work / "gateway"], stderr=log, env={
                "GATEWAY_ID": "gw-test", "ZABBIX_ADDR": f"127.0.0.1:{trapper.port}",
                "REGISTRY_FILE": str(work / "registry.json"), "GATEWAY_LISTEN": f"127.0.0.1:{port}"})
        machines = []
        try:
            for v, s, n in names:
                image, modules = images[v]
                machines.append((s, Machine(work, n, keys[n], port, patch_debug_port(image), modules, busybox, s, 2 if s == "reboot" else 1)))
            for _, m in machines:
                m.start()
            for _, m in machines:
                m.join()
        finally:
            gateway.terminate()
            gateway.wait()
        gateway_log, failed = (work / "gateway.log").read_text(), False
        for s, m in machines:
            fails = []
            worst = check(m, trapper, s, fails, gateway_log)
            info = next((line for line in m.lines if line.startswith("ready")), "未启动")
            print(f"{'失败' if fails else '通过'} {m.device:22} {info[6:]} 峰值 RSS {worst} KiB")
            if fails:
                failed = True
                print("  " + "\n  ".join(fails + m.lines))
        if failed:
            print(gateway_log)
        sys.exit(failed)


if __name__ == "__main__":
    main()
