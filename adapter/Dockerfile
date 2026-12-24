# syntax=docker/dockerfile:1
# 构建上下文为仓库根目录。基础镜像按摘要锁定，升级时同步修改 deploy/images.lock。
FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY adapter/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -buildid=' -o /out/ ./cmd/... \
 && mkdir /out/data

# 运行镜像只含一个静态二进制，没有 Shell 和包管理器。
FROM scratch AS adapter
COPY --from=build /out/adapter /adapter
USER 65532:65532
ENTRYPOINT ["/adapter"]

FROM scratch AS identity
COPY --from=build /out/identity /identity
# 新建数据卷沿用此目录的属主，服务才能以非 root 身份写入。
COPY --from=build --chown=65532:65532 /out/data /var/lib/audit
COPY --from=build --chown=65532:65532 /out/data /var/lib/assist
COPY --from=build --chown=65532:65532 /out/data /var/lib/enrolled
COPY --from=build --chown=65532:65532 /out/data /var/lib/operations
USER 65532:65532
ENTRYPOINT ["/identity"]

FROM scratch AS operations
COPY --from=build /out/operations /operations
# 访问堡垒机与更新服务时使用系统的 CA 证书。
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=65532:65532 /out/data /var/lib/operations
USER 65532:65532
ENTRYPOINT ["/operations"]

FROM scratch AS provision
COPY --from=build /out/provision /provision
COPY templates/*.yaml /templates/
COPY --from=build --chown=65532:65532 /out/data /run/token
COPY --from=build --chown=65532:65532 /out/data /run/assist-token
COPY --from=build --chown=65532:65532 /out/data /run/operations-key
USER 65532:65532
ENTRYPOINT ["/provision"]
