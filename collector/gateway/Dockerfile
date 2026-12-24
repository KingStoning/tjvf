# syntax=docker/dockerfile:1
# 构建上下文为仓库根目录。基础镜像按摘要锁定，升级时同步修改 deploy/images.lock。
FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY collector/gateway/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -buildid=' -o /out/gateway ./cmd/gateway \
 && mkdir /out/data

FROM scratch
COPY --from=build /out/gateway /gateway
# 与面板共用的登记卷由先启动的容器初始化，属主须一致。
COPY --from=build --chown=65532:65532 /out/data /run/enrolled
USER 65532:65532
EXPOSE 8460
HEALTHCHECK --interval=30s --timeout=5s CMD ["/gateway", "healthcheck"]
ENTRYPOINT ["/gateway"]
