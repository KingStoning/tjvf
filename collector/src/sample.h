/* 采样：只读取 /proc 与 /sys 中固定的系统统计值。 */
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

/* 对外记录。百分比以 0.01 为单位，UNKNOWN 表示未知。 */
struct record {
    uint64_t at_ms;
    int64_t uptime;
    char boot[33]; /* 本次启动的随机标识，供网关识别重复设备 */
    int cpu, mem, mem_estimated;
    int64_t rx, tx; /* bit/s */
    char ifname[16];
    int disk_due; /* 本记录是否携带磁盘采样 */
    uint32_t disk_seq;
    int disk_state, disk_pct;
    int64_t disk_avail;
};

/* 测试时改为夹具目录，默认 /proc 与 /sys。 */
extern const char *proc_root, *sys_root;

int read_cpu(uint64_t *total, uint64_t *idle);
int read_memory(int *pct, int *estimated);
int read_interface(const char *name, uint64_t *rx, uint64_t *tx);
int read_default_route(char name[16]);
int read_uptime(int64_t *seconds);
int read_boot_id(char out[33]);
int read_carrier(const char *name); /* 1 已连接，0 未连接，-1 未知 */
int mount_state(const char *mount);
void read_disk(const char *mount, struct record *r);
int disk_percent(uint64_t blocks, uint64_t bfree, uint64_t bavail);

/* 读取一次计数器。interface 为空时使用默认路由所在网卡。 */
void take_counters(struct counters *c, const char *interface, uint64_t now_ms);

/* 32 位 times() 节拍扩展为不回绕的毫秒单调时钟，供 Linux 2.4 等无 CLOCK_MONOTONIC 内核使用。 */
struct mono_ticks {
    unsigned long last;
    uint64_t total;
    int primed;
};

uint64_t mono_ticks_ms(struct mono_ticks *m, unsigned long ticks, long hz);
uint64_t monotonic_ms_fallback(void);
uint64_t monotonic_ms(void);

/* 由前后两次读数计算 CPU 与速率，无法可靠计算的字段置为 UNKNOWN。 */
void compute_rates(const struct counters *prev, const struct counters *cur, struct record *r);

#endif
