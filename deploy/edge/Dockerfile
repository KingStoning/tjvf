# syntax=docker/dockerfile:1
# 构建上下文为仓库根目录。基础镜像按摘要锁定，升级时同步修改 deploy/images.lock。
FROM node:22-alpine3.25@sha256:83d923b3c7447fd998cbada9d918d67f64efc7375a104f4ce681f0e8cd496400 AS build
RUN npm install --global pnpm@11.5.1
WORKDIR /src
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm run build

# 旧机采集器：交叉编译全部架构，并检查体积、链接方式与禁用的系统调用。
FROM debian:13-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS collector
RUN apt-get update && apt-get install -y --no-install-recommends binutils ca-certificates curl file make python3-pip xz-utils \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY collector/zig.txt collector/sh4-toolchain.txt ./
COPY collector/scripts/ scripts/
# 编译器均按摘要校验。网络较慢时可用构建参数 PIP_INDEX_URL 指定镜像站。
ARG PIP_INDEX_URL=https://pypi.org/simple
RUN python3 -m pip install --no-cache-dir --break-system-packages --require-hashes -r zig.txt \
 && scripts/setup-sh4.sh /opt/sh4 --clean-cache
COPY collector/Makefile ./
COPY collector/src/ src/
COPY collector/tests/audit.sh tests/
RUN make -j"$(nproc)" release audit ZIG='python3 -m ziglang' SH4_CC=/opt/sh4/bin/sh4-litemon-cc SH4EB_CC=/opt/sh4/bin/sh4eb-litemon-cc \
 && for a in armv5te-soft armv7a-hard aarch64 x86_64 sh4 sh4eb; do install -Dm644 "build/$a/litemon-collector" "/out/$a/litemon-collector"; done \
 && install -m644 build/SHA256SUMS /out/

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
# 使用发行版的 nginx，安全修复随构建更新。实际版本记录在物料清单中。
RUN apk upgrade --no-cache && apk add --no-cache 'nginx~1.30'
COPY deploy/edge/nginx.conf /etc/nginx/nginx.conf
COPY deploy/edge/security-headers.conf /etc/nginx/security-headers.conf
COPY --from=build /src/dist /usr/share/nginx/html
COPY --chmod=755 deploy/install/install.sh deploy/install/install-on-device.sh collector/init/litemon-collector.init /usr/share/nginx/install/
COPY --from=collector /out /usr/share/nginx/collector
COPY web/LICENSE web/NOTICE web/MODIFICATIONS.md /usr/share/licenses/litemon-web/
EXPOSE 8443
# 不使用特权用户，配置与静态文件均为只读。
USER nginx
STOPSIGNAL SIGQUIT
CMD ["nginx", "-e", "/dev/stderr", "-g", "daemon off;"]
