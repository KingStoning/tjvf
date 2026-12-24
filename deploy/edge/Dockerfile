# syntax=docker/dockerfile:1
# 构建上下文为仓库根目录。基础镜像按摘要锁定，升级时同步修改 deploy/images.lock。
FROM node:22-alpine3.25@sha256:83d923b3c7447fd998cbada9d918d67f64efc7375a104f4ce681f0e8cd496400 AS build
RUN npm install --global pnpm@11.5.1
WORKDIR /src
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm run build

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
# 使用发行版的 nginx，安全修复随构建更新。实际版本记录在物料清单中。
RUN apk upgrade --no-cache && apk add --no-cache 'nginx~1.30'
COPY deploy/edge/nginx.conf /etc/nginx/nginx.conf
COPY deploy/edge/security-headers.conf /etc/nginx/security-headers.conf
COPY --from=build /src/dist /usr/share/nginx/html
COPY --chmod=755 deploy/install/install.sh deploy/install/install-on-device.sh collector/init/litemon-collector.init /usr/share/nginx/install/
COPY web/LICENSE web/NOTICE web/MODIFICATIONS.md /usr/share/licenses/litemon-web/
EXPOSE 8443
# 不使用特权用户，配置与静态文件均为只读。
USER nginx
STOPSIGNAL SIGQUIT
CMD ["nginx", "-e", "/dev/stderr", "-g", "daemon off;"]
