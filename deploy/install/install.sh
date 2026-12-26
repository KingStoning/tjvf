#!/bin/sh
# 轻量设备监控 一键安装。完整命令由面板或 AI 助手生成，安装码经环境变量 LITEMON_CODE 传入。
#
#   curl -fsSL https://面板地址/install.sh | LITEMON_CODE=... sh -s -- --server https://面板地址
#
# 选项：
#   --replace        已有其他用途的 Zabbix Agent 配置时，备份后替换
#   --pack 目录      旧固件：在当前电脑生成离线安装包，不改动当前电脑
#   --arch 架构      旧固件的架构，与 --pack 一起使用
#   --hostname 名称  代替本机主机名
#   --update         已安装的 Agent：补上公网 IP 自动更新与版本信息，不需要安装码，设备编号与密钥不变
#   --uninstall      停止上报并删除本脚本写入的配置
#
# 本脚本只安装官方 Zabbix Agent 并写入只读配置：不监听端口，不接受远程命令。
set -eu
umask 077

MARK='# 由轻量设备监控生成'
CONF=/etc/zabbix/zabbix_agentd.conf
PSK=/etc/zabbix/litemon.psk

say() { printf '%s\n' "$*"; }
die() { printf '错误：%s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "缺少命令 $1"; }
field() { sed -n "s/^$1=//p" "$work/reply" | head -n 1; }
plain() { printf '%s' "$1" | tr -c 'A-Za-z0-9._-' '-' | cut -c1-64; }
ours() { grep -q "^$MARK" "$CONF" 2>/dev/null; }

# 磁盘接近写满时不写入任何内容。
check_space() { # 目录 最少可用 KiB
	free=$(df -Pk "$1" | awk 'NR == 2 { print $4 }')
	used=$(df -Pk "$1" | awk 'NR == 2 { sub("%", "", $5); print $5 }')
	if [ "$free" -lt "$2" ] || [ "$used" -ge 95 ]; then
		die "$1 所在分区空间不足（可用 $free KiB，已用 $used%），未做任何改动"
	fi
}

# 默认路由所在的网卡，优先 IPv4。
default_interface() {
	{
		awk '$2 == "00000000" && $8 == "00000000" { print $1 }' /proc/net/route
		awk '$1 ~ /^0+$/ && $2 == "00" && $NF != "lo" { print $NF }' /proc/net/ipv6_route 2>/dev/null
	} | head -n 1 | tr -cd 'A-Za-z0-9._:@-'
}

# 领取本机凭据。安装码只经标准输入传给 curl，不出现在进程列表中。
redeem() { # 机器标识 默认网卡
	status=$(printf '{"code":"%s","hostname":"%s","machine":"%s","interface":"%s"}' "$code" "$(plain "$name")" "$1" "$2" |
		curl -sS --max-time 40 -o "$work/reply" -w '%{http_code}' -H 'Content-Type: application/json' --data-binary @- "$server/api/v1/enroll") ||
		die "无法连接 $server"
	if [ "$status" != 200 ]; then
		message=$(sed -n 's/.*"message":"\([^"]*\)".*/\1/p' "$work/reply")
		die "登记失败（$status）：${message:-面板没有给出说明}"
	fi
	[ "$(field kind)" = "$kind" ] || die "安装码的类型是 $(field kind)，与当前命令不符"
	[ -n "$(field key)" ] && [ -n "$(field node_id)" ] || die "面板返回的内容不完整"
}

install_package() {
	if command -v zabbix_agentd >/dev/null 2>&1; then
		say "已有 $(zabbix_agentd -V | head -n 1)，沿用"
		return
	fi
	. /etc/os-release
	repo=https://repo.zabbix.com/zabbix/7.0
	case " ${ID:-} ${ID_LIKE:-} " in
	*' ubuntu '* | *' debian '*)
		case "$ID" in
		ubuntu | debian) ;;
		*) die "尚未支持 ${PRETTY_NAME:-$ID}。请先自行安装 zabbix-agent 7.0，再执行本命令" ;;
		esac
		say "从 Zabbix 官方仓库安装 zabbix-agent（$ID $VERSION_ID）"
		curl -fsS --max-time 60 -o "$work/release.deb" "$repo/$ID/pool/main/z/zabbix-release/zabbix-release_latest_7.0+$ID${VERSION_ID}_all.deb" ||
			die "Zabbix 官方仓库没有适用于 $ID $VERSION_ID 的版本，或无法连接"
		dpkg -i "$work/release.deb" >/dev/null
		apt-get update -qq || say "提醒：部分软件源更新失败"
		DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends zabbix-agent >/dev/null || die "安装 zabbix-agent 失败，安装码未使用，可稍后重试"
		;;
	*' rhel '* | *' centos '* | *' fedora '*)
		major=${VERSION_ID%%.*}
		say "从 Zabbix 官方仓库安装 zabbix-agent（EL $major）"
		curl -fsS --max-time 60 -o "$work/release.rpm" "$repo/rhel/$major/$(uname -m)/zabbix-release-latest-7.0.el$major.noarch.rpm" ||
			die "Zabbix 官方仓库没有适用于 EL $major 的版本，或无法连接"
		rpm -U --quiet "$work/release.rpm"
		# EPEL 中的同名软件包结构不同，只用官方仓库。
		manager=dnf
		command -v dnf >/dev/null 2>&1 || manager=yum
		"$manager" install -y -q --disablerepo='epel*' zabbix-agent >/dev/null || die "安装 zabbix-agent 失败，安装码未使用，可稍后重试"
		;;
	*) die "尚未支持 ${PRETTY_NAME:-此系统}。请先自行安装 zabbix-agent 7.0，再执行本命令" ;;
	esac
}

