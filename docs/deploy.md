# 部署、升级、备份与恢复

## 部署前检查

- Docker Engine 25 与 Docker Compose v2.24 以上，建议 2 vCPU、4 GiB 内存、40 GiB SSD。
- 域名解析到本机，受信任的证书（含中间证书）与私钥。
- 系统时间已同步：`timedatectl` 显示 `System clock synchronized: yes`。
- 备份目录位于另一块磁盘或挂载的远端存储。

## 首次部署

```bash
cd deploy
sudo cp /path/to/fullchain.pem /path/to/privkey.pem certs/
sudo scripts/setup.sh --backup-dir /mnt/backup/litemon
```

`setup.sh` 生成 `.env`、各项密钥和备份密钥对，并检查配置，不覆盖已有文件。私钥须能被容器内的非特权用户读取，`certs/` 目录本身保持 0700。

**立即把 `secrets/backup_identity` 转存到离线位置，并从本机删除。** 丢失后备份无法恢复。

按需修改 `.env`，然后启动：

```bash
sudo docker compose build
```

```bash
sudo docker compose up -d --wait
```

启动顺序为数据库、监控中心、管理接口、身份与适配服务、入口，每一步等待上一步就绪。首次启动会自动更换 Zabbix 默认密码、关闭匿名访问、导入模板，并建立分组、只读角色和服务令牌。

登录面板后立即修改初始密码（在 Zabbix 管理页的用户设置中）。

## 端口与防火墙

