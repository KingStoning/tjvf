#!/bin/sh
# 检查脚本语法。设备端脚本还要避开部分旧版 BusyBox shell 会出错的写法。
set -eu
cd "$(dirname "$0")/../.."
for f in deploy/install/*.sh deploy/scripts/*.sh deploy/backup/*.sh collector/init/*.init collector/scripts/*.sh collector/tests/*.sh collector/tests/qemu/*.sh collector/tests/qemu/firmware/*; do
	sh -n "$f"
done
# 官方 BusyBox 1.18.4 ARM 程序中，elif A && B 成立时不执行任何分支，until A || B 不会退出。
# 厂商当年编译的版本可能也有同样的问题，且不会报错。
if grep -nE '^[^#]*(elif|until) .*(&&|\|\|)' deploy/install/install-on-device.sh collector/init/litemon-collector.init; then
	echo "以上写法在部分旧版 shell 中不能正确执行，请改为每次判断一个条件" >&2
	exit 1
fi
echo "脚本检查通过"
