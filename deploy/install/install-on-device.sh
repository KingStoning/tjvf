#!/bin/sh
# 在旧固件上安装只读采集器，并接入开机启动。由安装包自带，只依赖 BusyBox 的基本命令。
#
#   sh install-on-device.sh --check           只检查，不写入。会显示将使用的开机启动方式
#   sh install-on-device.sh --i-can-recover   安装。表示已确认这台设备有恢复手段
#   sh install-on-device.sh --uninstall       停止、还原开机启动并删除文件
#
# 选项：
#   --dir 目录       系统分区空间不足时，把程序放到这个可写的持久目录
#   --hook 文件      无法识别开机方式时，指定一个固件开机会执行的脚本
#   --remount        系统分区为只读时，临时改为可写，写完立即改回只读
#   --no-autostart   不接入开机启动
#
# 开机启动优先采用新增文件的方式。必须修改已有文件时，先检查语法，再整体替换，原文件保留为
# “文件名.before-litemon”。采集器运行期间不写入闪存。
here=$(cd "$(dirname "$0")" && pwd)
dir='' hook='' method='' target='' action=install recover=0 remount=0 autostart=1
BEGIN='# litemon-collector begin' END='# litemon-collector end'

die() { echo "错误：$*" >&2; exit 1; }
while [ $# -gt 0 ]; do
	case "$1" in
	--check) action=check ;;
	--uninstall) action=uninstall ;;
	--i-can-recover) recover=1 ;;
	--remount) remount=1 ;;
	--no-autostart) autostart=0 ;;
	--dir | --hook)
		case "${2:-}" in /?*) ;; *) die "$1 应为绝对路径" ;; esac
		[ "$1" = --dir ] && dir=${2%/} || hook=$2
		shift
		;;
	*) die "未知选项 $1" ;;
	esac
	shift
done
case "$(id 2>/dev/null)" in uid=0* | '') ;; *) die "需要 root 权限" ;; esac

daemon=${dir:-/usr/sbin}/litemon-collector
conf=${dir:-/etc}/litemon.conf
script=${dir:-/etc}/litemon-collector.init

# ---- 分区 ----

# 读取路径所在分区：挂载点、类型、读写状态、剩余 KiB、已用百分比。
partition() {
	asked=$1
	set -- $(df -Pk "$asked" 2>/dev/null | tail -n 1)
	free=$4 used=${5%\%} mount=$6 type='' mode=''
	[ -n "$mount" ] || die "无法读取 $asked 所在的分区，请确认该目录存在"
	while read -r _ m t o _; do
		# 同一挂载点有多行时，最后一行才是当前生效的。
		if [ "$m" = "$mount" ]; then type=$t mode=${o%%,*}; fi
	done </proc/mounts
}

opened=''
restore_ro() {
	sync
	for m in $opened; do mount -o remount,ro "$m" 2>/dev/null || echo "提醒：$m 未能改回只读，重启后恢复" >&2; done
	opened=''
}

# 确认所在分区能持久保存且空间充足。只看挂载状态与剩余空间，不用试写来判断。
writable() { # 目录
	[ -d "$1" ] || die "目录 $1 不存在"
	partition "$1"
	case "$type" in
	rootfs | ramfs | tmpfs | initramfs) die "$1 位于内存中，重启后内容会丢失。请用 --dir 指定持久目录，并用 --hook 指定持久分区上会开机执行的脚本" ;;
	squashfs | cramfs | romfs | iso9660) die "$1 所在分区为只读固件（$type），不能写入。请用 --dir 指定持久目录，并用 --hook 指定可写的开机脚本" ;;
	esac
	if [ "$action" != uninstall ] && { [ "$free" -lt 512 ] || [ "$used" -ge 95 ]; }; then
		die "$1 所在分区 $mount 空间不足（可用 $free KiB，已用 $used%）。磁盘将满时禁止安装"
	fi
	[ "$mode" = ro ] || return 0
	[ "$remount" = 1 ] || die "$1 所在分区 $mount 为只读。确认可以临时改为可写后，加上 --remount"
	[ "$action" = check ] && return 0
	mount -o remount,rw "$mount" || die "无法把 $mount 改为可写"
	opened="$opened $mount"
}

# ---- 开机启动 ----

uses() { grep -q "$1" "$2" 2>/dev/null; }

