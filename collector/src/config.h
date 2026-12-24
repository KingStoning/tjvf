/* 配置文件：每行一个 key=value，# 开头为注释。 */
#ifndef LITEMON_CONFIG_H
#define LITEMON_CONFIG_H

#include <netinet/in.h>
#include <stddef.h>

struct config {
    char device_id[65];
    unsigned char key[32];
    struct sockaddr_storage gateway;
    socklen_t gateway_len;
    unsigned interval;      /* 秒 */
    unsigned disk_interval; /* 秒 */
    char disk_mount[129];   /* 空表示不采集 */
    char interface[16];     /* 空表示使用默认路由所在网卡 */
    unsigned uid;           /* 以 root 启动时切换到的 uid 与 gid */
};

/* 解析 text（会被改写）。成功返回 0，失败把原因写入 err。 */
int config_parse(struct config *c, char *text, char *err, size_t errlen);

/* 读取文件并解析。 */
int config_load(struct config *c, const char *path, char *err, size_t errlen);

#endif
