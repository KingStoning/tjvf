# 数据分区以只读方式挂载；经样例启停脚本启动和停止。
mount -o remount,ro /data
/etc/init.d/litemon-collector start
sleep 25
PID=$(cat /var/run/litemon-collector.pid)
usage readonly
/etc/init.d/litemon-collector stop
sleep 1
[ -d /proc/$PID ] || echo "@@ stopped"
: > /tmp/log