| 端口 | 对谁开放 | 绑定 |
| --- | --- | --- |
| 443 | 用户 | `EDGE_BIND`，默认所有地址 |
| 10051 | 授权网关与直接上报的 VPS | `COLLECT_BIND`，默认仅本机 |
| 8460 | 旧设备。内容有签名、不加密，见[旧机采集器](collector.md#内容不加密) | `GATEWAY_BIND`，默认仅本机，需启用 `gateway` |
| 8088 | 管理员 | 固定为 `127.0.0.1` |

443 以外的端口不能经过 CDN 代理。10051 与 8460 使用的域名须直接指向服务器。443 经 Cloudflare 代理时能识别设备与用户的真实 IP；使用其他 CDN 时，Agent 显示的会是 CDN 的地址，请在设备管理里手动填写。

Docker 发布的端口不受 ufw 控制，请把 `COLLECT_BIND` 绑定到采集网段的地址，或在 `DOCKER-USER` 链中限制来源。

Zabbix 管理页经 SSH 隧道访问，再打开 `http://127.0.0.1:8088`，用户名 `Admin`：

```bash
ssh -L 8088:127.0.0.1:8088 管理员@服务器
```

## 验证

```bash
sudo docker compose ps
```

除 `provision` 为 `Exited (0)` 外，其余服务应为 `healthy`。接入一台试点设备，确认数据刷新、失联告警和恢复。然后重启一次，确认历史仍可读取：

```bash
sudo docker compose restart
```

## 国家库（可选）

面板可按 IP 显示设备所在国家的国旗与世界地图。国家由适配服务在本机离线解析，**设备 IP 不发送给任何外部服务**。

```
sudo scripts/geoip-update.sh
sudo docker compose up -d adapter
```

脚本把 db-ip.com「IP to Country Lite」（CC BY 4.0）下载到 `deploy/geoip/`，一分钟内自动生效，不需要重启服务。该库每月更新，可设为每月定时任务。不配置时监控与登录照常，只是不显示国旗与地图。离线环境见 `deploy/geoip/README.md`。

## 升级

已接入的设备不需要删除、重新注册或改动。以下命令在 `deploy` 目录执行。

1. 阅读[发布记录](release.md)，并用最近的备份做一次[恢复演练](#恢复演练)。
2. 更新代码，保留原有的 `.env`、`secrets/`、`certs/` 与 `config/`，把 `.env` 的 `LITEMON_VERSION` 改为新版本，然后构建。此时旧版本仍在运行：

   ```bash
   sudo docker compose build
   ```

3. 记录当前的提交号、版本、数据库与探针类型：

   ```bash
   sudo scripts/upgrade.sh status
   ```

4. 备份，并导出升级前的核对清单：

   ```bash
   sudo scripts/upgrade.sh before
   ```

   备份目录中会增加数据库备份、加密的部署配置（含 `.env`、密钥、证书、镜像摘要与模板），以及设备、分组、告警规则、权限、AI 密钥、网关登记和历史抽样的清单。备份目录不能在代码仓库内。

5. 升级：

   ```bash
   sudo docker compose up -d --wait
   ```

6. 与升级前的清单比较：

   ```bash
   sudo scripts/upgrade.sh after
   ```

   显示“一致”才算完成。发现丢失、重复或权限扩大时返回失败并列出不符之处，请停止发布并[回退](#回退)。刚升级完时历史抽样可能还没有新数据，等一两个采样周期再执行。

重复执行第 4 至 6 步不会产生重复数据。旧版本镜像保留在本机，供回退使用。

## 回退

**先停用新增功能**。终端与升级由单独的服务提供，停掉它不影响监控、告警和登录：

```bash
sudo docker compose stop operations
```

停用前，在“管理 › 版本”中查看状态为“已受理”“执行中”“待核验”的任务，与更新服务逐台核对。这些任务在更新服务中不会因为面板回退而停止。设备自身的版本回退由更新服务完成，与面板回退分别记录。

**退回上一版本**。检出上一版本的代码，保留 `.env`、`secrets/`、`certs/` 与 `config/`，把 `LITEMON_VERSION` 改回，再执行下面的命令。1.2.0 没有改动数据库结构，可以直接退回 1.1.0，之后也可以再次升级：

```bash
sudo docker compose up -d --no-build --wait --remove-orphans
```

**数据库已迁移**：检出升级前的代码，用升级前的备份恢复到独立卷并切换：

```bash
sudo scripts/restore.sh litemon-20260101T000000Z --identity /media/offline/backup_identity --switch
```

脚本先在独立卷中恢复并核验，成功后才停止服务和切换。故障卷原样保留，切回方法会显示在结尾。切换后用 `scripts/upgrade.sh after` 与升级前的清单核对差异。

## 备份

每天 `BACKUP_TIME` 自动备份，用公钥加密，保留 `BACKUP_KEEP_DAYS` 天。每次生成三个文件：

- `.dump.age`：数据库，含模板、权限、设备与历史。
- `.meta.age`：部署配置、镜像摘要、审计日志、AI 接入与一键安装的登记信息，以及终端绑定、会话记录与升级任务。
- `.sha256`：校验和。

备份不含 `.env`、`secrets/` 和 `certs/`，请另行离线保存一份。26 小时内没有成功备份时，`backup` 服务显示为 `unhealthy`。

### 恢复演练

目标为最多丢失 24 小时数据、2 小时内恢复服务。至少每季度以及每次大版本升级前演练一次，不影响运行中的服务：

```bash
sudo scripts/restore.sh litemon-20260101T000000Z --identity /media/offline/backup_identity
```

把输出的用时与核验结果记入[测试记录](test-report.md#备份恢复记录)。没有实际恢复记录，不能声明达到恢复目标。

整机损坏时，在新机器上放回代码、`.env`、`secrets/`、`certs/` 和备份目录，执行恢复命令。审计日志、AI 接入信息、终端绑定与任务记录加上 `--files` 解到一个空目录，再放回对应的数据卷：

```bash
sudo scripts/restore.sh litemon-20260101T000000Z --identity /media/offline/backup_identity --files /root/litemon-files
```

## 常见问题

| 现象 | 处理 |
| --- | --- |
| 页面提示“上游接口暂时不可用” | 查看 `docker compose logs zabbix-web zabbix-server`。恢复前显示带时间的旧值 |
| 设备一直待接入 | 核对设备编号、密钥与 `COLLECT_BIND`，在目标机器测试 10051 或 8460 是否连通 |
| 所有设备显示采集异常 | 采集网关心跳中断。先查网关，此时不会逐台发送失联告警 |
| 登录提示过于频繁 | 登录入口按来源地址限流，稍等一分钟 |
| 证书更新后未生效 | `docker compose up -d --force-recreate edge` |
