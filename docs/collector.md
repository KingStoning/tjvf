# 旧机采集器与网关

旧固件（如 Linux 2.4.x、2.6.39、4.1.0，BusyBox 1.18、1.24）按以下顺序选择接入方式：

1. 已有受保护的 SNMPv3 只读接口：由 Zabbix 轮询，不在设备上安装程序。
2. 有恢复手段、磁盘未满：安装只读采集器，数据经采集网关写入监控中心。
3. 其他情况：只检查可达性，面板显示“可达”。

**磁盘已满的设备禁止写入或自动清理。唯一的生产样机没有恢复手段时，不改动固件。**

## 采集器

单个静态程序，约 55 至 70 KB，运行时占用约 80 KB 内存，不依赖设备上的动态库。只读取 `/proc` 中的固定统计值和一个数据分区的容量，不含执行命令、监听端口、创建进程或写文件的功能，构建镜像时由 `make audit` 检查。

- 每 60 秒上报一次，只在内存中保留最新一条，不写闪存。
- 失败时逐步退避到 5 分钟，并加入随机延迟。网络恢复后立即重试（Linux 2.4 无 `/sys` 时按正常退避重试）。
- Linux 2.4 缺少 `CLOCK_MONOTONIC` 与 `statfs64` 时自动退回 `times()` 与 32 位 `statfs`；网卡连接与睡眠均通过旧版系统调用兼容。
- 读取配置后切换为低权限用户运行。
- 设备以编号和独立密钥识别，IP 变化不影响身份。
- 1.2.0 起在单独签名的请求头中报告自身版本与平台，报文内容不变。新旧采集器与新旧网关可以任意搭配，旧采集器在面板上显示“版本未知”。
- 上报是单向的。网关的应答只含状态码与时间，采集器不能接收指令、程序或下载地址。

## 网关

网关核对设备身份、时间和字段后写入监控中心。通常与面板同机运行，也可以放在设备所在的网段。

- 每台设备使用独立密钥对记录签名（HMAC-SHA256），网关的应答同样有签名。内容不能伪造、篡改或重放。
- 时钟偏差超过 90 秒的设备由网关协助校正时间戳，数据按网关收到的时间记录。
- 同一编号出现在两台设备上时，拒绝后出现的一台。
- 同时打开的连接数有上限（总计 512，每个来源 64），避免少数来源占满网关。

### 内容不加密

旧固件大多没有可用的 HTTPS，为了把体积与内存控制在最小，上报内容**有签名、不加密**。传输路径上的人可以看到设备编号、运行时间、CPU、内存、磁盘和流量的数值，但看不到密钥，也不能冒充设备或修改数据。

默认只接受内网地址。确认可以经公网传输时，由管理员显式打开：

| | 内网 | 公网 |
| --- | --- | --- |
| `LOCAL_GATEWAY_ADDR` | `192.168.1.10:8460` | `monitor.example.com:8460`，使用域名，服务器更换 IP 后设备会自动跟随 |
| `LOCAL_GATEWAY_PUBLIC` | `no` | `yes` |
| `GATEWAY_BIND` | 内网网卡的地址 | 公网所在网卡的地址，用 `ip -4 route get 1.1.1.1` 查看 `src` |
| 防火墙 | 只放行设备网段 | 放行 TCP 8460。设备 IP 不固定时来源不设限，由签名核验身份 |

域名若开启了 CDN 代理（例如 Cloudflare 的橙色云朵），设备无法连接 8460 端口。请为网关单独建立一个不经代理、直接指向服务器的域名，`AGENT_SERVER` 同理。

网关到监控中心使用 Zabbix trapper 协议，同样不加密。两者不在同一内网时，请经 VPN 连接。

### 启用

在 `deploy/.env` 设置上表中的三项，再设置：

```ini
COMPOSE_PROFILES=gateway
GATEWAYS=gw-01=一号网关
GATEWAY_ID=gw-01
```

然后在 `deploy` 目录执行：

```bash
sudo docker compose up -d --wait
```

独立部署时，在网关主机运行同一镜像，设置 `GATEWAY_ID`、`ZABBIX_ADDR`，把登记表挂载到 `/run/registry/registry.json` 并设置 `REGISTRY_FILE`。监控中心一侧需在 `GATEWAYS` 中加入该编号并重新执行 `docker compose up -d`。登记表修改后约 10 秒自动生效：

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
| `armv5te-soft` | ARM926 等 ARMv5TE，也可在多数 ARMv7 上运行。不确定时先用这个 |
| `armv7a-hard` | 带 VFP 的 ARMv7-A，如 Cortex-A5 |
| `aarch64` | 64 位 ARM |
| `x86_64` | 64 位 x86 |
| `sh4` | 32 位小端 SuperH SH-4 / SH-4A（如 SH7750、SH7751、ST40/STi71xx；经典 SH-4 标准浮点 ABI，不依赖 SH-4A 扩展） |
| `sh4eb` | 32 位大端 SuperH SH-4 / SH-4A（经典 SH-4 标准浮点 ABI，不依赖 SH-4A 扩展） |

