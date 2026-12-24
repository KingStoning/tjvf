# 正常上报 → 断网并更名网卡 → 恢复。配置中网卡留空，应自动跟随默认路由。
launch
sleep 25
usage online
ifconfig eth0 down
ip link set eth0 name wan0
echo "@@ mark down"
sleep 25
usage offline
ifconfig wan0 10.0.2.15 netmask 255.255.255.0 up
route add default gw 10.0.2.2
echo "@@ mark up"
sleep 25
usage recovered
