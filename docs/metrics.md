# 指标字典

T 为采样周期，默认 60 秒。没有数据时为空，界面显示 `—`，不以零代替。

| 字段 | 单位 | 口径 | 旧机采集器 | Linux Agent | SNMPv3 | 仅可达性 |
| --- | --- | --- | --- | --- | --- | --- |
| `cpuPct` | % | 两次采样的时钟差，空闲含 idle 与 iowait，guest 不重复累加。首次采样或差值异常为空 | `lm.cpu.pct` | `lm.cpu.pct` | `lm.cpu.pct` | — |
| `memPct` | % | 1 − MemAvailable/MemTotal。缺字段时按 Free+Buffers+Cached 估算，并设 `memEstimated` | `lm.mem.pct` | `vm.memory.size[pavailable]` | `lm.mem.pct`（始终为估算） | — |
| `diskPct` | % | 仅配置的数据分区，按普通用户可用空间计算，5 分钟一次 | `lm.disk.pct` | `lm.disk.pct` | `lm.disk.pct` | — |
| `diskAvailBytes` | 字节 | 普通用户可用字节 | `lm.disk.avail` | `lm.disk.avail` | `lm.disk.avail` | — |
| `diskState` | | 正常、只读、缺失、错误 | `lm.disk.state` | `lm.disk.state` | `lm.disk.state` | — |
| `diskMount` | | 挂载点 | `lm.disk.mount` | `lm.disk.mount` | `lm.disk.mount` | — |
| `rxBps` `txBps` | bit/s | 指定网卡的字节差 × 8 ÷ 实际秒数，优先 64 位计数器，回绕或重启时丢弃该区间 | `lm.net.rx` `lm.net.tx` | `net.if.in` `net.if.out` | `lm.net.rx` `lm.net.tx` | — |
| `uptimeSec` | 秒 | `/proc/uptime` | `lm.uptime` | `system.uptime` | `lm.uptime` | — |
| `load1` `load5` `load15` | | 1、5、15 分钟负载，全部核合计 | `lm.load1` `lm.load5` `lm.load15` | `system.cpu.load` | `lm.load1` `lm.load5` `lm.load15` | — |
| `swapPct` | % | 交换分区使用率。没有交换分区时为空 | `lm.swap.pct` | `lm.swap.pct` | `lm.swap.pct` | — |
| `processCount` | 个 | 进程总数，不含名称与命令行 | `lm.procs` | `proc.num` | `lm.procs` | — |
| `tcpConns` `udpConns` | 个 | 已建立的 TCP 连接、UDP 套接字。只有个数，不含地址与端口 | `lm.tcp` `lm.udp` | `net.tcp.socket.count` `net.udp.socket.count` | `lm.tcp`，没有 UDP | — |
| `tempC` | °C | 最高的一处温度。Agent 只读取 CPU 传感器（Intel `coretemp`、AMD `k10temp`、ARM `thermal_zone0`），云主机通常没有 | `lm.temp` | `lm.temp` | — | — |
| `cpuCores` | 个 | 逻辑核数，每小时一次 | `lm.cpu.cores` | `system.cpu.num` | — | — |
| `memTotalBytes` `diskTotalBytes` | 字节 | 内存总量、所配置数据分区的总量 | `lm.mem.total` `lm.disk.total` | `vm.memory.size[total]` `lm.disk.total` | `lm.mem.total` `lm.disk.total` | — |
| `monthRxBytes` `monthTxBytes` | 字节 | 本月下行、上行流量，见[流量](#流量) | 由速率统计 | 由速率统计 | 由速率统计 | — |
| `probe` | | 采集方式：`collector`、`agent`、`agent2`、`snmpv3`、`reachability` | 接入时确定 | `agent.variant` 区分两种 Agent | 接入时确定 | 接入时确定 |
| `probeVersion` | | 采集程序报告的版本。没有报告，或超过 2 小时没有更新时为空 | `lm.probe`，1.2.0 起 | `agent.version` | — | — |
| `ip` | | 显示地址，`ipManual` 为真表示手动填写。1.2.0 起 | `lm.srcip`（网关来源地址） | `lm.srcip`（面板入口看到的来源地址），没有时为接入时的来源地址 | 登记地址 | 登记地址 |
| `country` | | 设备所在国家代码（ISO 3166-1 alpha-2），由离线库按 `ip` 解析，缺省表示未知或内网。1.2.0 起 | 同左 | 同左 | 同左 | 同左 |
| `asOf` | UTC | 中心接收到心跳的时间，浏览器按本地时区显示 | `lm.heartbeat` | `agent.ping` | `lm.snmp.uptime` | `icmpping` |

`lm.boot`（Agent 为 `/proc/sys/kernel/random/boot_id`）是设备的开机标识，只用于[核验终端资产](terminal.md#3-绑定并核验设备)，不在界面显示，重启后改变。

`lm.srcip` 是设备的来源地址：采集器由网关记录，Agent 每分钟向面板的 `/api/v1/ip` 询问一次。走公网的设备是公网 IP，内网设备是内网 IP，公网 IP 变化后随之更新。按小时去重，保留 365 天，设备长期失联时仍显示最后一次的地址。它不参与设备身份判断，面板不按 IP 合并记录。管理员可在“管理 › 设备”中手动填写或修正地址，手动值优先。

旧机采集器 1.3.0 起提供的指标（Linux 设备 / FreeBSD 系与 PS5）：

| 监控项 | 来源与口径 |
| --- | --- |
| `lm.load1` `lm.load5` `lm.load15` | `/proc/loadavg` / `vm.loadavg` |
| `lm.swap.pct` | 已用占总量。没有启用交换分区时没有数据，不记为 0 |
| `lm.procs` | 进程个数，含内核线程。系统隐藏其他用户的进程时没有数据 |
| `lm.tcp` `lm.udp` | 使用中的套接字个数，含监听，IPv4 与 IPv6 合计。Linux 不含 TIME_WAIT |
| `lm.temp` | 最高的一处温度。Linux 优先取温控区，没有时取处理器的硬件监控，不采用主板芯片的通道；0 以下与 150 °C 以上视为无效 |
| `lm.cpu.cores` `lm.mem.total` `lm.disk.total` | 在线逻辑核数、内存总量、数据盘总量（字节），不变时每小时留一个值 |

`country` 由适配服务在本机用离线库（默认 db-ip.com「IP to Country Lite」，CC BY 4.0）按 `ip` 解析，设备 IP 不发送给任何外部服务；库缺失时该字段为空，面板不显示国旗与地图。配置见[部署](deploy.md)与 `deploy/geoip/README.md`。

上表中从负载到总量的各项由较新的采集程序提供。旧采集器没有这些数据；此前安装的 Agent 在主机上执行一次 `install.sh --update` 后开始提供，见[管理员手册](admin-guide.md#日常操作)，其中内存与数据盘总量不需要更新 Agent。没有数据的项目不在详情页显示。

## 流量

监控中心保存的是网卡速率，流量由它换算：每小时平均速率 ÷ 8 × 有采样的时长。有采样的时长等于采样次数 × 采样周期，最多一小时。

- 日期与月份按部署时 `.env` 的 `TZ` 划分，本月从 1 日零点算起，与服务商的结算日无关。
- 设备失联或停止上报的时段不计入，也不推算。重启前后的一个采样周期会被丢弃。
- 只统计所配置的一块网卡，不含链路层开销，与服务商的计量会略有出入，不能作为结算依据。
- 首页与列表中的数字约 10 分钟统计一次，刚升级或重启面板后的几秒内为空。详情页打开时重新统计。
- 趋势数据保留 90 天，已接入的设备升级面板后就能看到此前 30 天的流量。

## 状态

| 状态 | 条件 |
| --- | --- |
| `online` 正常 | 最近心跳不超过 2T |
| `delayed` 延迟 | 超过 2T，不超过 3T |
| `offline` 失联 | 超过 3T |
| `pending` 待接入 | 从未收到数据 |
| `source_error` 采集异常 | 所属网关心跳中断，或监控中心无法访问 |
| `reachable` 可达 | 仅检查可达性的设备当前连通 |

## 告警

| 事件 | 触发 | 恢复 |
| --- | --- | --- |
| 设备失联 | 3T 内没有心跳 | 2.5T 内有两次心跳 |
| 数据盘空间不足 | 连续两次 ≥ 95% | 连续两次 < 90% |
| 采集网关失联 | 45 秒没有心跳 | 360 秒内至少 20 次心跳 |

同一设备的同一事件只保留一条未恢复告警。网关失联时抑制其下设备的失联告警，维护期内不发送通知。阈值为模板宏，可按设备覆盖。

## 保留时间

原始历史 7 天，趋势 90 天，“最近上报”每小时留痕 365 天。CPU、内存等中间原始值只保留 1 小时。

## 曲线

可选 1 小时、24 小时、7 天、30 天，每条最多 600 点。30 天使用每小时平均值，短时间的高峰不会显示。降采样保留每段的最大值与最小值，断点不连线、不补值。
