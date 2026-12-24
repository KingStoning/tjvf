#!/bin/sh
# 升级前后的核对。屏幕上只显示数量，不显示密钥、设备编号与名称。
# 用法：scripts/upgrade.sh status          显示提交号、版本、数据库与探针类型，只读
#       scripts/upgrade.sh before          升级前：备份，加密保存部署配置，导出核对清单
#       scripts/upgrade.sh after [清单]    升级后：与升级前的清单逐项比较，有丢失、重复或权限扩大时返回失败
# before 须在构建新镜像之后、docker compose up 之前执行。
set -eu
cd "$(dirname "$0")/.."
umask 077
die() { echo "错误：$*" >&2; exit 1; }
get_env() { sed -n "s/^$1=//p" .env | tail -n 1; }
[ -r .env ] || die "没有找到 .env，请在部署目录中以 root 执行"
version=$(get_env LITEMON_VERSION)
dir=$(get_env BACKUP_DIR)
[ -d "$dir" ] || die "备份目录 $dir 不存在"
! git -C "$dir" rev-parse --is-inside-work-tree >/dev/null 2>&1 || die "备份目录在代码仓库内，请换到仓库以外的位置"

volume() { # 身份服务实际使用的数据卷。不能只写卷的简称，那样会挂上一个新建的空卷
	name=$(docker inspect -f "{{range .Mounts}}{{if eq .Destination \"/var/lib/$1\"}}{{.Name}}{{end}}{{end}}" "$(docker compose ps -aq identity)")
	[ -n "$name" ] || die "没有找到身份服务的数据卷 $1，请确认服务正在运行"
	echo "$name"
}
inventory() { # 参数传给 provision inventory
	assist=$(volume assist) enrolled=$(volume enrolled)
	docker compose run --rm --no-deps -T -v "$assist:/data/assist:ro" -v "$enrolled:/data/enrolled:ro" -v "$PWD/secrets/registry:/data/registry:ro" \
		provision inventory "$@"
}
query() { docker compose exec -T postgres psql -XAtq -U zabbix -d zabbix -c "$1"; }

status() {
	echo "提交号：$(git -c safe.directory='*' rev-parse HEAD 2>/dev/null || echo 未知，不是 git 目录)"
	echo "配置中的版本：$version"
	echo "正在运行的镜像："
	docker compose ps -q | while read -r id; do docker inspect -f '  {{.Config.Image}}  {{.Image}}' "$id"; done
	echo "数据库：PostgreSQL $(query 'show server_version')，Zabbix 库结构 $(query "select mandatory || ' / ' || optional from dbversion")"
}

case "${1:-}" in
status)
	status
	inventory >/dev/null
	;;
before)
	docker image inspect "litemon/provision:$version" >/dev/null 2>&1 || die "还没有构建 $version 的镜像，请先执行 docker compose build"
	stamp=$(date -u +%Y%m%dT%H%M%SZ)
	base="$dir/litemon-upgrade-$stamp"
	echo "[1/3] 备份数据库、审计日志与接入信息"
	docker compose exec -T backup backup now
	echo "[2/3] 加密保存部署配置、证书、密钥与镜像摘要"
	work=$(mktemp -d)
	trap 'rm -rf "${work:?}"; rm -f "$base.host.age.part" "$base.inventory.json.part"' EXIT
	status >"$work/status.txt"
	docker volume ls --format '{{.Name}} {{.Mountpoint}}' | grep '^litemon-' >"$work/volumes.txt" || true
	set -- .env secrets certs config compose.yaml images.lock
	tar -C .. -cf "$work/templates.tar" templates
	tar -cf - "$@" -C "$work" status.txt volumes.txt templates.tar |
		docker run --rm -i --network none --entrypoint age "litemon/backup:$version" -r "$(get_env BACKUP_RECIPIENT)" >"$base.host.age.part"
	[ "$(head -c 21 "$base.host.age.part")" = "age-encryption.org/v1" ] || die "部署配置加密失败"
	mv "$base.host.age.part" "$base.host.age"
	echo "[3/3] 导出核对清单"
	inventory >"$base.inventory.json.part"
	mv "$base.inventory.json.part" "$base.inventory.json"
	echo "完成。文件在 $dir，名称以 litemon-upgrade-$stamp 开头，其中不含明文密钥。现在可以执行 docker compose up -d --wait"
	;;
after)
	list=${2:-$(find "$dir" -maxdepth 1 -name 'litemon-upgrade-*.inventory.json' | sort | tail -n 1)}
	[ -r "$list" ] || die "没有找到升级前的清单，请确认升级前执行过 scripts/upgrade.sh before"
	echo "与 ${list##*/} 比较"
	inventory --compare - <"$list"
	;;
*) sed -n '2,6p' "$0"; exit 2 ;;
esac
