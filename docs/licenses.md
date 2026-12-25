# 许可审查

| 部分 | 来源 | 许可 | 处理 |
| --- | --- | --- | --- |
| `web/` | nezha-dash v2.7.1 | Apache-2.0 | 保留 LICENSE 与上游提交，附 NOTICE、文件修改声明和 `MODIFICATIONS.md` |
| 前端依赖 | npm | MIT、ISC、Apache-2.0、BSD、0BSD | 运行时依赖中没有 copyleft 许可。开发工具另有 MPL-2.0，不随产物分发 |
| 图标 | heroicons、lucide | MIT、ISC | 随依赖使用 |
| 世界地图路径 | 自然地球 Natural Earth 110m | 公共领域 | 由 `web/scripts/gen-world-map.mjs` 预生成为 SVG 路径，随前端打包 |
| 国家库（可选） | db-ip.com「IP to Country Lite」 | CC BY 4.0 | 不随仓库分发，部署时下载到 `deploy/geoip/`；界面与文档注明来源 |
| 字体 | 无 | — | 不打包，使用系统字体 |
| `adapter/`、`collector/gateway/` | Go 标准库 | BSD-3-Clause | 没有第三方依赖 |
| `collector/` | musl（静态链接） | MIT | 发布二进制时随附 musl 版权声明 |
| PS5 程序（可选） | ps5-payload-sdk | GPL-3.0-or-later，头文件为 BSD | 仓库、镜像与发布物都不包含。自行构建的程序会链接其启动代码，再分发时须遵守该许可 |
| Zabbix 7.0 | 官方镜像 | AGPL-3.0 | 不修改源码与数据库结构，只经 API 与 trapper 协议通信 |
| PostgreSQL、nginx、age | 官方镜像与 Alpine 软件包 | PostgreSQL、BSD-2-Clause、BSD-3-Clause | 原样使用 |

## 商标

没有使用哪吒监控、nezha-dash、Zabbix 的标志。页脚与文档注明界面来源，不表示获得其认可。站点图标为自绘。

## 待决定

`web/` 以外的代码尚未选择许可证。在仓库所有者补充 LICENSE 前，默认保留全部权利，他人无权复制或再分发。
