# syntax=docker/dockerfile:1
# 构建上下文为仓库根目录。基础镜像按摘要锁定，升级时同步修改 deploy/images.lock。
FROM node:22-alpine3.25@sha256:83d923b3c7447fd998cbada9d918d67f64efc7375a104f4ce681f0e8cd496400 AS build
RUN npm install --global pnpm@11.5.1
WORKDIR /src
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm run build

FROM nginxinc/nginx-unprivileged:stable-alpine3.24@sha256:f5116ed4606f3eb015dd4a8e28cb9b351476dc0ad4bc6e9f93b19cec130cdf03
COPY deploy/edge/nginx.conf /etc/nginx/nginx.conf
COPY deploy/edge/security-headers.conf /etc/nginx/security-headers.conf
COPY --from=build /src/dist /usr/share/nginx/html
COPY --chmod=755 deploy/install/install.sh deploy/install/install-on-device.sh collector/init/litemon-collector.init /usr/share/nginx/install/
COPY web/LICENSE web/NOTICE web/MODIFICATIONS.md /usr/share/licenses/litemon-web/
EXPOSE 8443
