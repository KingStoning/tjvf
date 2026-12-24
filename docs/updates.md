# 版本与升级

“管理 › 版本”显示每台设备的采集程序版本与升级条件，并可以为已接入更新服务的设备申请升级。

安装由独立的更新服务完成。面板只提交已批准的版本编号，不向设备下发程序、脚本、命令或下载地址；监控通道仍然只能上报，不能接收指令。

> 本功能用模拟的更新服务验证过，还没有对接真实的更新平台，也没有在实机上升级过。对接后请先在一台可恢复的设备上试用。

## 升级面板后会看到什么

| 状态 | 含义 |
| --- | --- |
| 需首次迁移 | 设备没有接入更新服务。监控照常，但无法从面板升级。旧设备都从这里开始 |
| 可申请升级 | 更新服务已登记该设备，自身条件齐全 |
| 暂缓 | 离线、满盘、只读分区、没有恢复手段，或关键信息未知。逐台说明原因，不自动处理 |
| 不适用 | 只有 SNMP 或可达性检查，设备上没有采集程序 |
| 无法判断 | 更新服务暂时不可用 |

旧采集器不报告版本，显示“版本未知”，不影响上报。

## 首次迁移

没有更新组件的旧设备不能从面板升级，升级面板也不会让它开始接受指令。步骤：

1. 确认厂商有官方的维护方式，并且失败后能恢复。缺一时维持原版本。
2. 由设备管理员按厂商流程或在现场，把设备接入更新服务。
3. 在更新服务中登记面板显示的设备编号与完整的软硬件信息。
4. 保留设备上的 `litemon.conf`，编号与密钥不变，不要删除或重新注册。
5. 回到面板确认变为“可申请升级”，先升级一台。

“导出设备清单”给出每台设备的状态与原因，可作为现场工作清单。

手工更换旧采集器的方法见[旧机采集器](collector.md#更新)。官方 Zabbix Agent 沿用已有的软件包管理平台与软件源；传统 Agent 与 Agent 2 分开识别，不互相替换。

## 启用

1. 更新服务的访问令牌写入 `deploy/secrets/operations/updater`，权限 644。
2. 在 `deploy/config/operations.json` 中填写：

   ```json
   {
     "updates": { "enabled": true, "api": "https://updates.example.com", "ca": "", "selfApproval": false },
     "grants": [
       { "id": "CHG-001", "user": "panel-admin", "actions": ["request"], "groups": ["旧固件"], "expiresAt": "2030-01-01T00:00:00Z" },
       { "id": "CHG-002", "user": "approver", "actions": ["approve"], "groups": ["旧固件"], "expiresAt": "2030-01-01T00:00:00Z" }
     ]
   }
   ```

3. 建立审批人账号，密码从标准输入读取：

   ```bash
   printf '%s' '初始密码' | sudo docker compose run --rm -T provision admin --name approver
   ```

4. 复制 `config/releases.sample.json` 为 `config/releases.json`，列出批准的版本。

申请人不能审批自己的申请。只有一个人管理时有两种做法：由 [AI](ai-access.md#诊断与升级) 提交申请、本人审批，只需要给自己 `approve` 授权；或者把 `selfApproval` 设为 `true`，审计会记录申请与审批是同一人。授权字段的含义见[终端](terminal.md#2-写入配置)。

### 批准版本

| 字段 | 说明 |
| --- | --- |
| `id` | 更新服务中的版本编号 |
| `component` | `litemon-collector`、`zabbix-agent` 或 `zabbix-agent2` |
| `version`、`sha256` | 版本与安装包摘要。与更新服务不一致时不能使用 |
| `verified` | 验证过的软硬件组合。设备与其中一项完全相同才能升级 |

采集器必须有实机（`device`）证据，并写明指令集、位宽、端序、浮点 ABI、内核、BusyBox 与固件型号。同为 ARM 不能互相代替，2.6.39 与 4.1.0 分别验收。本仓库没有实机证据，因此样例中的版本不能直接使用。

## 升级流程

1. **预检**：选择设备、版本与维护窗口，逐台显示能否升级及原因。不满足条件的设备不会执行。
2. **申请**：提交的设备、版本与窗口必须与预检一致，之后不能更改，要改须重新申请。
3. **审批**：第一批固定为一台，其余按设定的数量分批，逐批审批。
4. **执行**：在窗口内提交给更新服务，提交前再次预检。前一批全部结束后才开始下一批。有设备失败或回退时，后续批次自动暂停。
5. **核验**：更新服务确认的版本等于目标版本，并且同一编号的设备连续两个周期正常上报，才算成功。

| 任务状态 | 说明 |
| --- | --- |
| 待预检 | 更新服务暂时不可用，恢复后自动补做 |
| 已受理、执行中 | 更新服务已收到。不等于成功 |
| 待核验 | 已安装但尚未确认，或提交结果不明。面板先查询，不重复提交 |
| 已回退 | 安装失败，更新服务已恢复原版本 |
| 已取消 | 被取消、驳回，或窗口已过。设备之后恢复在线也不会补执行 |

执行中的任务能否取消，取决于更新服务。报告覆盖任务中的全部设备，可按状态筛选并导出。

## 诊断

磁盘、内存、运行时间等诊断取自最近一次采样，不在设备上执行任何内容。更新服务提供的只读诊断，须把编号写入 `operations.json` 的 `diagnostics` 后才能使用。

## 更新服务接口

面板通过下面的 HTTPS 接口对接更新服务，请求头为 `Authorization: Bearer <令牌>`。已有平台没有这些接口时，需要写一个转换程序。`nodeId` 是面板中的设备编号。

| 接口 | 内容 |
| --- | --- |
| `GET /v1/info` | `name`、`cancelQueued`、`cancelRunning`、`diagnostics[{id,title}]` |
| `GET /v1/devices?cursor=` | `items`、`next`。每台设备：`nodeId`、`component`、`version`、`online`、`freeBytes`、`power`（`ok`、`low`、`unknown`）、`rollback`、`profile` |
| `GET /v1/devices/{nodeId}` | 单台设备。没有受管时返回 404 |
| `GET /v1/releases` | `items[{id,component,version,sha256,signature,requiredBytes}]`，`signature` 为 `valid`、`invalid` 或 `unknown` |
| `POST /v1/jobs` | `key`、`kind`（`upgrade` 或 `diagnostic`）、`nodeId`、`releaseId` 或 `operation`、`notAfter` |
| `GET /v1/jobs/{key}` | `state`、`version`、`startedAt`、`finishedAt`、`errorCode`、`errorMessage`；诊断另有 `stdout`、`stderr`、`exitCode` |
| `POST /v1/jobs/{key}/cancel` | 返回取消后的任务。不能取消时返回 409 与 `message` |

任务状态为 `queued`、`running`、`succeeded`、`failed`、`rolled_back`、`canceled`、`expired`。拒绝时返回 4xx 与 `{"code","message"}`。更新服务必须做到：

- `key` 是幂等键。相同的 `key` 只执行一次，再次提交返回原任务。
- 到达 `notAfter` 后不再开始，状态为 `expired`。设备恢复在线也不补执行。
- `version` 是设备上的实际版本。无法确认时返回 `null`，不要填写目标版本。
- 安装包签名、失败回退由更新服务负责。

`adapter/internal/updater/updatertest` 是按此接口实现的模拟平台，可作为参考。
