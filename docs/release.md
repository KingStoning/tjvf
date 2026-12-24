# 发布记录

## 1.1.0（候选版本，2026-12-24）

- 旧固件设备可以经域名或公网 IP 上报，须由管理员以 `LOCAL_GATEWAY_PUBLIC=yes` 明确允许。内容有签名、不加密。
- 设备端安装脚本接入开机启动，支持六种常见的固件开机方式，卸载时还原。
- 采集网关限制同时打开的连接数，健康检查接口不再对外响应。
- 旧机采集器随入口镜像从源码构建，不再需要手工放入 `deploy/collector/`。

其余组件版本与 1.0.0 相同。

### 从 1.0.0 升级

1. 更新代码。在 `.env` 中把 `LITEMON_VERSION` 改为 `1.1.0`，再加入一行 `LOCAL_GATEWAY_PUBLIC=no`。
2. 在 `deploy` 目录依次执行 `docker compose build` 与 `docker compose up -d --wait`。数据库没有变化，需要时可按[部署手册](deploy.md#回退)退回 1.0.0。
3. 需要接入旧固件时，按[旧机采集器](collector.md#启用)启用网关。

### 采集器校验和

由 zig 0.17.1 编译，在仓库中与在镜像中构建的结果逐字节相同。

| 架构 | 字节 | SHA-256 |
| --- | --- | --- |
| `armv5te-soft` | 56740 | `6ab0e75f72c4c0e481a09a5e07b41bc5dbfaaa03e710005acb7d9073913c8bd9` |
| `armv7a-hard` | 54548 | `4864ff18d5b513591f490dbb7c26c15c1df7b2521506ade87864ada3a9df9c7a` |
| `aarch64` | 62488 | `fed94484126f66b528586280a438f51cc553d76161a4c91290b26f314f818cc0` |
| `x86_64` | 58008 | `af65e7b5abc6f3903b8cc25ed3417b1189f0a1e328d4cc0d7415d7a7ce07e150` |

### 已知限制

- 一键安装只支持与面板同机的采集网关。
- 旧设备经域名连接网关时只支持 IPv4。
- AI 接入使用请求头中的密钥，claude.ai 网页版的自定义连接器暂不能使用。
- 告警通知渠道需要在 Zabbix 管理页自行配置。

## 1.0.0（候选版本，2026-12-24）

首个版本：中文面板、只读适配服务、旧机采集器与网关、Compose 部署、AI 接入与一键安装。实机验收与试点完成前不作为正式版本发布。

| 项目 | 版本 |
| --- | --- |
| Zabbix | 7.0.33（未修改源码与数据库结构） |
| 界面基准 | nezha-dash v2.7.1，上游提交 `cad4bd4`，差异见 [MODIFICATIONS.md](../web/MODIFICATIONS.md) |
| 模板 | 1.0.0，Zabbix 7.0 导出格式 |
| PostgreSQL | 16.16 |
| Go | 1.27.5 |
| Node.js / pnpm | 22 / 11.5.1 |
| zig | 0.17.1 |

外部镜像摘要见 [images.lock](../deploy/images.lock)。各镜像的软件物料清单由 `deploy/scripts/scan.sh` 生成，也可从 CI 的 `sbom-and-scan` 产物下载。

### 采集器校验和

| 架构 | 字节 | SHA-256 |
| --- | --- | --- |
| `armv5te-soft` | 52340 | `3a55c926c00d978656892e744099752094af414522d4c9d8119fd55fddd9ea93` |
| `armv7a-hard` | 50276 | `e59dd479c3f29752a1c6127ecdb5075d853d0e263d193cf2cf2353c7b88b2b0a` |
| `aarch64` | 57752 | `5f6f6976d29ad57240c7ca8bd352e82eba0d084eea02e8e0f6f656f6e7de7b94` |
| `x86_64` | 53144 | `a6a3b0e464b3e84c8c0c00c55e9db79a4f84ba9739e0fd6d3b6e46273d63fcf5` |

### 已知限制

- 一键安装只支持与面板同机的采集网关。
- AI 接入使用请求头中的密钥，claude.ai 网页版的自定义连接器暂不能使用。
- 告警通知渠道需要在 Zabbix 管理页自行配置。
- 采集器与网关之间有签名、无加密，只接受内网地址。

## 发布步骤

1. 更新版本号：`deploy/.env.sample`、`web/package.json`、`collector/Makefile`、`adapter/internal/identity/mcp.go`、`docs/openapi.yaml` 与本文件。
2. CI 全部通过，扫描没有未处置的高危或严重漏洞。
3. 在预发布环境执行 `tests/e2e/` 全部脚本，并完成一次恢复演练，记入[测试记录](test-report.md)。
4. 有实机验收结果的型号更新到[兼容矩阵](compatibility.md)。
5. 打标签 `v版本号`。
