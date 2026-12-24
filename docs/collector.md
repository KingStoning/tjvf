# 旧机采集器与网关

旧固件（如 Linux 2.6.39、4.1.0，BusyBox 1.18、1.24）按以下顺序选择接入方式：

1. 已有受保护的 SNMPv3 只读接口：由 Zabbix 轮询，不在设备上安装程序。
2. 有恢复手段、磁盘未满：安装只读采集器，数据经同网段的采集网关上报。
3. 其他情况：只检查可达性，面板显示“可达”。

**磁盘已满的设备禁止写入或自动清理。唯一的生产样机没有恢复手段时，不改动固件。**

## 采集器

单个静态程序，约 50 至 58 KB，不依赖设备上的动态库。只读取 `/proc` 中的固定统计值和一个数据分区的容量，不含执行命令、监听端口、创建进程或写文件的功能，发布前由 `make audit` 检查。

- 每 60 秒上报一次，只在内存中保留最新一条，不写闪存。
- 失败时逐步退避到 5 分钟，并加入随机延迟。
- 读取配置后切换为低权限用户运行。

## 网关

网关部署在设备所在的隔离网段，核对设备身份、时间和字段后写入监控中心。

- 每台设备使用独立密钥对记录签名（HMAC-SHA256），密钥与内容不能伪造或重放，但内容不加密。因此设备到网关的流量**只能在隔离网段内传输，不得跨公网**。
- 时钟偏差超过 90 秒的设备由网关协助校正时间戳，数据按网关收到的时间记录。
- 同一编号出现在两台设备上时，拒绝后出现的一台。
- 网关到监控中心使用 Zabbix trapper 协议，同样不加密。两者不在同一内网时，请经 VPN 连接。

与面板同机：在 `.env` 设置 `GATEWAYS=gw-01=一号网关`、`GATEWAY_ID=gw-01`、`GATEWAY_BIND=内网地址`，然后：

```bash
sudo docker compose --profile gateway up -d --wait
```

独立部署时，在网关主机运行同一镜像，设置 `GATEWAY_ID`、`ZABBIX_ADDR`，把登记表挂载到 `/run/registry/registry.json` 并设置 `REGISTRY_FILE`。监控中心一侧需在 `GATEWAYS` 中加入该编号并重新执行 `docker compose up -d`。

登记表修改后约 10 秒自动生效：

```json
{"devices": [{"id": "legacy-001", "key": "64 位十六进制密钥", "enabled": true}]}
```

## 安装到设备

### 选择架构

不能只凭固件名称推断架构。在设备上查看：

```bash
uname -m; cat /proc/cpuinfo
```

| 产物 | 适用 |
| --- | --- |
| `armv5te-soft` | ARM926 等 ARMv5TE，也可在多数 ARMv7 上运行 |
| `armv7a-hard` | 带 VFP 的 ARMv7-A，如 Cortex-A5 |
| `aarch64` | 64 位 ARM |
| `x86_64` | 64 位 x86 |

### 一键生成安装包

见 [AI 接入](ai-access.md#旧固件)，从面板或 AI 助手获得命令。

### 手工安装

1. 登记设备，取得密钥与登记表条目，见[管理员手册](admin-guide.md#接入设备)。
2. 把 `litemon-collector`、`install-on-device.sh`、`litemon-collector.init` 和填写好的 `litemon.conf` 放在同一目录，复制到设备的 `/tmp`。
3. 执行 `sh install-on-device.sh --check`，核对显示的数值与设备实际情况一致。
4. 执行 `sh install-on-device.sh --i-can-recover`。系统分区只读时加 `--dir 可写目录`。

脚本不修改固件和已有服务。找不到标准开机目录时，会提示需要手动加入开机脚本的那一行。

卸载：

```bash
sh install-on-device.sh --uninstall
```

## 供一键安装下载

把[构建](build.md#旧机采集器)产物放到 `deploy/collector/`，目录结构与 `collector/build/` 相同，无需重启：

```bash
cd collector && make release audit
for a in armv5te-soft armv7a-hard aarch64 x86_64; do install -Dm755 build/$a/litemon-collector ../deploy/collector/$a/litemon-collector; done
install -m644 build/SHA256SUMS ../deploy/collector/
```

## 排查

`litemon-collector -t -c /etc/litemon.conf` 采样 5 秒并打印结果，不连接网关。

| 现象 | 处理 |
| --- | --- |
| 自检提示格式错误或无法执行 | 架构不符 |
| 本机数值正常，面板没有数据 | 核对网关地址与密钥，查看网关日志 |
| CPU 或速率为空 | 首次采样、重启或计数器回绕，下一周期恢复 |
| 内存标为“估算” | 旧内核没有 `MemAvailable`，属正常 |
