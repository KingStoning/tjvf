#!/usr/bin/env python3
"""在 QEMU 中用真实的 2.6.39 与 4.1.0 内核验证旧固件采集器和网关。

用法：python3 collector/tests/qemu/run.py [场景或固件布局 ...] [--busybox official|target] [--memory 128|256] [--report 文件]
依赖：qemu-system-arm、mke2fs、go，以及 make release 生成的 armv5te-soft 产物。
固件布局的测试经域名连接网关，需要 root 在 127.0.0.1:53 提供测试用的域名解析。
首次运行从 snapshot.debian.org 与 busybox.net 下载约 40 MB，按 SHA-256 校验后缓存。

CPU 占用按仿真机内的时钟节拍计算。宿主机繁忙时会偏高，请在空闲的机器上执行，不要同时编译或构建镜像。
每个内核使用两种 BusyBox：官方 1.18.4 程序（其 shell 有缺陷，见 install-on-device.sh），以及与目标固件版本
一致的自建程序（先运行 build-busybox.sh，没有构建时跳过并提示）。日志中的实际版本与指定版本不符时判为失败。
--report 把每台仿真机的指定值、日志观测值与结果写成 JSON，供 docs/compatibility-evidence.csv 引用。
场景验证采集与异常处理，约三分钟。固件布局（firmware-*）验证安装、断电重启后自启动与卸载还原，约十分钟。
仿真机是通用开发板，结果不能代替实机验收。
"""
import argparse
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
# 官方只提供 1.18.4 的 ARM 程序；目标固件的版本由 build-busybox.sh 从源码构建。
OFFICIAL = "1.18.4"
BUSYBOX = ("https://busybox.net/downloads/binaries/1.18.4/busybox-armv5l",
           "8ae7df39f37753f27160f48d6601b55c9347d977d45cfac2c4a4ba02bbb7d421")
TARGET_BUSYBOX = {"2.6.39": "1.18.5", "4.1.0": "1.24.2"}
MODULES = {f"{m}.ko" for m in ("mii", "smc91x", "loop", "mbcache", "crc16", "jbd2", "ext2", "ext4",
                             "crc-t10dif", "scsi_mod", "scsi_transport_spi", "sd_mod", "sym53c8xx")}
SLOTS, WATCHDOG = threading.Semaphore(12), 150
CPU, MEMORY = "arm926", 128  # MiB。开发板最多支持 256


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


INITTAB = "::sysinit:/etc/init.d/rcS\n::ctrlaltdel:/sbin/reboot\n"
RUN_TEST = "OPTIONS={options} ROOT={root} sh /opt/test.sh >/dev/console &\n"
# 每种布局：inittab、rcS 的结尾、其他文件、应识别出的开机方式。
LAYOUTS = {
    "firmware-initd": (INITTAB, 'for i in /etc/init.d/S??*; do\n    [ -f "$i" ] && $i start\ndone\n',
                       {"etc/init.d/S50app": "#!/bin/sh\n"}, "新增 /etc/init.d/S95litemon"),
    "firmware-readonly": (INITTAB, 'for i in /etc/init.d/S??*; do\n    [ -f "$i" ] && $i start\ndone\n', {}, "新增 /etc/init.d/S95litemon"),
    "firmware-runlevel": ("id:5:initdefault:\nsi::sysinit:/etc/init.d/rcS\nl5:5:wait:/etc/init.d/rc 5\n", "",
                          {"etc/init.d/rc": '#!/bin/sh\nfor i in /etc/rc$1.d/S*; do $i start; done\n', "etc/rc5.d/S20app": "#!/bin/sh\n",
                           # BusyBox 的 init 不支持运行级别，用脚本代替 sysvinit。
                           "sbin/init": "#!/bin/sh\n/etc/init.d/rcS\n/etc/init.d/rc 5\nwhile :; do sleep 60; done\n"}, "新增 /etc/rc5.d/S95litemon"),
    "firmware-openwrt": ("::sysinit:/etc/init.d/rcS S boot\n::shutdown:/etc/init.d/rcS K shutdown\n",
                         'for i in /etc/rc.d/$1*; do\n    [ -x "$i" ] && $i $2\ndone\n',
                         {"etc/rc.common": "#!/bin/sh\n", "etc/rc.d/S10app": "#!/bin/sh\n"}, "新增 /etc/rc.d/S95litemon"),
    "firmware-rclocal": (INITTAB, "[ -x /etc/rc.local ] && /etc/rc.local\n", {"etc/rc.local": "#!/bin/sh\nset -e\n# 本机自定义\n\nexit 0\n# 以上由厂商提供\n"},
                         "在 /etc/rc.local 中加入一行"),
    "firmware-inittab": (INITTAB, "/usr/bin/app\n", {"usr/bin/app": "#!/bin/sh\n"}, "在 /etc/inittab 中加入一行"),
    "firmware-rcs": (None, "exec /usr/bin/app", {"usr/bin/app": "#!/bin/sh\n"}, "在 /etc/init.d/rcS 中加入一行"),
}


