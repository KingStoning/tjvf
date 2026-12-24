#!/bin/sh
# 检查所有外部镜像均按摘要锁定，且与 images.lock 一致。
set -eu
cd "$(dirname "$0")/../.."
used=$(mktemp) locked=$(mktemp)
trap 'rm -f "$used" "$locked"' EXIT
{
	sed -n 's/^ *image: *//p' deploy/compose.yaml | grep -v '^litemon/'
	sed -n 's/^FROM \([^ ]*\).*/\1/p' adapter/Dockerfile collector/gateway/Dockerfile deploy/*/Dockerfile | grep -vx scratch
} | sort -u >"$used"
awk '!/^#/ && NF == 3 { print $2 "@" $3 }' deploy/images.lock | sort -u >"$locked"
diff "$locked" "$used" && echo "镜像摘要一致，共 $(wc -l <"$used") 个"