# 找出固件的开机方式，写入 method（link 或 edit）与 target。
detect() {
	if [ -n "$hook" ]; then
		[ -f "$hook" ] || die "$hook 不存在"
		method=edit target=$hook
		return
	fi
	# 开机脚本由 inittab 指定，没有指定时为 rcS。
	rcs=$(sed -n 's/^[^#:]*:[^:]*:sysinit:[ ]*\([^ ]*\).*/\1/p' /etc/inittab 2>/dev/null | grep '/rc' | head -n 1)
	[ -f "$rcs" ] || rcs=/etc/init.d/rcS
	level=$(sed -n 's/^[^#:]*:\([0-9]\):initdefault:.*/\1/p' /etc/inittab 2>/dev/null | head -n 1)
	# 官方提供的 BusyBox 1.18.4 ARM 程序遇到 elif A && B 时两个分支都不执行，厂商当年编译的版本
	# 可能也有这个问题。因此这里每次只判断一个条件。
	if [ -n "$level" ]; then
		if [ -d "/etc/rc$level.d" ]; then
			method=link target=/etc/rc$level.d/S95litemon # 按运行级别启动
			return
		fi
	fi
	if [ -f /etc/rc.common ]; then
		if [ -d /etc/rc.d ]; then
			method=link target=/etc/rc.d/S95litemon # OpenWrt
			return
		fi
	fi
	for f in "$rcs" /etc/init.d/rcS; do
		# rcS 依次执行某个目录下的脚本，例如 for i in /etc/init.d/S??*，取出这个目录。
		d=$(sed -n 's/.*[ "]\(\/[^ "]*\)\/S[?[].*/\1/p' "$f" 2>/dev/null | head -n 1)
		if [ -d "$d" ]; then
			method=link target=$d/S95litemon
			return
		fi
	done
	if [ -x /etc/rc.local ]; then
		for f in "$rcs" /etc/inittab /etc/init.d/*; do
			if uses 'rc\.local' "$f"; then
				method=edit target=/etc/rc.local
				return
			fi
		done
	fi
	if uses '^::' /etc/inittab; then
		method=edit target=/etc/inittab # BusyBox init，退出后会自动重新拉起
		return
	fi
	if [ -f "$rcs" ]; then
		method=edit target=$rcs
		return
	fi
	die "无法识别这套固件的开机方式。请用 --hook 指定一个开机会执行的脚本，或加上 --no-autostart 只在本次运行"
}

# 用新内容整体替换文件，保留权限。脚本先检查语法，避免留下无法开机的系统。
replace() { # 文件 新内容文件
	case "$1" in
	*/inittab) ;;
	*) sh -n "$2" || return 1 ;;
	esac
	cp -p "$1" "$1.litemon-new" && cat "$2" >"$1.litemon-new" && sync && mv "$1.litemon-new" "$1" && sync && return 0
	rm -f "${1:?}.litemon-new"
	return 1
}

# 符号链接指向的真实文件，避免替换时把链接变成普通文件。
real() {
	path=$1
	while [ -L "$path" ]; do
		to=$(ls -l "$path") to=${to##* -> }
		case "$to" in /*) path=$to ;; *) path=${path%/*}/$to ;; esac
	done
	echo "$path"
}

without_block() { sed "/^$BEGIN\$/,/^$END\$/d" "$1"; }

connect_boot() {
	if [ "$method" = link ]; then
		ln -s "$script" "$target"
		return
	fi
	new=$work/boot
	case "$target" in
	*/inittab)
		printf '%s\n%s\n::respawn:%s -c %s >/dev/null 2>&1\n%s\n' "$(cat "$target")" "$BEGIN" "$daemon" "$conf" "$END" >"$new"
		;;
	*)
		# 脚本以 exit 或 exec 结尾时，须插在它前面才会执行。其后可能还有注释。
		last=$(grep -n '^[[:space:]]*[^#[:space:]]' "$target" | tail -n 1)
		line=${last%%:*}
		case "${last#*:}" in
		exit | exit\ * | exec\ *) head -n $((line - 1)) "$target" >"$new" ;;
		*)
			line=''
			printf '%s\n' "$(cat "$target")" >"$new"
			;;
		esac
		# 末尾的 || : 使启动失败时不影响其余开机步骤，即使脚本设置了 set -e。
		printf '%s\n[ -f %s ] && sh %s start || :\n%s\n' "$BEGIN" "$script" "$script" "$END" >>"$new"
		[ -z "$line" ] || sed -n "$line,\$p" "$target" >>"$new"
		;;
	esac
	[ -e "$target.before-litemon" ] || cp -p "$target" "$target.before-litemon" || return 1
	replace "$target" "$new"
}

disconnect_boot() { # 方式:文件
	case "$1" in
	link:/?*/S95litemon) rm -f "${1#link:}" ;;
	edit:/?*)
		file=${1#edit:}
		[ -f "$file" ] || return 0
		# 安装后没有其他改动时恢复原文件，否则只去掉加入的几行。
		without_block "$file" >"$work/clean"
		if [ -f "$file.before-litemon" ] && [ "$(grep '[^[:space:]]' "$work/clean")" = "$(grep '[^[:space:]]' "$file.before-litemon")" ]; then
			replace "$file" "$file.before-litemon" && rm -f "${file:?}.before-litemon"
		else
			replace "$file" "$work/clean"
		fi
		;;
	esac
}

