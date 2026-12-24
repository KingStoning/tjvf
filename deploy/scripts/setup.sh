#!/bin/sh
# 首次部署准备：生成 .env、密钥与备份密钥对，并检查配置。不会覆盖已有文件，可重复执行。
# 用法：scripts/setup.sh --backup-dir /mnt/backup/litemon [--self-signed 域名]
# --self-signed 只用于预发布环境，正式环境请放入受信任的证书。
set -eu
cd "$(dirname "$0")/.."
backup_dir='' domain=''
while [ $# -gt 0 ]; do
	case "$1" in
	--backup-dir) backup_dir="${2:?缺少备份目录}"; shift 2 ;;
	--self-signed) domain="${2:?缺少域名}"; shift 2 ;;
	*) sed -n '2,4p' "$0"; exit 2 ;;
	esac
done
die() { echo "错误：$*" >&2; exit 1; }
for tool in docker openssl; do command -v "$tool" >/dev/null || die "未找到 $tool"; done
docker compose version >/dev/null 2>&1 || die "需要 Docker Compose v2"

set_env() { # 名称 值
	awk -v k="$1" -v v="$2" 'index($0, k "=") == 1 { print k "=" v; done = 1; next } { print } END { if (!done) print k "=" v }' .env >.env.tmp
	cat .env.tmp >.env && rm -f .env.tmp
}
get_env() { sed -n "s/^$1=//p" .env | tail -n 1; }

[ -f .env ] || cp .env.sample .env
chmod 600 .env

# 目录只有 root 能进入；文件须能被容器内的不同非特权用户读取。
mkdir -p secrets/registry && chmod 700 secrets
umask 022
secret() { # 文件 字节数
	[ -s "secrets/$1" ] || { openssl rand -hex "$2" >"secrets/$1"; echo "已生成 secrets/$1"; }
}
secret postgres_password 24
secret zabbix_admin_password 16
secret panel_admin_password 12
secret agent_enroll_psk 32
secret session_key 32
[ -f secrets/registry/registry.json ] || echo '{"devices":[]}' >secrets/registry/registry.json

if [ -n "$domain" ] && [ ! -e certs/fullchain.pem ]; then
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 90 -subj "/CN=$domain" \
		-addext "subjectAltName=DNS:$domain" -keyout certs/privkey.pem -out certs/fullchain.pem 2>/dev/null
	chmod 644 certs/privkey.pem && chmod 700 certs
	echo "已生成自签名证书，仅限预发布环境使用"
fi

[ -z "$backup_dir" ] || set_env BACKUP_DIR "$backup_dir"
backup_dir=$(get_env BACKUP_DIR)
[ -n "$backup_dir" ] || die "请用 --backup-dir 指定备份目录"
case "$backup_dir" in /*) ;; *) die "备份目录应为绝对路径" ;; esac
mkdir -p "$backup_dir" && chmod 700 "$backup_dir"
[ "$(stat -c %d "$backup_dir")" != "$(stat -c %d .)" ] || echo "提醒：备份目录与部署目录在同一文件系统，磁盘损坏时会一起丢失"

if [ -z "$(get_env BACKUP_RECIPIENT)" ]; then
	# 占位公钥只用于通过 Compose 的变量检查，不写入 .env。
	export BACKUP_RECIPIENT=pending
	docker image inspect "litemon/backup:$(get_env LITEMON_VERSION)" >/dev/null 2>&1 || docker compose build backup
	(umask 077; docker compose run --rm --no-deps -T --entrypoint age-keygen backup >secrets/backup_identity.tmp 2>/dev/null) || {
		rm -f secrets/backup_identity.tmp; die "生成备份密钥失败"; }
	unset BACKUP_RECIPIENT
	mv secrets/backup_identity.tmp secrets/backup_identity
	set_env BACKUP_RECIPIENT "$(sed -n 's/^# public key: //p' secrets/backup_identity)"
	echo "已生成 secrets/backup_identity。请立即转存到离线位置并从本机删除，丢失后备份无法恢复"
fi

for name in TLS_CERT TLS_KEY; do
	file=$(get_env "$name")
	[ -r "$file" ] || die "证书文件 $file 不存在。请放入证书，或在预发布环境使用 --self-signed"
done
openssl x509 -in "$(get_env TLS_CERT)" -noout -checkend 604800 >/dev/null || die "证书已过期或将在 7 天内过期"
docker compose config --quiet
[ "$(df -Pm "$(docker info -f '{{.DockerRootDir}}')" | awk 'NR == 2 { print $4 }')" -ge 10240 ] || echo "提醒：Docker 数据目录可用空间不足 10 GiB"
echo "配置检查通过。接下来执行：docker compose build && docker compose up -d --wait"
echo "面板管理员：$(get_env PANEL_ADMIN_USER)，初始密码保存在 secrets/panel_admin_password"
