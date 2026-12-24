# syntax=docker/dockerfile:1
# 构建上下文为仓库根目录。基础镜像按摘要锁定，升级时同步修改 deploy/images.lock。
FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY adapter/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -buildid=' -o /out/ ./cmd/...

# 运行镜像只含一个静态二进制，没有 Shell 和包管理器。
FROM scratch AS adapter
COPY --from=build /out/adapter /adapter
USER 65532:65532
ENTRYPOINT ["/adapter"]

FROM scratch AS identity
COPY --from=build /out/identity /identity
USER 65532:65532
ENTRYPOINT ["/identity"]

FROM scratch AS provision
COPY --from=build /out/provision /provision
COPY templates/*.yaml /templates/
USER 65532:65532
ENTRYPOINT ["/provision"]