# 只删除本脚本写入的三个文件。变量为空时 shell 会报错停止。
remove_files() {
	rm -f "${script:?}"
	rm -f "${daemon:?}"
	rm -f "${conf:?}"
}

# 临时文件放在内存中，不占用闪存。
work=''
for d in /tmp /dev/shm /var/run /run; do
	[ -d "$d" ] || continue
	partition "$d"
	case "$type" in tmpfs | ramfs | rootfs) work=$d/litemon-install && break ;; esac
done
[ -n "$work" ] || work=$here/work
[ "$action" = check ] || mkdir -p "$work" || die "无法建立临时目录 $work"
finish() {
	restore_ro
	[ ! -d "$work" ] || rm -r "${work:?}"
}
trap finish EXIT

if [ "$action" = uninstall ]; then
	[ -f "$script" ] || die "没有找到 $script。安装时使用过 --dir 的，卸载时也要加上"
	installed=$(sed -n 's/^HOOK=//p' "$script")
	writable "${script%/*}"
	writable "${daemon%/*}"
	case "$installed" in ?*:/?*) file=${installed#*:} && writable "${file%/*}" ;; esac
	disconnect_boot "$installed" || die "还原开机启动失败，请手动检查 ${installed#*:}"
	case "$installed" in */inittab) kill -HUP 1 ;; esac # 让 BusyBox init 重新读取，不再拉起
	sh "$script" stop
	remove_files
	sync
	echo "已卸载。请同时在面板撤销这台设备"
	exit 0
fi

echo "内核 $(uname -r)，架构 $(uname -m)"
for f in litemon-collector litemon.conf litemon-collector.init; do
	[ -f "$here/$f" ] || die "安装包缺少 $f"
done
for f in "$daemon" "$conf" "$script"; do
	[ ! -e "$f" ] || die "$f 已存在，请先卸载旧版本"
done
data=$(sed -n 's/^disk_mount=//p' "$here/litemon.conf")
if [ -n "$data" ]; then
	partition "$data"
	[ "$used" -lt 95 ] || die "数据分区 $data 已用 $used%。磁盘将满的设备禁止写入新文件，请先处理存储"
fi
if [ "$autostart" = 1 ]; then
	detect
fi
chmod 755 "$here/litemon-collector" && chmod 600 "$here/litemon.conf" || die "安装包所在目录不可写"
echo "运行自检，约 5 秒"
"$here/litemon-collector" -t -c "$here/litemon.conf" || die "采集器自检失败，可能是架构不符"
if [ "$autostart" = 1 ]; then
	target=$(real "$target")
	[ ! -e "$target" ] || [ "$method" = edit ] || die "$target 已存在"
	case "$method" in
	link) echo "开机启动：新增 $target" ;;
	edit) echo "开机启动：在 $target 中加入一行" ;;
	esac
	writable "${target%/*}"
fi
for f in "$daemon" "$conf" "$script"; do writable "${f%/*}"; done
if [ "$action" = check ]; then
	echo "检查通过，没有写入任何内容"
	exit 0
fi
[ "$recover" = 1 ] || die "请先确认这台设备在出问题时有办法恢复，再加上 --i-can-recover"

umask 077
done_hook=''
undo() {
	[ -z "$done_hook" ] || disconnect_boot "$method:$target"
	[ ! -f "$script" ] || sh "$script" stop
	remove_files
	die "$*，已撤销写入的内容"
}
cp "$here/litemon-collector" "$daemon" && chmod 755 "$daemon" || undo "写入采集器失败"
cp "$here/litemon.conf" "$conf" || undo "写入配置失败"
sed -e "s|^DAEMON=.*|DAEMON=$daemon|" -e "s|^CONF=.*|CONF=$conf|" -e "s|^HOOK=.*|HOOK=${method:+$method:$target}|" \
	"$here/litemon-collector.init" >"$script" && chmod 755 "$script" || undo "写入启停脚本失败"
if [ "$autostart" = 1 ]; then
	done_hook=1
	connect_boot || undo "接入开机启动失败"
fi
sync
sh "$script" start || undo "启动失败"
sleep 2
sh "$script" status >/dev/null || undo "采集器启动后退出"
echo "安装完成并已启动"
if [ "$autostart" = 1 ]; then
	echo "已接入开机启动（$target）。请重启一次设备，确认面板恢复为“正常”"
else
	echo "没有接入开机启动，重启后不会运行"
fi
echo "请删除安装包目录 $here，其中有这台设备的密钥"