class Resolver(threading.Thread):
    """测试用域名解析：任何查询都指向仿真机眼中的宿主机。"""

    def __init__(self):
        super().__init__(daemon=True)
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind(("127.0.0.1", 53))
        self.names = set()

    def run(self):
        while True:
            query, peer = self.sock.recvfrom(512)
            self.names.add(query[12:-5])
            answer = b"\xc0\x0c\0\x01\0\x01\0\0\0\x3c\0\x04" + socket.inet_aton("10.0.2.2")
            self.sock.sendto(query[:2] + b"\x81\x80" + query[4:6] + b"\0\x01\0\0\0\0" + query[12:] + answer, peer)


class Firmware(threading.Thread):
    """带持久根分区的仿真固件。每次开机都以直接断电结束。"""
    def __init__(self, work, device, key, port, kernel, modules, busybox, layout, applets):
        super().__init__()
        self.device, self.layout, self.lines, self.booted, self.console = device, layout, [], {}, []
        self.root = "ro" if layout == "firmware-readonly" else "rw"
        inittab, tail, extra, _ = LAYOUTS[layout]
        options = "--remount" if self.root == "ro" else "''"
        conf = "\n".join([f"device_id={device}", f"key={key}", f"gateway=gw.litemon.example:{port}", "allow_public=yes",
                          f"interval={INTERVAL}", "disk_mount=/", "disk_interval=60", ""])
        head = (HERE / "firmware" / "rc.head").read_text()
        files = {"etc/init.d/rcS": head + RUN_TEST.format(options=options, root=self.root) + tail,
                 "etc/resolv.conf": "nameserver 10.0.2.2\n", "etc/passwd": "root::0:0:root:/:/bin/sh\n"} | extra
        files["opt/hook.sh"] = "#!/bin/sh\necho 自定义开机脚本\n"
        if inittab:
            files["etc/inittab"] = inittab
        tree = work / f"{device}.root"
        for d in ("proc", "sys", "dev", "tmp", "var/run", "usr/sbin", "bin", "sbin", "opt/pack", "opt/keep"):
            (tree / d).mkdir(parents=True, exist_ok=True)
        for name, text in files.items():
            (tree / name).parent.mkdir(parents=True, exist_ok=True)
            (tree / name).write_text(text)
            (tree / name).chmod(0o755 if text.startswith("#!") else 0o644)
        (tree / "bin/busybox").write_bytes(busybox)
        (tree / "bin/busybox").chmod(0o755)
        for a in applets:
            if a != "busybox" and not (tree / "bin" / a).exists():
                (tree / "bin" / a).symlink_to("busybox")
        if not (tree / "sbin/init").exists():
            (tree / "sbin/init").symlink_to("/bin/busybox")
        shutil.copy(HERE / "firmware" / "test.sh", tree / "opt/test.sh")
        repo = ROOT.parent
        for src in (COLLECTOR, repo / "deploy/install/install-on-device.sh", ROOT / "init/litemon-collector.init"):
            shutil.copy(src, tree / "opt/pack" / src.name)
        (tree / "opt/pack/litemon.conf").write_text(conf)
        self.kernel, self.initrd, self.disk = work / f"{device}.zImage", work / f"{device}.cpio.gz", work / f"{device}.img"
        self.kernel.write_bytes(kernel)
        self.initrd.write_bytes(initramfs({"init": (0o755, (HERE / "firmware" / "initrd-init").read_bytes()), "bin/busybox": (0o755, busybox)}
                                          | {f"lib/{n}": (0o644, b) for n, b in modules.items()}))
        subprocess.run(["mke2fs", "-q", "-t", "ext2", "-I", "128", "-O", "none,filetype,sparse_super", "-E", "root_owner=0:0", "-d", tree, self.disk, "16M"], check=True)

    def run(self):
        for boot in (1, 2, 3):
            with SLOTS:
                proc = subprocess.Popen(
                    ["qemu-system-arm", "-M", "versatilepb", "-cpu", CPU, "-m", str(MEMORY), "-audio", "none", "-nographic", "-no-reboot",
                     "-kernel", self.kernel, "-initrd", self.initrd, "-nic", "user,model=smc91c111",
                     "-device", "lsi53c895a,id=scsi", "-drive", f"file={self.disk},format=raw,if=none,id=root", "-device", "scsi-hd,drive=root,bus=scsi.0",
                     "-append", f"console=ttyAMA0 quiet rdinit=/init test.boot={boot} test.root={self.root}"],
                    stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
                watchdog = threading.Timer(WATCHDOG, proc.kill)
                watchdog.start()
                for raw in proc.stdout:
                    line = raw.decode(errors="replace").replace("\0", "").strip()
                    self.console.append(f"{boot} {line}")
                    if m := re.search(r"@@ (.*)", line):
                        self.lines.append(f"{boot} {m[1]}")
                        if m[1].startswith("ready"):
                            self.booted[boot] = time.time()
                        if m[1] == "off":
                            proc.kill()  # 直接断电，不等待系统写回缓存
                proc.wait()
                watchdog.cancel()


def check_firmware(m, trapper, fails):
    say = lambda ok, text: ok or fails.append(f"{m.device}: {text}")
    has = lambda text: text in m.lines
    say(len(m.booted) == 3, f"只启动了 {len(m.booted)} 次")
    say(any(line.startswith("1 check 开机启动：" + LAYOUTS[m.layout][3]) for line in m.lines), "没有识别出预期的开机方式")
    say(has("1 check-unchanged"), "--check 改动了文件")
    say(any("安装完成并已启动" in line for line in m.lines), "安装失败")
    say(has("1 twice-refused"), "重复安装没有被拒绝")
    say(has("1 root-mode-kept"), "根分区的读写状态没有恢复")
    say(m.root == "rw" or has("1 refused"), "只读分区未经允许即写入")
    say(has("2 autostarted"), "断电重启后没有自动运行")
    say(has("2 respawned" if m.layout == "firmware-inittab" else "2 no-duplicate"), "重新拉起或重复启动检查未通过")
    beats = trapper.times(m.device, "lm.heartbeat")
    say(any(m.booted.get(1, 0) < t < m.booted.get(2, 0) for t in beats), "安装后没有上报")
    say(any(m.booted.get(2, 0) < t < m.booted.get(3, 0) for t in beats), "重启后没有上报")
    say(has("2 stopped") and len({line[2:] for line in m.lines if " etc " in line}) == 1 and not any(" left " in line for line in m.lines), "卸载没有完全还原")
    say(has("3 clean-boot"), "卸载后仍会启动或系统无法开机")
    say(has("3 hook-starts") and has("3 hook-kept-user-change"), "指定目录与开机脚本的安装或卸载不正确")
    say(has("3 full-refused") and any("磁盘将满" in line for line in m.lines), "数据分区已满时没有拒绝")
    worst = 0
    for line in m.lines:
        if " usage " in line:
            u = dict(p.split("=", 1) for p in line.split()[2:])
            worst = max(worst, int(u["rss_kb"] or 0))
            say(u["rss_kb"] and worst <= 3072 and u["uid"] == "65534" and u["written"] == "0", line)
    say(worst > 0, "没有资源记录")
    return worst


class Machine(threading.Thread):
    def __init__(self, work, device, key, port, kernel, modules, busybox, scenario, boots):
        super().__init__()
        self.device, self.boots, self.lines, self.marks = device, boots, [], {}
        conf = "\n".join([f"device_id={device}", f"key={key}", f"gateway=10.0.2.2:{port}", f"interval={INTERVAL}",
                          "disk_mount=/data", "disk_interval=60", "interface=", ""])
        data = work / f"{device}.data"
        subprocess.run(["mke2fs", "-q", "-F", "-t", "ext2", "-I", "128", data, "8M"], check=True, stderr=subprocess.DEVNULL)
        files = {
            "init": (0o755, (HERE / "init").read_bytes()),
            "data.img": (0o644, data.read_bytes()),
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
        with SLOTS:
            self.play()

    def play(self):
        for boot in range(self.boots):
            self.marks[f"boot{boot}"] = time.time()
            proc = subprocess.Popen(
                ["qemu-system-arm", "-M", "versatilepb", "-cpu", CPU, "-m", str(MEMORY), "-audio", "none", "-nographic",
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
        rss, cpu = int(u["rss_kb"] or 0), int(u["ticks"]) / max(int(u["uptime"]), 1)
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


def cpu_percent(m):
    """仿真机内观测到的最高 CPU 占用（%）。时钟节拍为 100 Hz，因此节拍数除以秒数即百分比。"""
    seen = [int(t) / max(int(u), 1) for line in m.lines for t, u in re.findall(r"rss_kb=\d+ .*?ticks=(\d+) uptime=(\d+)", line)]
    return round(max(seen, default=0), 2)


def main():
    global MEMORY
    if not COLLECTOR.exists():
        sys.exit("请先执行 make -C collector release")
    if not shutil.which("qemu-system-arm"):
        sys.exit("缺少 qemu-system-arm")
    p = argparse.ArgumentParser()
    p.add_argument("names", nargs="*")
    p.add_argument("--busybox", choices=["official", "target"], help="只使用一种 BusyBox，默认两种都用")
    p.add_argument("--memory", type=int, choices=[128, 256], default=MEMORY, help="仿真机内存（MiB）")
    p.add_argument("--report", type=pathlib.Path, help="结果写入这个 JSON 文件")
    args = p.parse_args()
    MEMORY = args.memory
    digest = lambda path: hashlib.sha256(path.read_bytes()).hexdigest()
    git = lambda *a: subprocess.run(["git", *a], cwd=ROOT, capture_output=True, text=True).stdout.strip()
    installer = ROOT.parent / "deploy/install/install-on-device.sh"
    # 提交号只在没有未提交改动时才能代表被测内容。
    report = {"time": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "commit": git("rev-parse", "HEAD") + ("-dirty" if git("status", "--porcelain") else ""),
              "artifact": {"arch": COLLECTOR.parent.name, "sha256": digest(COLLECTOR)} if COLLECTOR.exists() else None,
              "installer_sha256": digest(installer), "specified": {"board": "versatilepb", "cpu": CPU, "ram_mib": MEMORY}, "results": [], "not_run": []}
    chosen = args.names or [p.stem for p in sorted((HERE / "scenarios").glob("*.sh"))] + list(LAYOUTS)
    scenarios, layouts = [c for c in chosen if c not in LAYOUTS], [c for c in chosen if c in LAYOUTS]
    if unknown := [s for s in scenarios if not (HERE / "scenarios" / f"{s}.sh").exists()]:
        sys.exit(f"没有这个场景或布局：{'、'.join(unknown)}")
    if layouts:
        Resolver().start()
    shells = {}  # (内核, 版本) -> 程序内容
    for v in KERNELS:
        if args.busybox != "target":
            shells[v, OFFICIAL] = fetch(*BUSYBOX)
        if args.busybox != "official":
            built = CACHE / f"busybox-{TARGET_BUSYBOX[v]}"
            if built.exists():
                shells[v, TARGET_BUSYBOX[v]] = built.read_bytes()
            else:
                print(f"未执行 内核 {v} 配 BusyBox {TARGET_BUSYBOX[v]}：尚未构建，请先运行 build-busybox.sh", flush=True)
                report["not_run"].append({"kernel": v, "busybox": TARGET_BUSYBOX[v], "reason": "尚未构建该版本的 BusyBox"})
    if not shells:
        sys.exit("没有可用的 BusyBox")
    images = {v: unpack_deb(fetch(*src)) for v, src in KERNELS.items()}
    trapper = Trapper()
    trapper.start()
    with tempfile.TemporaryDirectory() as tmp:
        work = pathlib.Path(tmp)
        with socket.create_server(("127.0.0.1", 0)) as s:
            port = s.getsockname()[1]
        short = lambda version: version.replace(".", "")
        names = [((v, b), s, f"q-{short(v)}-{short(b)}-{s}") for v, b in shells for s in scenarios + layouts]
        applets = {}
        for (v, b), content in shells.items() if layouts else ():
            (work / b).mkdir(exist_ok=True)
            (work / b / "busybox").write_bytes(content)
            (work / b / "busybox").chmod(0o755)
            applets[b] = subprocess.run(["qemu-arm", work / b / "busybox", "--list"], capture_output=True, text=True, check=True).stdout.split()
        keys = {n: secrets.token_hex(32) for *_, n in names}
        (work / "registry.json").write_text(json.dumps({"devices": [{"id": n, "key": k, "interval": INTERVAL} for n, k in keys.items()]}))
        subprocess.run(["go", "build", "-o", work / "gateway", "./cmd/gateway"], cwd=ROOT / "gateway", check=True)
        with open(work / "gateway.log", "w") as log:
            gateway = subprocess.Popen([work / "gateway"], stderr=log, env={
                "GATEWAY_ID": "gw-test", "ZABBIX_ADDR": f"127.0.0.1:{trapper.port}",
                "REGISTRY_FILE": str(work / "registry.json"), "GATEWAY_LISTEN": f"127.0.0.1:{port}"})
        machines = []
        try:
            for (v, b), s, n in names:
                image, modules = images[v]
                if s in LAYOUTS:
                    m = Firmware(work, n, keys[n], port, patch_debug_port(image), modules, shells[v, b], s, applets[b])
                else:
                    m = Machine(work, n, keys[n], port, patch_debug_port(image), modules, shells[v, b], s, 2 if s == "reboot" else 1)
                m.expected = (v, b)
                machines.append((s, m))
            for _, m in machines:
                m.start()
            for n, (_, m) in enumerate(machines, 1):
                m.join()
                print(f"\r已完成 {n}/{len(machines)}", end="", file=sys.stderr, flush=True)
            print(file=sys.stderr)
        finally:
            gateway.terminate()
            gateway.wait()
        gateway_log, failed = (work / "gateway.log").read_text(), False
        for s, m in machines:
            fails = []
            try:
                worst = check_firmware(m, trapper, fails) if s in LAYOUTS else check(m, trapper, s, fails, gateway_log)
            except (KeyError, ValueError, IndexError) as e:
                worst = 0
                fails.append(f"{m.device}: 日志不完整，无法判断（{e!r}）")
            info = next((line for line in m.lines if "ready" in line), "未启动")
            # 指定值与日志中的观测值必须一致，否则结果不能算作该组合的证据。
            seen = dict(re.findall(r"(kernel|busybox|machine|mem_kb)=v?(\S+)", info))
            if (seen.get("kernel", "").split("-")[0], seen.get("busybox")) != m.expected:
                fails.append(f"{m.device}: 版本不匹配，指定 {m.expected}，日志为 {seen}")
            report["results"].append({"case": m.device, "test": s, "specified": dict(zip(("kernel", "busybox"), m.expected)), "observed": seen,
                                      "result": "fail" if fails else "pass", "peak_rss_kib": worst, "peak_cpu_pct": cpu_percent(m), "problems": fails})
            print(f"{'失败' if fails else '通过'} {m.device:32} {info.split('ready')[-1].strip()} 峰值 RSS {worst} KiB")
            if fails:
                failed = True
                print("  " + "\n  ".join(fails + (m.console if s in LAYOUTS else m.lines)[-120:]))
        if failed:
            print(gateway_log)
        passed = sum(r["result"] == "pass" for r in report["results"])
        print(f"通过 {passed} / 实际执行 {len(report['results'])}，另有 {len(report['not_run'])} 组未执行")
        if args.report:
            args.report.parent.mkdir(parents=True, exist_ok=True)
            args.report.write_text(json.dumps(report, ensure_ascii=False, indent=1) + "\n")
        sys.exit(failed)


if __name__ == "__main__":
    main()
