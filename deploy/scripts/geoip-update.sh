#!/bin/sh
# 更新离线国家库（IP→国家），供面板显示国旗与世界地图。
# 数据来自 db-ip.com「IP to Country Lite」，许可 CC BY 4.0，见 deploy/geoip/README.md。
# 用法：scripts/geoip-update.sh     下载当月最新库到 deploy/geoip/
# 建议设为每月定时任务。库缺失或过期不影响监控与登录，只是不显示国旗与地图。
set -eu
cd "$(dirname "$0")/.."
umask 022
dir=geoip
dest="$dir/dbip-country-lite.csv.gz"
mkdir -p "$dir"
fetch() {
	url="https://download.db-ip.com/free/dbip-country-lite-$1.csv.gz"
	echo "尝试下载 $url"
	if command -v curl >/dev/null 2>&1; then
		curl -fSL --max-time 180 -o "$dest.tmp" "$url"
	else
		wget -O "$dest.tmp" "$url"
	fi
}
now=$(date -u +%Y-%m)
prev=$(date -u -d "last month" +%Y-%m 2>/dev/null || date -u -v-1m +%Y-%m 2>/dev/null || echo "")
ok=""
for m in "$now" "$prev"; do
	[ -n "$m" ] || continue
	if fetch "$m"; then ok=1; break; fi
done
if [ -z "$ok" ]; then
	echo "下载失败，请检查网络后重试" >&2
	rm -f "$dest.tmp"
	exit 1
fi
if ! gzip -t "$dest.tmp" 2>/dev/null; then
	echo "下载的文件不是有效的 gzip" >&2
	rm -f "$dest.tmp"
	exit 1
fi
mv "$dest.tmp" "$dest"
echo "已更新 $dest"
echo "重启适配服务后生效：docker compose up -d adapter"
