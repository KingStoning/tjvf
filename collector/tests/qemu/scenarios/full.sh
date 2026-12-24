# 数据分区写满，且本机时钟错误；运行中时钟再次跳变。
dd if=/dev/zero of=/data/fill bs=1024 2>/dev/null
snapshot() { stat -c "%n %s %Y %i" /data /data/* | cksum; }
before=$(snapshot)
date 010203042001 >/dev/null
launch
sleep 25
date 010203042035 >/dev/null
sleep 20
usage full
[ "$before" = "$(snapshot)" ] && echo "@@ unchanged"
