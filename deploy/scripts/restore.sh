#!/bin/sh
# 在新的独立卷中恢复数据库备份，核验后可切换。原卷始终保留。
# 用法：scripts/restore.sh <备份名，如 litemon-20260101T000000Z> --identity <离线私钥> [--switch] [--files 空目录]
# 不带 --switch 时只做恢复演练，不影响正在运行的服务。--files 把审计日志、密钥摘要与任务记录另外解到指定目录。
set -eu
cd "$(dirname "$0")/.."
name='' identity='' switch=0 files=''
while [ $# -gt 0 ]; do
	case "$1" in
	--identity) identity="${2:?缺少私钥文件}"; shift 2 ;;
	--switch) switch=1; shift ;;
	--files) files="${2:?缺少目录}"; shift 2 ;;
	-*) sed -n '2,4p' "$0"; exit 2 ;;
	*) name="$1"; shift ;;
	esac
done
die() { echo "错误：$*" >&2; exit 1; }
say() { echo "[$(($(date +%s) - started)) 秒] $*"; }
get_env() { sed -n "s/^$1=//p" .env | tail -n 1; }
started=$(date +%s)
echo "$name" | grep -Eq '^litemon-[0-9]{8}T[0-9]{6}Z$' || die "请给出备份名，例如 litemon-20260101T000000Z"
[ -r "$identity" ] || die "请用 --identity 指定私钥文件"
identity=$(readlink -f "$identity")
if [ -n "$files" ]; then
	mkdir -p "$files"
	[ -z "$(ls -A "$files")" ] || die "目录 $files 不是空的"
	files=$(readlink -f "$files")
fi
dir=$(get_env BACKUP_DIR)
image=$(sed -n 's/^    image: \(postgres:.*\)$/\1/p' compose.yaml)
tool="litemon/backup:$(get_env LITEMON_VERSION)"

(cd "$dir" && sha256sum -c "$name.sha256" >/dev/null) || die "备份校验和不一致或文件缺失"
say "校验和一致"

volume="litemon-pgdata-$(echo "$name" | cut -c9- | tr 'TZ' 't-' | tr -d -)-$started"
box="litemon-restore-$started"
finish() {
	status=$?
	docker rm -f "$box" >/dev/null 2>&1 || true
	[ "$status" = 0 ] || echo "恢复未完成。运行中的数据没有改动，未完成的卷 $volume 可在确认后删除" >&2
}
trap finish EXIT
docker volume create "$volume" >/dev/null
docker run -d --name "$box" --network none -v "$volume:/var/lib/postgresql/data" \
	-v "$PWD/secrets/postgres_password:/run/secrets/postgres_password:ro" \
	-e POSTGRES_USER=zabbix -e POSTGRES_DB=zabbix -e POSTGRES_PASSWORD_FILE=/run/secrets/postgres_password \
	"$image" postgres -c maintenance_work_mem=256MB -c max_wal_size=4GB >/dev/null
# 初始化阶段的临时实例只监听套接字，经 TCP 检查可避开它。
i=0
until docker exec "$box" pg_isready -q -h 127.0.0.1 -U zabbix -d zabbix; do
	i=$((i + 1)); [ "$i" -lt 60 ] || die "临时数据库没有就绪"
	sleep 1
done
say "独立卷 $volume 已就绪"

# 解密在无网络的容器内完成。内容被改动时 age 中止输出，pg_restore 随之失败并整体回滚。
docker run --rm --network none -v "$dir:/backup:ro" -v "$identity:/identity:ro" --entrypoint sh "$tool" \
	-c 'exec age -d -i /identity "/backup/$0.dump.age"' "$name" |
	docker exec -i "$box" pg_restore --exit-on-error --no-owner --single-transaction -U zabbix -d zabbix || die "写入数据库失败"
say "数据写入完成"

query() { docker exec "$box" psql -XAtq -v ON_ERROR_STOP=1 -U zabbix -d zabbix -c "$1"; }
docker exec "$box" vacuumdb -q --analyze-only -U zabbix -d zabbix
hosts=$(query "select count(*) from hosts where status in (0, 1) and flags = 0")
users=$(query "select count(*) from users")
version=$(query "select mandatory from dbversion")
latest=$(query "select coalesce(to_char(to_timestamp(max(clock)) at time zone 'UTC', 'YYYY-MM-DD HH24:MI:SS'), '无') from history")
[ "$users" -gt 0 ] && [ -n "$version" ] || die "恢复后的数据不完整"
say "核验：主机 $hosts 台，账号 $users 个，库结构版本 $version，最后一条历史 $latest UTC"
docker stop -t 60 "$box" >/dev/null

# 数据库以外的状态。只统计数量，解密内容留在内存中；加 --files 时写到指定目录。
if [ -n "$files" ]; then set -- -v "$files:/meta"; else set -- --tmpfs /meta:mode=700; fi
# shellcheck disable=SC2016
docker run --rm --network none --tmpfs /tmp:mode=700 "$@" -v "$dir:/backup:ro" -v "$identity:/identity:ro" --entrypoint sh "$tool" -c '
	age -d -i /identity "/backup/$0.meta.age" >/tmp/meta.tar && tar -xf /tmp/meta.tar -C /meta && cd /meta || exit 1
	lines() { if [ -f "$1" ]; then wc -l <"$1" | tr -d " "; else echo 0; fi; }
	echo "核验：审计 $(lines audit/audit.jsonl) 条，终端与升级审计 $(lines operations/audit/audit.jsonl) 条，任务 $(find operations/tasks -name "*.json" 2>/dev/null | wc -l | tr -d " ") 项"
' "$name" || die "审计与任务记录无法解密，或内容不完整"

if [ "$switch" = 0 ]; then
	echo "演练完成，总用时 $(($(date +%s) - started)) 秒。卷 $volume 可用于切换，或确认后删除：docker volume rm $volume"
	exit 0
fi

old=$(get_env PG_VOLUME)
say "停止写入"
docker compose stop edge operations adapter identity zabbix-web zabbix-server backup postgres >/dev/null 2>&1
sed "s/^PG_VOLUME=.*/PG_VOLUME=$volume/" .env >.env.tmp && cat .env.tmp >.env && rm -f .env.tmp
docker compose up -d --wait --wait-timeout 600
say "服务已恢复"
echo "原卷 $old 已保留，用于排查。需要切回时把 .env 中的 PG_VOLUME 改为 $old，再执行 docker compose up -d --wait"