# Agent 每分钟向面板询问自己的来源地址。网址写在本机配置中，只放行这一个，监控中心不能改成别的。
address_lines() {
	case "$server" in
	*[!A-Za-z0-9.:/_-]*) say "提醒：面板地址含有特殊字符，公网 IP 不会自动更新" >&2 ;;
	*) printf '%s\n' "Alias=lm.srcip:web.page.get[$server/api/v1/ip]" "AllowKey=web.page.get[$server/api/v1/ip]" ;;
	esac
}

# 与模板一致的只读键。安装与更新都用这一份。
key_rules() {
	cat <<'EOF'
# 只允许模板用到的只读键，其余一律拒绝，包括远程命令
AllowKey=agent.ping
AllowKey=system.uptime
AllowKey=system.cpu.util[*]
AllowKey=vm.memory.size[*]
AllowKey=vfs.fs.get
AllowKey=net.if.in[*]
AllowKey=net.if.out[*]
# 探针版本、系统信息与开机标识，用于版本显示、升级判断和核验终端
AllowKey=agent.version
AllowKey=agent.variant
AllowKey=system.sw.arch
AllowKey=system.sw.os[name]
AllowKey=vfs.file.contents[/proc/sys/kernel/random/boot_id]
# 负载、交换分区、核数、温度，以及进程与连接的个数。只有个数，没有进程名称、地址与端口
AllowKey=system.cpu.load[all,avg1]
AllowKey=system.cpu.load[all,avg5]
AllowKey=system.cpu.load[all,avg15]
AllowKey=system.cpu.num
AllowKey=system.swap.size[,total]
AllowKey=system.swap.size[,free]
AllowKey=proc.num
AllowKey=net.tcp.socket.count[,,,,established]
AllowKey=net.udp.socket.count
AllowKey=sensor[coretemp-isa-0000,temp,max]
AllowKey=sensor[k10temp-pci-00c3,temp,max]
AllowKey=sensor[thermal_zone0,temp,max]
EOF
	address_lines
	echo 'DenyKey=*'
}

secure() { # 文件
	chown root:zabbix "$1"
	chmod 640 "$1"
}

restart_agent() {
	systemctl restart zabbix-agent
	sleep 2
	systemctl is-active --quiet zabbix-agent || die "Agent 没有启动，请查看 journalctl -u zabbix-agent"
	zabbix_agentd -c "$CONF" -t lm.srcip 2>/dev/null | grep -q '^ip=' ||
		say "提醒：没有从 $server 取得本机的公网 IP，监控不受影响，但面板上的 IP 不会自动更新。请确认面板已升级"
}