部分老式 SH-4 内核的 `uname -m` 只显示 `sh4` 而不区分端序，可查看系统程序的 ELF 文件头第 6 字节确认（`01` 为小端 `sh4`，`02` 为大端 `sh4eb`）。无硬件 FPU 的精简变体（如 SH-4A-NOFPU / SH-4AL-DSP）需内核开启 FPU 仿真（`CONFIG_SH_FPU_EMU`）：

```bash
od -An -tx1 -j5 -N1 /bin/busybox
```

### 安装

1. 从面板或 AI 助手取得命令，见 [AI 接入](ai-access.md#旧固件)，在能访问面板的电脑上执行，生成 `litemon-pack` 目录。
2. 把目录复制到设备的 `/tmp`，例如：

   ```bash
   tar -cf - litemon-pack | ssh root@设备地址 'cd /tmp && tar -xf -'
   ```

3. 在设备上检查。核对显示的数值与设备实际情况一致，并确认提示“可以连接网关”：

   ```bash
   cd /tmp/litemon-pack && sh install-on-device.sh --check
   ```

4. 安装：

   ```bash
   sh install-on-device.sh --i-can-recover
   ```

5. 重启一次设备，确认面板恢复为“正常”，然后删除 `litemon-pack` 目录，其中有这台设备的密钥。

以下情况会拒绝安装，不写入任何内容：架构不符、所在分区或数据分区已用 95% 以上、系统分区为只读或位于内存中、无法识别开机方式。

| 选项 | 用途 |
| --- | --- |
| `--dir 目录` | 系统分区空间不足时，把程序放到这个可写的持久目录 |
| `--remount` | 系统分区为只读时，临时改为可写，写完立即改回只读 |
| `--hook 文件` | 无法识别开机方式时，指定一个固件开机会执行的脚本 |
| `--no-autostart` | 只在本次运行，不接入开机启动 |

没有使用一键安装时，先[登记设备](admin-guide.md#接入设备)取得密钥，再把 `litemon-collector`、`install-on-device.sh`、`litemon-collector.init` 和填写好的 `litemon.conf` 放在同一目录，从第 2 步开始。

### 开机启动

安装脚本按固件实际的开机方式接入，`--check` 会显示将使用哪一种：

| 固件的开机方式 | 接入方法 |
| --- | --- |
| 按运行级别启动（`/etc/rc5.d` 等） | 新增 `S95litemon` 链接 |
| `rcS` 依次执行某个目录下的 `S??*` | 在该目录新增 `S95litemon` 链接 |
| OpenWrt | 在 `/etc/rc.d` 新增 `S95litemon` 链接 |
| 开机时执行 `/etc/rc.local` | 加入一行 |
| BusyBox `inittab` | 加入一行，程序意外退出后会自动重新拉起 |
| 只有 `rcS` | 加入一行 |

优先新增文件，不改动已有内容。必须修改已有脚本时，先检查语法再整体替换，原文件保留为“文件名.before-litemon”。启动过程立即返回，不拖慢开机。

### 更新

旧版本采集器可以一直使用，升级面板后不需要更新。需要在面板上看到版本号时，可以在维护时间手工更换，编号、密钥与历史都不变：

1. 在电脑上下载新版本的三个文件，架构与原来相同，然后把 `litemon-new` 目录复制到设备的 `/tmp`：

   ```bash
   mkdir litemon-new && cd litemon-new && for f in collector/armv5te-soft/litemon-collector install-on-device.sh litemon-collector.init; do curl -fsSO "https://monitor.example.com/$f"; done
   ```

2. 在设备上沿用现有配置，并先自检：

   ```bash
   cd /tmp/litemon-new && cp /etc/litemon.conf . && chmod 755 litemon-collector && ./litemon-collector -t -c litemon.conf
   ```

3. 自检正常后卸载旧程序并安装新程序，期间中断一两个采样周期。卸载时提示的“在面板撤销”不要做：

   ```bash
   sh install-on-device.sh --uninstall && sh install-on-device.sh --i-can-recover
   ```

原来用过 `--dir`、`--remount` 或 `--hook` 的，两条命令都要加上相同的选项，配置文件也在 `--dir` 指定的目录中。没有恢复手段时不要更换。通过更新服务批量升级见[版本与升级](updates.md)。

### 卸载

```bash
sh install-on-device.sh --uninstall
```

停止程序、还原开机启动并删除文件。安装后没有改动过的开机脚本恢复为原文件；改动过的只去掉安装时加入的部分。安装时用过 `--dir` 或 `--remount` 的，卸载时也要加上。最后到面板撤销设备。

## 排查

`litemon-collector -t -c /etc/litemon.conf` 采样 5 秒并打印结果，再检查能否连接网关，不上报数据。

| 现象 | 处理 |
| --- | --- |
| 自检提示格式错误或无法执行 | 架构不符 |
| 提示无法解析网关域名 | 设备没有可用的 DNS。在配置中加入 `dns=服务器地址`，或把 `gateway` 改为 IP |
| 提示无法连接网关 | 检查网关是否启用、`GATEWAY_BIND` 与云服务商的安全组 |
| 可以连接网关，面板没有数据 | 核对密钥，查看 `docker compose logs gateway` |
| CPU 或速率为空 | 首次采样、重启或计数器回绕，下一周期恢复 |
| 内存标为“估算” | 旧内核没有 `MemAvailable`，属正常 |
