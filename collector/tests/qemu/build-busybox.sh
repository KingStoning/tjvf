#!/bin/sh
# 构建与目标固件版本一致的 BusyBox（ARMv5TE，musl 静态链接），供 run.py 使用。
#
# 用法：collector/tests/qemu/build-busybox.sh [版本 ...]，默认 1.18.5 1.24.2，约两分钟
# 依赖：arm-linux-gnueabi-gcc、linux-libc-dev-armel-cross、make、bzip2、curl
#
# busybox.net 只提供 1.18.4 的 ARM 程序。这里按版本从源码构建，只启用固件启动、安装脚本与测试用到的命令，
# shell 选项与默认配置一致。厂商固件的编译器与选项不同，结果不能代替实机。
set -eu
here=$(cd "$(dirname "$0")" && pwd)
cache=$here/../../build/qemu
mkdir -p "$cache"
cache=$(cd "$cache" && pwd)
work=$(mktemp -d)
trap 'rm -r "${work:?}"' EXIT

fetch() { # 网址 SHA-256 保存为
	[ -f "$cache/$2" ] || curl -fsS --max-time 120 -o "$cache/$2" "$1"
	echo "$2  $cache/$2" | sha256sum -c --quiet
	cp "$cache/$2" "$3"
}

# ---- 工具链：发行版的 GCC 加 musl。glibc 的静态程序不能在 2.6.39 上运行 ----
arch='-march=armv5te -mtune=arm926ej-s -msoft-float -marm'
root=$cache/musl-armv5te
if [ ! -x "$root/bin/musl-gcc" ]; then
	fetch https://archive.ubuntu.com/ubuntu/pool/universe/m/musl/musl_1.2.4.orig.tar.gz \
		7a35eae33d5372a7c0da1188de798726f68825513b7ae3ebe97aaaa52114f039 "$work/musl.tgz"
	mkdir "$work/musl"
	tar -xzf "$work/musl.tgz" -C "$work/musl" --strip-components=1
	(
		cd "$work/musl"
		./configure --target=arm-linux-gnueabi CC=arm-linux-gnueabi-gcc CFLAGS="$arch" --prefix="$root" --disable-shared
		make -j"$(nproc)"
		make install
	) >"$work/musl.log" 2>&1 || { tail -n 20 "$work/musl.log"; exit 1; }
	for d in linux asm asm-generic mtd; do cp -r "/usr/arm-linux-gnueabi/include/$d" "$root/include/"; done
	echo '#include <netpacket/packet.h>' >"$root/include/net/if_packet.h"
fi
mkdir "$work/bin"
for t in ld ar nm objcopy objdump strip ranlib; do ln -s "$(command -v "arm-linux-gnueabi-$t")" "$work/bin/arm-$t"; done
printf '#!/bin/sh\nexec %s/bin/musl-gcc %s "$@"\n' "$root" "$arch" >"$work/bin/arm-gcc"
chmod +x "$work/bin/arm-gcc"
export PATH="$work/bin:$PATH"

