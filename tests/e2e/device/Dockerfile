# 终端验收用的“旧设备”：2011 年的 Dropbear 0.53.1 与 BusyBox，另装 OpenSSH 供对照。
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS build
RUN apk add --no-cache build-base
RUN wget -qO /src.tgz https://matt.ucc.asn.au/dropbear/releases/dropbear-0.53.1.tar.gz \
 && echo "192538ca2a9ee778f12a2e8ddb6f098fa85dcb6457adc1cb40dd94b3c28f4df6  /src.tgz" | sha256sum -c && tar -xzf /src.tgz && cd dropbear-0.53.1 \
 && ./configure --disable-zlib --disable-lastlog --disable-utmp --disable-wtmp --disable-utmpx --disable-wtmpx \
    CFLAGS="-Os -std=gnu89 -fcommon -w -D_GNU_SOURCE" LDFLAGS=-static >/dev/null \
 && make -j4 PROGRAMS="dropbear dropbearkey" STATIC=1 >/dev/null && install -s dropbear dropbearkey /usr/local/bin/

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
RUN apk add --no-cache openssh-server && ssh-keygen -A && adduser -D ops && mkdir -p /etc/dropbear /run/sshd \
 && sed -i 's/^#\?PasswordAuthentication.*/PasswordAuthentication yes/' /etc/ssh/sshd_config
COPY --from=build /usr/local/bin/dropbear /usr/local/bin/dropbearkey /usr/local/bin/
