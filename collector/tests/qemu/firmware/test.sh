#!/bin/sh
# 在固件中由 rcS 放到后台执行。第一次开机安装，第二次开机检查自启动并卸载，第三次确认已还原。
exec 2>&1
boot=$(sed -n 's/.*test\.boot=\([0-9]\).*/\1/p' /proc/cmdline)
sleep 6
ctl() { sh /etc/litemon-collector.init "$1"; }
pid() { for p in /proc/[0-9]*; do case "$(ls -l $p/exe 2>/dev/null)" in */litemon-collector) echo ${p#/proc/} ;; esac; done; }
snapshot() { (cd /etc && find . -type f -o -type l | sort | while read -r f; do ls -l "$f" | sed 's/^\([^ ]*\).*/\1/'; echo "$f"; cat "$f" 2>/dev/null; done | md5sum); }
usage() {
    p=$(pid)
    set -- "$1" $(cat /proc/$p/stat)
    echo "@@ usage phase=$1 rss_kb=$(awk '/^Rss/{s+=$2} END{print s}' /proc/$p/smaps)" \
        "ticks=$((${15} + ${16})) uptime=$(cut -d. -f1 /proc/uptime) uid=$(awk '/^Uid/{print $3}' /proc/$p/status)" \
        "written=$(awk '/^write_bytes/{print $2}' /proc/$p/io) files=$(ls -l /proc/$p/fd | awk '/->/{printf "%s,", $NF}')"
}
rootmode() { while read -r _ m t o _; do [ "$m" = / ] && r=${o%%,*}; done </proc/mounts; echo $r; }
echo "@@ ready kernel=$(uname -r) busybox=$(busybox | head -n 1 | cut -d' ' -f2) machine=$(uname -m) mem_kb=$(sed -n 's/^MemTotal: *\([0-9]*\).*/\1/p' /proc/meminfo) boot=$boot"
cp -r /opt/pack /tmp/pack
cd /tmp/pack
case $boot in
1)
    before=$(snapshot)
    echo "@@ etc $before"
    # 只读分区在没有 --remount 时必须拒绝。
    [ -z "$OPTIONS" ] || sh install-on-device.sh --i-can-recover >/dev/null 2>&1 || echo "@@ refused"
    sh install-on-device.sh --check $OPTIONS | sed 's/^/@@ check /'
    [ "$before" = "$(snapshot)" ] && echo "@@ check-unchanged"
    sh install-on-device.sh --i-can-recover $OPTIONS | sed 's/^/@@ install /'
    sh install-on-device.sh --i-can-recover $OPTIONS >/dev/null 2>&1 || echo "@@ twice-refused"
    [ "$(rootmode)" = "$ROOT" ] && echo "@@ root-mode-kept"
    sleep 14 # 首次上报会随机延后，最多一个周期
    ;;
2)
    sleep 19
    [ "$(pid | wc -l)" -eq 1 ] && echo "@@ autostarted"
    usage autostart
    if grep -q '^::respawn.*litemon' /etc/inittab 2>/dev/null; then
        kill $(pid); sleep 4
        [ -n "$(pid)" ] && echo "@@ respawned"
    else
        ctl start
        [ "$(pid | wc -l)" -eq 1 ] && echo "@@ no-duplicate"
    fi
    sh install-on-device.sh --uninstall $OPTIONS | sed 's/^/@@ uninstall /'
    sleep 3
    [ -z "$(pid)" ] && echo "@@ stopped"
    echo "@@ etc $(snapshot)"
    ls /usr/sbin/litemon* /etc/*litemon* 2>/dev/null | sed 's/^/@@ left /'
    ;;
3)
    sleep 3
    [ -z "$(pid)" ] && echo "@@ clean-boot"
    # 指定目录与开机脚本。安装后用户又修改了开机脚本，卸载时须保留用户的改动。
    before=$(cat /opt/hook.sh)
    sh install-on-device.sh --i-can-recover --dir /opt/keep --hook /opt/hook.sh $OPTIONS | sed 's/^/@@ hook /'
    ls /opt/keep | sed 's/^/@@ keep /'
    sh /opt/keep/litemon-collector.init stop
    sleep 1
    [ -z "$(pid)" ] && sh /opt/hook.sh >/dev/null && sleep 1
    [ "$(pid | wc -l)" -eq 1 ] && echo "@@ hook-starts"
    [ "$ROOT" = ro ] && mount -o remount,rw /
    echo '# 用户后来加入' >>/opt/hook.sh
    [ "$ROOT" = ro ] && mount -o remount,ro /
    sh install-on-device.sh --uninstall --dir /opt/keep $OPTIONS >/dev/null
    [ "$(cat /opt/hook.sh)" = "$before
# 用户后来加入" ] && [ -z "$(ls /opt/keep)" ] && [ -z "$(pid)" ] && echo "@@ hook-kept-user-change"
    grep -v '^$' /opt/hook.sh | sed 's/^/@@ after /'
    # 数据分区已满时不写入任何文件。
    sed 's|^disk_mount=.*|disk_mount=/tmp|' litemon.conf >/tmp/c && cat /tmp/c >litemon.conf
    dd if=/dev/zero of=/tmp/fill bs=1024 count=60000 2>/dev/null
    sh install-on-device.sh --i-can-recover $OPTIONS 2>&1 | sed 's/^/@@ full /'
    [ ! -e /etc/litemon.conf ] && echo "@@ full-refused"
    ;;
esac
echo "@@ off"
sleep 60
