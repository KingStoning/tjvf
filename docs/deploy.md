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

443 以外的端口不能经过 CDN 代理。10051 与 8460 使用的域名须直接指向服务器。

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

## 升级

1. 阅读[发布记录](release.md)，确认是否涉及 Zabbix 版本变化。
2. 立即备份并记下名称：

   ```bash
   sudo docker compose exec backup backup now
   ```

3. 更新代码，把 `.env` 的 `LITEMON_VERSION` 改为新版本，再 `docker compose build` 与 `docker compose up -d --wait`。旧版本镜像保留在本机，供回退使用。

Zabbix 大版本升级前，先在预发布环境完整演练一次恢复。

## 回退

**仅界面或接口异常**：把 `LITEMON_VERSION` 改回上一版本，只重建前端与适配层，数据库不受影响：

```bash
sudo docker compose up -d --no-deps --no-build --wait edge adapter identity
```

**数据库已迁移**：检出升级前的代码，用升级前的备份恢复到独立卷并切换：

```bash
sudo scripts/restore.sh litemon-20260101T000000Z --identity /media/offline/backup_identity --switch
```

脚本先在独立卷中恢复并核验，成功后才停止服务和切换。故障卷原样保留，切回方法会显示在结尾。

## 备份

每天 `BACKUP_TIME` 自动备份，用公钥加密，保留 `BACKUP_KEEP_DAYS` 天。每次生成三个文件：

- `.dump.age`：数据库，含模板、权限、设备与历史。
- `.meta.age`：部署配置、镜像摘要、审计日志、AI 接入与一键安装的登记信息。
- `.sha256`：校验和。

备份不含 `.env`、`secrets/` 和 `certs/`，请另行离线保存一份。26 小时内没有成功备份时，`backup` 服务显示为 `unhealthy`。

### 恢复演练

目标为最多丢失 24 小时数据、2 小时内恢复服务。至少每季度以及每次大版本升级前演练一次，不影响运行中的服务：

```bash
sudo scripts/restore.sh litemon-20260101T000000Z --identity /media/offline/backup_identity
```

把输出的用时与核验结果记入[测试记录](test-report.md#备份恢复记录)。没有实际恢复记录，不能声明达到恢复目标。

整机损坏时，在新机器上放回代码、`.env`、`secrets/`、`certs/` 和备份目录，执行恢复命令。审计日志与 AI 接入信息从 `.meta.age` 取回：

```bash
age -d -i backup_identity litemon-20260101T000000Z.meta.age | tar -tf -
```

## 常见问题

| 现象 | 处理 |
| --- | --- |
| 页面提示“上游接口暂时不可用” | 查看 `docker compose logs zabbix-web zabbix-server`。恢复前显示带时间的旧值 |
| 设备一直待接入 | 核对设备编号、密钥与 `COLLECT_BIND`，在目标机器测试 10051 或 8460 是否连通 |
| 所有设备显示采集异常 | 采集网关心跳中断。先查网关，此时不会逐台发送失联告警 |
| 登录提示过于频繁 | 登录入口按来源地址限流，稍等一分钟 |
| 证书更新后未生效 | `docker compose up -d --force-recreate edge` |