update() {
	[ "$(id -u)" = 0 ] || die "需要 root 权限。请先执行 sudo -i，再运行本命令"
	ours || die "没有找到由本脚本写入的 Agent 配置"
	{
		# 去掉原有的同名规则再写入整份规则，管理员自己增加的内容保留在前面。
		grep -Ev '^(Alias=lm\.srcip:|AllowKey=web\.page\.get\[.*/api/v1/ip\]$)' "$CONF" | grep -vxF "$(key_rules)"
		key_rules
	} >"$CONF.new"
	secure "$CONF.new"
	zabbix_agentd -c "$CONF.new" -t agent.ping >/dev/null || {
		rm -f "$CONF.new"
		die "新配置自检失败，未做任何改动"
	}
	mv "$CONF.new" "$CONF"
	restart_agent
	say "更新完成。面板会显示探针版本，公网 IP 变化后约一分钟内自动更新"
}

agent() {
	[ "$(id -u)" = 0 ] || die "需要 root 权限。请先执行 sudo -i，再运行本命令"
	[ "$(uname -s)" = Linux ] || die "只支持 Linux"
	[ -d /run/systemd/system ] || die "当前系统没有使用 systemd"
	check_space /var 102400
	check_space /etc 1024
	# 软件包自带的默认配置可以直接替换，管理员改过的不行。
	if [ -f "$CONF" ] && ! ours && [ "$replace" = 0 ] && grep -E '^Server(Active)?=' "$CONF" | grep -qv '=127\.0\.0\.1$'; then
		die "$CONF 已用于其他监控，未做任何改动。确认可以替换后加上 --replace"
	fi
	install_package
	# 软件包就绪后才使用安装码，避免下载失败时浪费一次。
	mac=$(cat /sys/class/net/*/address 2>/dev/null | grep -v '^00:00:00:00:00:00$' | sort | head -n 1)
	redeem "$(cat /etc/machine-id 2>/dev/null)/$(plain "$(uname -n)")/$mac" "$(default_interface)"

	if [ -f "$CONF" ] && ! ours; then
		cp -p "$CONF" "$CONF.before-litemon"
	fi
	field key >"$PSK.new"
	cat >"$CONF.new" <<EOF
$MARK，重新执行安装命令会覆盖本文件
PidFile=/run/zabbix/zabbix_agentd.pid
LogType=system
Hostname=$(field node_id)

# 只主动上报，不监听任何端口
StartAgents=0
ServerActive=$(field server)
TLSConnect=psk
TLSPSKIdentity=$(field psk_identity)
TLSPSKFile=$PSK

$(key_rules)
EOF
	for f in "$PSK" "$CONF"; do
		secure "$f.new"
		mv "$f.new" "$f"
	done
	zabbix_agentd -c "$CONF" -t agent.ping >/dev/null || die "Agent 配置自检失败"
	systemctl enable zabbix-agent >/dev/null 2>&1
	restart_agent
	say "安装完成：$(field name)（$(field node_id)），分组 $(field group)"
	target=$(field server)
	if command -v bash >/dev/null 2>&1 && command -v timeout >/dev/null 2>&1 &&
		! timeout 5 bash -c "exec 3<>/dev/tcp/${target%:*}/${target##*:}" 2>/dev/null; then
		say "提醒：暂时连不上上报地址 $target，请检查两端防火墙。连通后会自动开始上报"
		exit 3
	fi
	say "约一分钟后可在面板看到数据"
}

pack() {
	case "$arch" in armv5te-soft | armv7a-hard | aarch64 | x86_64) ;; *) die "--arch 应为 armv5te-soft、armv7a-hard、aarch64 或 x86_64" ;; esac
	[ ! -e "$packdir" ] || die "目录 $packdir 已存在。每台设备使用各自的目录，请换一个名称"
	mkdir "$work/pack"
	for f in "collector/$arch/litemon-collector" collector/SHA256SUMS install-on-device.sh litemon-collector.init; do
		curl -fsS --max-time 60 -o "$work/pack/${f##*/}" "$server/$f" || die "面板没有提供 $f，请管理员重新构建入口镜像"
	done
	expected=$(awk -v f="$arch/litemon-collector" '{ sub(/^\.\//, "", $2); sub(/^\*/, "", $2) } $2 == f { print $1 }' "$work/pack/SHA256SUMS")
	if command -v sha256sum >/dev/null 2>&1; then
		actual=$(sha256sum "$work/pack/litemon-collector" | cut -d' ' -f1)
	else
		actual=$(shasum -a 256 "$work/pack/litemon-collector" | cut -d' ' -f1)
	fi
	[ -n "$expected" ] && [ "$expected" = "$actual" ] || die "采集器校验和不一致"
	redeem "pack/$(plain "$(uname -n)")/$(plain "$(pwd)")/$(plain "$packdir")" ""
	cat >"$work/pack/litemon.conf" <<EOF
device_id=$(field node_id)
key=$(field key)
gateway=$(field gateway)
interval=60
disk_mount=$(field mount)
disk_interval=300
interface=$(field interface)
uid=65534
EOF
	[ -z "$(field allow_public)" ] || echo "allow_public=yes" >>"$work/pack/litemon.conf"
	chmod 755 "$work/pack/litemon-collector" "$work/pack/install-on-device.sh" "$work/pack/litemon-collector.init"
	mv "$work/pack" "$packdir"
	say "已生成安装包 $packdir：$(field name)（$(field node_id)），分组 $(field group)"
	say "把整个目录复制到设备的 /tmp，先执行 sh install-on-device.sh --check，确认无误后再安装"
	say "安装包内有这台设备的密钥，复制完成后请删除本地目录"
}

