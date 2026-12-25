# 离线国家库

面板用这里的离线库把设备 IP 解析到所在国家，显示国旗与世界地图。查询全部在本机完成，
**设备 IP 不会发送给任何外部服务**，内网/隔离环境也能用（只是需要先把库文件拷进来）。

- 适配服务读取 `GEOIP_DB`（默认 `/geoip/dbip-country-lite.csv.gz`，由本目录挂载进容器）。
- **库文件不随仓库分发**，也不提交到版本库。缺失时面板照常运行，只是不显示国旗与地图。

## 获取与更新

在部署目录执行：

    scripts/geoip-update.sh
    docker compose up -d adapter

脚本会下载当月的 db-ip.com「IP to Country Lite」库到本目录。该库每月更新，可设为每月定时任务。

离线环境：在有网的机器上下载 `https://download.db-ip.com/free/dbip-country-lite-YYYY-MM.csv.gz`，
拷到本目录并命名为 `dbip-country-lite.csv.gz` 即可。也兼容未压缩的 `.csv`（改 `GEOIP_DB` 指向它）。

格式为每行 `起始地址,结束地址,国家代码`，同时包含 IPv4 与 IPv6；其它同格式的国家库亦可使用。

## 许可与署名

IP 归属数据来自 **DB-IP**（<https://db-ip.com>），采用
**[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)**。面板界面已标注来源，
请在再分发时保留署名。
