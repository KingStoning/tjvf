#!/bin/sh
# 每日加密备份：
#   litemon-<时间>.dump.age  数据库（含模板、权限与历史）
#   litemon-<时间>.meta.age  镜像摘要、部署配置与审计日志
# 用法：backup schedule | now | healthcheck
set -eu
umask 077
DIR=/backup
KEEP_DAYS="${BACKUP_KEEP_DAYS:-14}"
log() { echo "$(date '+%F %T') $*"; }

[ -z "${POSTGRES_PASSWORD_FILE:-}" ] || PGPASSWORD=$(cat "$POSTGRES_PASSWORD_FILE") && export PGPASSWORD

# 先写临时文件，全部成功后才改名，避免留下看似完整的残缺备份。
encrypt() { # 名称 命令...
	name="$1"; shift
	fifo="$work/fifo"; mkfifo "$fifo"
	age -r "$BACKUP_RECIPIENT" -o "$DIR/.$name.part" <"$fifo" &
	encoder=$!
	status=0
	"$@" >"$fifo" || status=$?
	wait "$encoder" || status=1
	rm -f "$fifo"
	return "$status"
}

now() {
	# 空库也能成功导出，先确认监控中心的库结构存在。
	version=$(psql -XAtq -c 'select mandatory from dbversion' 2>/dev/null) && [ -n "$version" ] || { log "数据库不可用或尚未初始化"; return 1; }
	stamp=$(date -u +%Y%m%dT%H%M%SZ)
	work=$(mktemp -d)
	trap 'rm -rf "$work"; rm -f "$DIR"/.litemon-*.part' EXIT
	started=$(date +%s)
	encrypt "litemon-$stamp.dump.age" pg_dump --format=custom --no-owner || { log "数据库备份失败"; return 1; }
	encrypt "litemon-$stamp.meta.age" tar -C /data -cf - . || { log "配置备份失败"; return 1; }
	for kind in dump meta; do mv "$DIR/.litemon-$stamp.$kind.age.part" "$DIR/litemon-$stamp.$kind.age"; done
	(cd "$DIR" && sha256sum "litemon-$stamp".*.age >"litemon-$stamp.sha256")
	log "备份完成 litemon-$stamp $(du -h "$DIR/litemon-$stamp.dump.age" | cut -f1) 用时 $(($(date +%s) - started)) 秒"
	# 只在新备份成功后清理，且只清理本脚本生成的文件。升级核对清单（litemon-upgrade-*）由管理员自行删除。
	find "$DIR" -maxdepth 1 -type f -name 'litemon-[0-9]*' -mmin "+$((KEEP_DAYS * 1440))" -print -delete | while read -r f; do log "已删除过期备份 ${f##*/}"; done
	rm -rf "$work"; trap - EXIT
}

fresh() { [ -n "$(find "$DIR" -maxdepth 1 -name 'litemon-*.sha256' -mmin -1560 2>/dev/null | head -n 1)" ]; }

case "${1:-schedule}" in
now) now ;;
healthcheck) fresh ;; # 26 小时内应有一份完整备份
schedule)
	case "$BACKUP_RECIPIENT" in age1*) ;; *) log "BACKUP_RECIPIENT 不是有效的 age 公钥"; exit 1 ;; esac
	fresh || (now) || log "首次备份失败，将在计划时间重试"
	while :; do
		target=$(date -d "$(date +%F) $BACKUP_TIME" +%s)
		current=$(date +%s)
		[ "$target" -gt "$current" ] || target=$((target + 86400))
		sleep $((target - current)) &
		wait $!
		# 在子 Shell 中执行，失败不影响下一次。
		(now) || log "备份失败，请检查备份位置与数据库"
	done
	;;
*) echo "用法：backup schedule | now | healthcheck" >&2; exit 2 ;;
esac