options='STATIC LFS PLATFORM_LINUX BUSYBOX LONG_OPTS FEATURE_INSTALLER FEATURE_DEVPTS FEATURE_HUMAN_READABLE FEATURE_ALLOW_EXEC
ASH FEATURE_SH_IS_ASH ASH_BASH_COMPAT ASH_JOB_CONTROL ASH_ALIAS ASH_GETOPTS ASH_BUILTIN_ECHO ASH_BUILTIN_PRINTF ASH_BUILTIN_TEST
ASH_CMDCMD ASH_OPTIMIZE_FOR_SIZE ASH_RANDOM_SUPPORT ASH_EXPAND_PRMT ASH_INTERNAL_GLOB SH_MATH_SUPPORT SH_MATH_SUPPORT_64
FEATURE_SH_MATH FEATURE_SH_MATH_64 FEATURE_SH_EXTRA_QUIET
INIT FEATURE_USE_INITTAB FEATURE_KILL_REMOVED FEATURE_INIT_SCTTY FEATURE_INIT_SYSLOG FEATURE_EXTRA_QUIET HALT FEATURE_INITRD SWITCH_ROOT
CAT LS FEATURE_LS_FILETYPES FEATURE_LS_FOLLOWLINKS FEATURE_LS_RECURSIVE FEATURE_LS_SORTFILES FEATURE_LS_TIMESTAMPS FEATURE_LS_USERNAME
CP MV RM LN MKDIR RMDIR CHMOD CHOWN TOUCH HEAD FEATURE_FANCY_HEAD TAIL FEATURE_FANCY_TAIL DF FEATURE_DF_FANCY DIRNAME BASENAME ID UNAME
SYNC DD FEATURE_DD_IBS_OBS ECHO FEATURE_FANCY_ECHO PRINTF TEST TEST1 TEST2 FEATURE_TEST_64 TRUE FALSE SLEEP FEATURE_FANCY_SLEEP SORT
FEATURE_SORT_BIG CUT WC TR FEATURE_TR_CLASSES MD5SUM CKSUM STAT FEATURE_STAT_FORMAT DATE FEATURE_DATE_COMPAT READLINK EXPR
GREP FEATURE_GREP_EGREP_ALIAS FEATURE_GREP_FGREP_ALIAS EGREP FGREP SED AWK FEATURE_AWK_LIBM FIND FEATURE_FIND_TYPE FEATURE_FIND_NOT XARGS
MOUNT FEATURE_MOUNT_FLAGS FEATURE_MOUNT_LOOP FEATURE_MOUNT_LOOP_CREATE UMOUNT LOSETUP DMESG INSMOD KILL PS PIDOF START_STOP_DAEMON
FEATURE_START_STOP_DAEMON_FANCY FEATURE_START_STOP_DAEMON_LONG_OPTIONS IFCONFIG FEATURE_IFCONFIG_STATUS ROUTE IP FEATURE_IP_ADDRESS
FEATURE_IP_LINK FEATURE_IP_ROUTE FEATURE_IP_SHORT_FORMS'

[ $# -gt 0 ] || set -- 1.18.5 1.24.2
for version in "$@"; do
	case "$version" in
	1.18.5) sum=10954fcd5c48d8a262a3497b16227bf983a05658bf2bf661af2fdeca773f2fc0 ;;
	1.24.2) sum=e71ef53ec656f31c42633918d301405d40dea1d97eca12f272217ae4a971c855 ;;
	*) echo "没有登记 BusyBox $version 的校验和" >&2; exit 2 ;;
	esac
	fetch "https://busybox.net/downloads/busybox-$version.tar.bz2" "$sum" "$work/busybox.tar.bz2"
	mkdir "$work/src"
	tar -xjf "$work/busybox.tar.bz2" -C "$work/src" --strip-components=1
	(
		cd "$work/src"
		# 1.18 会释放空指针，glibc 允许而 musl 不允许。
		sed -i 's/^\tfreeaddrinfo(result);/\tif (result) freeaddrinfo(result);/' libbb/xconnect.c
		make ARCH=arm allnoconfig
		for o in $options; do
			sed -i "/^# CONFIG_$o is not set\$/d; /^CONFIG_$o=/d" .config
			echo "CONFIG_$o=y" >>.config
		done
		sed -i 's/^CONFIG_FEATURE_SH_IS_NONE=y/# CONFIG_FEATURE_SH_IS_NONE is not set/' .config
		yes '' | make ARCH=arm oldconfig
		make -j"$(nproc)" ARCH=arm CROSS_COMPILE=arm- HOSTCC='gcc -w -std=gnu89' \
			EXTRA_CFLAGS='-w -std=gnu99 -include sys/sysmacros.h -Dfdprintf=dprintf' busybox
	) >"$work/build.log" 2>&1 || { tail -n 20 "$work/build.log"; exit 1; }
	install -m755 "$work/src/busybox" "$cache/busybox-$version"
	rm -r "${work:?}/src"
	echo "已构建 $cache/busybox-$version（$(stat -c %s "$cache/busybox-$version") 字节）"
done
