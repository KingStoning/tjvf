# syntax=docker/dockerfile:1
# 与数据库同一镜像，保证 pg_dump 与服务端版本一致。age 负责加密并校验完整性。
FROM postgres:16.16-alpine3.25@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93
# 备份不经过原入口脚本，不需要 gosu。
RUN apk upgrade --no-cache && apk add --no-cache age && rm /usr/local/bin/gosu
COPY deploy/backup/backup.sh /usr/local/bin/backup
ENTRYPOINT ["/usr/local/bin/backup"]
CMD ["schedule"]