uninstall() {
	[ "$(id -u)" = 0 ] || die "需要 root 权限。请先执行 sudo -i，再运行本命令"
	ours || die "没有找到由本脚本写入的配置"
	systemctl disable --now zabbix-agent >/dev/null 2>&1 || true
	rm -f /etc/zabbix/zabbix_agentd.conf /etc/zabbix/litemon.psk
	[ ! -f "$CONF.before-litemon" ] || mv "$CONF.before-litemon" "$CONF"
	say "已停止上报并删除配置。软件包 zabbix-agent 未卸载，请同时在面板撤销这台设备"
}

cleanup() {
	case "${work:-}" in /*/?*) rm -r "${work:?}" ;; esac
}

main() {
	server='' packdir='' arch='' name='' replace=0 action=install
	while [ $# -gt 0 ]; do
		case "$1" in
		--server | --pack | --arch | --hostname)
			[ -n "${2:-}" ] || die "$1 缺少内容"
			case "$1" in
			--server) server=${2%/} ;;
			--pack) packdir=$2 ;;
			--arch) arch=$2 ;;
			--hostname) name=$2 ;;
			esac
			shift
			;;
		--replace) replace=1 ;;
		--update) action=update ;;
		--uninstall) action=uninstall ;;
		*) die "未知选项 $1" ;;
		esac
		shift
	done
	if [ "$action" = uninstall ]; then
		uninstall
		return
	fi
	case "$server" in https://?*) ;; *) die "--server 应为 https 地址" ;; esac
	if [ "$action" = update ]; then
		update
		return
	fi
	need curl
	code=${LITEMON_CODE:-}
	unset LITEMON_CODE
	case "$code" in
	*[!0-9a-z_]*) die "安装码无效" ;;
	lmi_?*) ;;
	*) die "缺少安装码，请使用面板生成的完整命令" ;;
	esac
	work=$(mktemp -d)
	trap cleanup EXIT
	trap 'exit 130' INT TERM
	if [ -n "$packdir" ]; then
		kind=collector
		pack
	else
		name=${name:-$(uname -n)} kind=agent
		agent
	fi
}

# 全部定义读完才开始执行，下载中断时不会只运行一半。
main "$@"
