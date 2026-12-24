#!/bin/sh
# 在旧固件上安装只读采集器。由安装包自带，只依赖 BusyBox。
#
#   sh install-on-device.sh --check                      只检查，不写入
#   sh install-on-device.sh --i-can-recover              安装。表示已确认这台设备有恢复手段
#   sh install-on-device.sh --i-can-recover --dir 目录   系统分区只读时，指定一个可写的持久目录
#   sh install-on-device.sh --uninstall [--dir 目录]
#
# 不改动固件、分区与已有服务。采集器运行期间不写入闪存。
here=$(cd "$(dirname "$0")" && pwd)
dir='' action=install recover=0
die() { echo "错误：$*" >&2; exit 1; }
while [ $# -gt 0 ]; do
	case "$1" in
	--check) action=check ;;
	--uninstall) action=uninstall ;;
	--i-can-recover) recover=1 ;;
	--dir)
		case "${2:-}" in /?*) dir=${2%/} ;; *) die "--dir 应为绝对路径" ;; esac
		shift
		;;
	*) die "未知选项 $1" ;;
	esac
	shift
done
[ "$(id -u)" = 0 ] || die "需要 root 权限"

daemon=${dir:-/usr/sbin}/litemon-collector
conf=${dir:-/etc}/litemon.conf
script=${dir:-/etc/init.d}/litemon-collector.init
# BusyBox 的 rcS 会依次执行 /etc/init.d/S??*。
if [ -z "$dir" ] && ls /etc/init.d/S[0-9][0-9]* >/dev/null 2>&1; then
	script=/etc/init.d/S95litemon
fi
pidfile=/var/run/litemon-collector.pid

# 只删除本脚本写入的三个文件。变量为空时 shell 会报错停止。
remove_files() {
	rm -f "${script:?}"
	rm -f "${daemon:?}"
	rm -f "${conf:?}"
}

if [ "$action" = uninstall ]; then
	[ -f "$script" ] || die "没有找到 $script"
	sh "$script" stop
	remove_files
	echo "已卸载。请同时在面板撤销这台设备"
	exit 0
fi

echo "内核 $(uname -r)，架构 $(uname -m)"
for f in litemon-collector litemon.conf litemon-collector.init; do
	[ -f "$here/$f" ] || die "安装包缺少 $f"
done
for f in "$daemon" "$conf" "$script"; do
	[ ! -e "$f" ] || die "$f 已存在，请先卸载旧版本"
	parent=${f%/*}
	[ -d "$parent" ] || die "目录 $parent 不存在"
	# 只看挂载状态与剩余空间，不用试写来判断。
	line=$(df -Pk "$parent" | awk 'NR == 2 { print $4, $5, $6 }')
	[ -n "$line" ] || die "无法读取 $parent 所在分区的空间"
	set -- $line
	mode=$(awk -v m="$3" '$2 == m { split($4, o, ","); r = o[1] } END { print r }' /proc/mounts)
	[ "$mode" != ro ] || die "$parent 所在分区 $3 为只读。请用 --dir 指定可写的持久目录"
	if [ "$1" -lt 512 ] || [ "${2%\%}" -ge 95 ]; then
		die "$parent 所在分区 $3 空间不足（可用 $1 KiB，已用 $2）。磁盘将满时禁止安装"
	fi
done
chmod 755 "$here/litemon-collector" && chmod 600 "$here/litemon.conf" || die "安装包所在目录不可写"
echo "运行自检，约 5 秒"
"$here/litemon-collector" -t -c "$here/litemon.conf" || die "采集器自检失败，可能是架构不符"
if [ "$action" = check ]; then
	echo "检查通过，没有写入任何内容"
	exit 0
fi
[ "$recover" = 1 ] || die "请先确认这台设备在出问题时有办法恢复，再加上 --i-can-recover"

umask 077
undo() {
	remove_files
	die "$*，已撤销写入的文件"
}
cp "$here/litemon-collector" "$daemon" && chmod 755 "$daemon" || undo "写入采集器失败"
cp "$here/litemon.conf" "$conf" || undo "写入配置失败"
sed -e "s|^DAEMON=.*|DAEMON=$daemon|" -e "s|^CONF=.*|CONF=$conf|" "$here/litemon-collector.init" >"$script" && chmod 755 "$script" || undo "写入启停脚本失败"
sh "$script" start || undo "启动失败"
sleep 2
pid=$(cat "$pidfile" 2>/dev/null)
[ -n "$pid" ] && [ -d "/proc/$pid" ] || undo "采集器启动后退出"
echo "安装完成并已启动"
case "$script" in
*/S95litemon) echo "重启后会自动运行" ;;
*) echo "提醒：没有找到可识别的开机目录，请把这一行加入设备的开机脚本：sh $script start" ;;
esac
echo "请删除安装包目录 $here，其中有这台设备的密钥"
