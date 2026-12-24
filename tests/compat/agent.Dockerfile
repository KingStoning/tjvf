# 验证主机安装脚本用的系统镜像：在官方基础镜像上补齐 systemd 与 curl，其余保持原样。
# 用法：docker build -t compat/ubuntu-24.04 --build-arg BASE=ubuntu:24.04 -f tests/compat/agent.Dockerfile tests/compat
ARG BASE
FROM ${BASE}
# CentOS Linux 7 已停止维护，官方软件源移到了归档站。
RUN if grep -qs 'CentOS Linux release 7' /etc/centos-release; then \
      sed -i 's|^mirrorlist=|#&|; s|^#* *baseurl=http://mirror.centos.org/centos/\$releasever|baseurl=https://vault.centos.org/7.9.2009|' /etc/yum.repos.d/CentOS-Base.repo; fi
RUN if command -v apt-get >/dev/null; then \
      apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends systemd systemd-sysv curl ca-certificates procps >/dev/null; \
    elif command -v dnf >/dev/null; then dnf install -y -q systemd procps-ng >/dev/null; fi
CMD ["/sbin/init"]
