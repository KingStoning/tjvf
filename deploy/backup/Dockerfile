# syntax=docker/dockerfile:1
# 与数据库同一镜像，保证 pg_dump 与服务端版本一致。age 负责加密并校验完整性。
FROM postgres:16.16-alpine3.24@sha256:42914b05f8e415ea80eb523e0e969468b03c9275dbe9de3fe7d465d2b0f3b7c9
RUN apk add --no-cache age
COPY deploy/backup/backup.sh /usr/local/bin/backup
ENTRYPOINT ["/usr/local/bin/backup"]
CMD ["schedule"]
