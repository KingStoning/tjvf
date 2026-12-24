# 密钥目录

由 `scripts/setup.sh` 生成，除本说明外都不进入仓库。目录权限为 0700，只有 root 能进入；其中的文件会以只读方式挂载给需要它的容器。

| 文件 | 用途 |
| --- | --- |
| `postgres_password` | 数据库密码 |
| `zabbix_admin_password` | Zabbix 内置管理员，首次初始化时替换默认密码 |
| `panel_admin_password` | 面板管理员的初始密码 |
| `agent_enroll_psk` | Agent 首次注册的预共享密钥 |
| `session_key` | 会话加密与审计签名。更换后所有用户需重新登录，旧审计日志须用旧密钥核验 |
| `registry/registry.json` | 采集网关的设备密钥登记表，仅在本机启用网关时需要 |
| `operations/bastion` | 堡垒机接口账号的 `AccessKeyID:Secret`，启用终端功能时由管理员放入，见[终端](../../docs/terminal.md) |

备份不包含这些文件，请另行离线保存一份。
