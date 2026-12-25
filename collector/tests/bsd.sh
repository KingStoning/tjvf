#!/bin/sh
# 在 FreeBSD 11 或更新的系统上编译采集器并执行采样测试，只需要系统自带的编译器。
# PS5 的系统由 FreeBSD 11 改造而来，这里能发现大部分移植问题，但不能代替实机验证。
# 用法（在 collector 目录执行）：sh tests/bsd.sh [输出目录]
set -eu
[ "$(uname -s)" = FreeBSD ] || { echo "只能在 FreeBSD 上执行" >&2; exit 2; }
out=${1:-build/freebsd}
mkdir -p "$out"
flags='-std=gnu99 -O2 -Wall -Wextra -Wshadow -Wconversion -Wstrict-prototypes -Wmissing-prototypes -Wno-missing-braces -Werror'
"${CC:-cc}" $flags -Isrc -o "$out/test" tests/test_bsd.c src/sample.c
"$out/test"
"${CC:-cc}" $flags -DVERSION='"dev"' -DABI='"freebsd"' -o "$out/litemon-collector" src/*.c
"$out/litemon-collector" -V
