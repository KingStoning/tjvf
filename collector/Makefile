# 旧固件采集器构建。
#
#   make            本机构建，便于开发调试
#   make test       单元测试（启用地址与未定义行为检查）
#   make release    交叉构建全部 ABI，需要 zig（见 docs/build.md）
#   make audit      检查发布产物的体积、静态链接与禁用符号

VERSION ?= 1.2.0
SRC := src/config.c src/dns.c src/main.c src/report.c src/sample.c src/sha256.c
HDR := $(wildcard src/*.h)
B := build

WARN := -Wall -Wextra -Wshadow -Wconversion -Wstrict-prototypes -Wmissing-prototypes -Wno-missing-braces
BASE := -std=gnu99 $(WARN) -D_GNU_SOURCE -D_FILE_OFFSET_BITS=64 -DVERSION='"$(VERSION)"'
SIZE := -Os -ffunction-sections -fdata-sections -fno-asynchronous-unwind-tables -fstack-protector-strong \
        -static -Wl,--gc-sections -Wl,-z,relro -Wl,-z,now

ZIG ?= zig
SH4_CC ?= sh4-litemon-cc
SH4EB_CC ?= sh4eb-litemon-cc
# ABI 名称 = 目标 + CPU。按实机的指令集、端序与浮点 ABI 选择，不能只凭固件名称推断。
TARGETS := armv5te-soft armv7a-hard aarch64 x86_64 sh4 sh4eb
ZIG_TARGETS := armv5te-soft armv7a-hard aarch64 x86_64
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

.PHONY: test release audit clean
test: $(B)/test
	cd tests && ../$(B)/test

release: $(TARGETS:%=$(B)/%/litemon-collector)
	cd $(B) && sha256sum $(TARGETS:%=%/litemon-collector) > SHA256SUMS && cat SHA256SUMS

$(ZIG_TARGETS:%=$(B)/%/litemon-collector): $(B)/%/litemon-collector: $(SRC) $(HDR) Makefile
	@mkdir -p $(@D)
	$(ZIG) cc $(ZT_$*) $(BASE) -DABI='"$*"' $(SIZE) -g -o $@.debug $(SRC)
	$(ZIG) cc $(ZT_$*) $(BASE) -DABI='"$*"' $(SIZE) -s -o $@ $(SRC)

$(B)/sh4/litemon-collector: $(SRC) $(HDR) Makefile
	@mkdir -p $(@D)
	$(SH4_CC) $(BASE) -DABI='"sh4"' $(SIZE) -g -o $@.debug $(SRC)
	$(SH4_CC) $(BASE) -DABI='"sh4"' $(SIZE) -s -o $@ $(SRC)

$(B)/sh4eb/litemon-collector: $(SRC) $(HDR) Makefile
	@mkdir -p $(@D)
	$(SH4EB_CC) $(BASE) -DABI='"sh4eb"' $(SIZE) -g -o $@.debug $(SRC)
	$(SH4EB_CC) $(BASE) -DABI='"sh4eb"' $(SIZE) -s -o $@ $(SRC)

audit: release
	sh tests/audit.sh $(B) $(TARGETS)

clean:
	rm -rf $(B)
