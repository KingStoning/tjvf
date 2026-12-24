# 轻量设备监控平台

用中文面板查看旧固件设备、新固件设备和 VPS 的状态、资源与告警。Zabbix 7.0 LTS 负责采集、历史与告警，本仓库维护中文前端、只读适配服务、旧机采集器和部署配置。

首页回答三个问题：哪些设备失联，哪些资源接近耗尽，数据最后何时更新。

## 快速开始

需要 Linux、Docker Compose v2 和 openssl，建议 2 vCPU、4 GiB 内存、40 GiB SSD。

```bash
cd deploy
sudo scripts/setup.sh --backup-dir /mnt/backup/litemon --self-signed monitor.example.com
sudo docker compose build
sudo docker compose up -d --wait
```

打开 `https://monitor.example.com`，用户名 `panel-admin`，初始密码在 `deploy/secrets/panel_admin_password`。`--self-signed` 只用于试用，正式环境请使用受信任的证书，步骤见[部署手册](docs/deploy.md)。

## 让 AI 接入

在“管理 › AI 接入”新建密钥，把生成的命令粘贴到装有 Claude Code 的电脑执行。之后可以直接说：

> 帮我给香港的三台 VPS 生成安装命令，命名为“香港入口 01”到“03”，放进 VPS 分组。

分散在各地、只有互联网连接的旧固件设备也可以接入：安装一个约 60 KB 的采集程序，开机自动运行，不受 IP 变化影响，见[旧机采集器](docs/collector.md)。

AI 负责生成命令、命名、分组、查看状态，也可以提交只读诊断和待审批的升级申请。命令由你或 AI 用它自己已有的登录方式在目标机器上执行，面板不保存 SSH 密钥，也不远程执行命令。详见 [AI 接入](docs/ai-access.md)。

## 终端与升级

- **终端**：接入 JumpServer 后，已有 SSH 或 Dropbear 的设备可以从详情页打开网页终端，旧采集器不需要先升级。登录、多因素验证与授权由堡垒机完成。见[终端](docs/terminal.md)。
- **升级**：设备接入更新服务后，可以在面板上选择已批准的版本，逐台预检、审批并查看结果。没有更新组件的旧设备显示首次迁移的条件，继续正常监控。见[版本与升级](docs/updates.md)。

两项功能默认关闭。从 1.1.0 升级的步骤见[部署手册](docs/deploy.md#升级)，已有设备不需要重新注册。

## 目录

| 目录 | 内容 |
| --- | --- |
| `web/` | 中文前端，基于 nezha-dash v2.7.1，保留上游提交 |
| `adapter/` | 只读适配服务、身份与管理服务、终端与升级服务、初始化工具（Go） |
| `templates/` | Zabbix 7.0 模板导出 |
| `collector/` | 旧固件只读采集器（C）与授权网关（Go） |
| `deploy/` | Compose、入口、备份、恢复与安装脚本 |
| `tests/` | 端到端、故障注入、压力与视觉回归 |

## 文档

- 使用：[用户手册](docs/user-guide.md)、[管理员手册](docs/admin-guide.md)、[AI 接入](docs/ai-access.md)、[终端](docs/terminal.md)、[版本与升级](docs/updates.md)
- 部署：[部署、升级、备份与恢复](docs/deploy.md)、[旧机采集器](docs/collector.md)、[设备兼容矩阵](docs/compatibility.md)、[兼容性验证报告](docs/compatibility-report.md)
- 开发：[构建说明](docs/build.md)、[接口定义](docs/openapi.yaml)、[指标字典](docs/metrics.md)
- 发布：[测试与恢复记录](docs/test-report.md)、[1.2.0 交付记录](docs/operations-report.md)、[发布记录](docs/release.md)、[许可审查](docs/licenses.md)

## 当前状态

1.2.0 是候选版本。软件与模拟环境的验收已完成，**实机验收、真实更新平台的对接、72 小时稳定性和 48 小时试点尚未进行**。未完成的项目列在[测试记录](docs/test-report.md#尚未验证)，未通过实机验收的型号不标为支持。

## 边界

只用于有明确管理授权的设备。采集器与面板没有命令执行、代理出口或隧道功能，不收集进程列表、密码、文件内容和地理位置。交互式 Shell 由独立的堡垒机管理，面板只提供经过授权检查的入口。安装新版本由独立的更新服务完成，面板不下发程序、脚本或命令。
