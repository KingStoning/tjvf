# 旧固件采集器构建。
#
#   make            本机构建，便于开发调试
#   make test       单元测试（启用地址与未定义行为检查）
#   make release    交叉构建全部 ABI，需要 zig（见 docs/build.md）
#   make audit      检查发布产物的体积、静态链接与禁用符号
#   make ps5        构建 PS5 程序，需要另行安装 ps5-payload-sdk（见 docs/collector.md）
#   make bsd-check  交叉编译 FreeBSD 版本，只确认 PS5 所用的采样代码可以编译，需要 zig

VERSION ?= 1.2.0
SRC := src/config.c src/dns.c src/main.c src/report.c src/sample.c src/sha256.c
HDR := $(wildcard src/*.h)
B := build

WARN := -Wall -Wextra -Wshadow -Wconversion -Wstrict-prototypes -Wmissing-prototypes -Wno-missing-braces
BASE := -std=gnu99 $(WARN) -D_GNU_SOURCE -D_FILE_OFFSET_BITS=64 -DVERSION='"$(VERSION)"'
SIZE := -Os -ffunction-sections -fdata-sections -fno-asynchronous-unwind-tables -fstack-protector-strong \
        -static -Wl,--gc-sections -Wl,-z,relro -Wl,-z,now

ZIG ?= zig
# ABI 名称 = zig 目标 + CPU。按实机的指令集、浮点 ABI 选择，不能只凭固件名称推断。
TARGETS := armv5te-soft armv7a-hard aarch64 x86_64
ZT_armv5te-soft := -target arm-linux-musleabi -mcpu=arm926ej_s
ZT_armv7a-hard  := -target arm-linux-musleabihf -mcpu=cortex_a5
ZT_aarch64      := -target aarch64-linux-musl
ZT_x86_64       := -target x86_64-linux-musl

$(B)/litemon-collector: $(SRC) $(HDR)
	@mkdir -p $(@D)
	$(CC) $(BASE) -O2 -g -o $@ $(SRC)

$(B)/test: tests/test.c $(filter-out src/main.c,$(SRC)) $(HDR)
	@mkdir -p $(@D)
	$(CC) $(BASE) -O1 -g -Isrc -fsanitize=address,undefined -fno-sanitize-recover=all -o $@ tests/test.c $(filter-out src/main.c,$(SRC))

# PS5 的系统由 FreeBSD 11 改造而来。SDK 不在仓库中，因此不列入 TARGETS，入口镜像与一键安装也不包含。
# 加载器不能传递命令行选项，另外生成一个只做自检的程序。
PS5_PAYLOAD_SDK ?= /opt/ps5-payload-sdk
PS5_CONF ?= /data/litemon/litemon.conf
PS5_CC := $(PS5_PAYLOAD_SDK)/bin/prospero-clang
BSD_SRC := $(SRC) src/sample_bsd.c

.PHONY: test release audit ps5 bsd-check clean
test: $(B)/test
	cd tests && ../$(B)/test

release: $(TARGETS:%=$(B)/%/litemon-collector)
	cd $(B) && sha256sum $(TARGETS:%=%/litemon-collector) > SHA256SUMS && cat SHA256SUMS

$(B)/%/litemon-collector: $(SRC) $(HDR) Makefile
	@mkdir -p $(@D)
	$(ZIG) cc $(ZT_$*) $(BASE) -DABI='"$*"' $(SIZE) -g -o $@.debug $(SRC)
	$(ZIG) cc $(ZT_$*) $(BASE) -DABI='"$*"' $(SIZE) -s -o $@ $(SRC)

audit: release
	sh tests/audit.sh $(B) $(TARGETS)

ps5: $(B)/ps5-x86_64/litemon-collector.elf $(B)/ps5-x86_64/litemon-check.elf
	cd $(B)/ps5-x86_64 && sha256sum *.elf

$(B)/ps5-x86_64/litemon-check.elf: PS5_FLAGS := -DSELF_TEST=1
$(B)/ps5-x86_64/%.elf: $(BSD_SRC) $(HDR) Makefile
	@[ -x "$(PS5_CC)" ] || { echo "没有找到 $(PS5_CC)，请先安装 ps5-payload-sdk 并设置 PS5_PAYLOAD_SDK" >&2; exit 1; }
	@mkdir -p $(@D)
	$(PS5_CC) $(BASE) -Os -DABI='"ps5-x86_64"' -DCONFIG_PATH='"$(PS5_CONF)"' $(PS5_FLAGS) -o $@ $(BSD_SRC)

bsd-check: $(BSD_SRC) $(HDR)
	@mkdir -p $(B)
	$(ZIG) cc -target x86_64-freebsd $(BASE) -Werror -Os -o $(B)/bsd-check $(BSD_SRC)

clean:
	rm -rf $(B)
