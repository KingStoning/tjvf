/* 采样：只读取固定的系统统计值。Linux 来自 /proc 与 /sys，FreeBSD 系（含 PS5）来自 sysctl。 */
#ifndef LITEMON_SAMPLE_H
#define LITEMON_SAMPLE_H

#include <stdint.h>

enum disk_state { DISK_OK = 0, DISK_READONLY = 1, DISK_MISSING = 2, DISK_ERROR = 3 };

#define UNKNOWN (-1)

/* 一次原始读数，用于与下一次求差。 */
struct counters {
    uint64_t at_ms; /* 单调时钟 */
    int cpu_ok, net_ok;
    uint64_t cpu_total, cpu_idle;
    uint64_t rx, tx;
    char ifname[16];
};

/* 附加指标，1.3.0 起。读不到时为 UNKNOWN。 */
struct extra {
    int load[3];              /* 1、5、15 分钟负载，以 0.01 为单位 */
    int swap;                 /* 交换分区使用率，以 0.01% 为单位。没有启用交换分区时未知 */
    int procs, tcp, udp;      /* 只有个数 */
    int cores;
    int temp;                 /* 最高的一处温度，以 0.1 摄氏度为单位 */
    int64_t mem_total, disk_total; /* 字节。disk_total 随磁盘采样更新 */
};

/* 对外记录。百分比以 0.01 为单位，UNKNOWN 表示未知。 */
struct record {
    uint64_t at_ms;
    int64_t uptime;
    char run[17]; /* 本次运行的随机标识，供网关识别同一台设备上重复运行的程序 */
    char boot[33]; /* 本次启动的随机标识，供网关识别重复设备 */
    int cpu, mem, mem_estimated;
    int64_t rx, tx; /* bit/s */
    char ifname[16];
    int disk_due; /* 本记录是否携带磁盘采样 */
    uint32_t disk_seq;
    int disk_state, disk_pct;
    int64_t disk_avail;
    struct extra x;
};

#ifdef __FreeBSD__
/* 自检时列出系统提供与没有提供的统计值，供实机核对。 */
void describe_system(void);

/* 给本进程取固定的名称，并查找另一份已在运行的采集程序。返回其进程号，没有时返回 0，无法判断时返回 -1。
 * 只比较名称，不记录也不上报其他进程的信息。 */
int find_running(void);
#else
/* 测试时改为夹具目录，默认 /proc 与 /sys。 */
extern const char *proc_root, *sys_root;
#endif

int read_cpu(uint64_t *total, uint64_t *idle);
int read_memory(int *pct, int *estimated);
int read_interface(const char *name, uint64_t *rx, uint64_t *tx);
int read_default_route(char name[16]);
int read_uptime(int64_t *seconds);
int read_boot_id(char out[33]);
int read_carrier(const char *name); /* 1 已连接，0 未连接，-1 未知 */
int mount_state(const char *mount);
void read_disk(const char *mount, struct record *r);

/* 读取附加指标，不含 disk_total。 */
void read_extra(struct extra *x);

/* 系统版本与机器类型。读不到时为空字符串。 */
void read_system(char release[65], char machine[65]);

/* 自检发现配置不符时，列出可以填写的分区与网卡。 */
void list_disks(void);
void list_interfaces(void);

int disk_percent(uint64_t blocks, uint64_t bfree, uint64_t bavail);

/* 读取一次计数器。interface 为空时使用默认路由所在网卡。 */
void take_counters(struct counters *c, const char *interface, uint64_t now_ms);

/* 由前后两次读数计算 CPU 与速率，无法可靠计算的字段置为 UNKNOWN。 */
void compute_rates(const struct counters *prev, const struct counters *cur, struct record *r);

#endif
