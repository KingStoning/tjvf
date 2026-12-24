# 发布记录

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
- 采集器与网关之间有签名、无加密，只能用于隔离网段。

## 发布步骤

1. 更新 `deploy/.env.sample` 的 `LITEMON_VERSION`、`web/package.json` 与本文件。
2. CI 全部通过，扫描没有未处置的高危或严重漏洞。
3. 在预发布环境执行 `tests/e2e/` 全部脚本，并完成一次恢复演练，记入[测试记录](test-report.md)。
4. 有实机验收结果的型号更新到[兼容矩阵](compatibility.md)。
5. 打标签 `v版本号`。
