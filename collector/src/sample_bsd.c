/*
 * FreeBSD 系（含 PS5）的采样。系统没有 /proc，读数来自 sysctl、网卡列表与已挂载分区列表。
 *
 * PS5 的系统由 FreeBSD 11 改造而来，部分统计值可能被去掉或不允许读取。
 * 任何一项读不到、长度不符或明显无效时都按未知处理，不以 0 代替。
 */
#include "sample.h"

#ifdef __FreeBSD__
#include <sys/param.h>
#include <sys/mount.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/sysctl.h>

#include <arpa/inet.h>
#include <errno.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <netinet/in.h>
#include <stdio.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#define MAX_MOUNTS 128
#define MAX_CPUS 64

/* 长度须与预期完全相同，避免把其他格式的内容当作数值。 */
static int fixed(const char *name, void *out, size_t want)
{
    size_t len = want;

    return sysctlbyname(name, out, &len, NULL, 0) || len != want ? -1 : 0;
}

/* 页数在不同版本中为 32 位或 64 位。 */
static int pages(const char *name, uint64_t *out)
{
    unsigned char raw[sizeof *out];
    size_t len = sizeof raw;
    uint32_t narrow;

    if (sysctlbyname(name, raw, &len, NULL, 0))
        return -1;
    if (len == sizeof narrow) {
        memcpy(&narrow, raw, sizeof narrow);
        *out = narrow;
        return 0;
    }
    if (len != sizeof *out)
        return -1;
    memcpy(out, raw, sizeof *out);
    return 0;
}

int read_cpu(uint64_t *total, uint64_t *idle)
{
    long ticks[MAX_CPUS * CPUSTATES];
    size_t len = sizeof ticks, n, i;

    if (!fixed("kern.cp_time", ticks, CPUSTATES * sizeof ticks[0]))
        len = CPUSTATES * sizeof ticks[0];
    else if (sysctlbyname("kern.cp_times", ticks, &len, NULL, 0)) /* 各核分别统计 */
        return -1;
    n = len / sizeof ticks[0];
    if (!n || n % CPUSTATES || len % sizeof ticks[0])
        return -1;
    *total = *idle = 0;
    for (i = 0; i < n; i++) {
        if (ticks[i] < 0)
            return -1;
        *total += (uint64_t)ticks[i];
        if (i % CPUSTATES == CP_IDLE)
            *idle += (uint64_t)ticks[i];
    }
    return *total ? 0 : -1;
}

/* 系统没有“可用内存”，按空闲、非活动与缓存之和估算。 */
int read_memory(int *pct, int *estimated)
{
    uint64_t all, unused, inactive, cache = 0, usable;

    if (pages("vm.stats.vm.v_page_count", &all) || !all || all > UINT64_MAX / 20000 ||
        pages("vm.stats.vm.v_free_count", &unused) || pages("vm.stats.vm.v_inactive_count", &inactive))
        return -1;
    pages("vm.stats.vm.v_cache_count", &cache); /* 新版本已取消，没有时不计 */
    if (unused > all || inactive > all || cache > all || !(unused + inactive))
        return -1; /* 运行中的系统总有少量空闲页，全为 0 说明没有提供 */
    usable = unused + inactive + cache;
    if (usable > all)
        usable = all;
    *pct = (int)(((all - usable) * 10000 + all / 2) / all);
    *estimated = 1;
    return 0;
}

/* 取网卡的统计结构，返回网卡是否启用。长度不符说明系统使用了另一种布局，不能解读。 */
static int interface_data(const char *name, struct if_data *out)
{
    struct ifaddrs *list, *a;
    int rc = -1;

    if (!*name || getifaddrs(&list))
        return -1;
    for (a = list; a; a = a->ifa_next) {
        const struct if_data *d = a->ifa_data;
        if (!a->ifa_addr || a->ifa_addr->sa_family != AF_LINK || !d || strcmp(a->ifa_name, name))
            continue;
        if (d->ifi_datalen == sizeof *d) {
            memcpy(out, d, sizeof *out);
            rc = (a->ifa_flags & IFF_UP) != 0;
        }
        break;
    }
    freeifaddrs(list);
    return rc;
}

int read_interface(const char *name, uint64_t *rx, uint64_t *tx)
{
    struct if_data d;

    if (interface_data(name, &d) < 0)
        return -1;
    *rx = d.ifi_ibytes;
    *tx = d.ifi_obytes;
    /* 正在上报的网卡不可能两个方向都是 0，说明系统没有提供计数。 */
    return *rx || *tx ? 0 : -1;
}

int read_carrier(const char *name)
{
    struct if_data d;
    int up = interface_data(name, &d);

    if (up < 0 || d.ifi_link_state == LINK_STATE_UNKNOWN)
        return -1;
    return up && d.ifi_link_state == LINK_STATE_UP;
}

/* 找出默认路由所在网卡：为数据报套接字选定一个外部地址时，系统会查路由并给出本机地址，
 * 但不发送任何内容。目标是保留的文档地址。 */
int read_default_route(char name[16])
{
    struct sockaddr_in to = {.sin_len = sizeof to, .sin_family = AF_INET, .sin_port = htons(9)}, self;
    socklen_t len = sizeof self;
    struct ifaddrs *list, *a;
    int fd = socket(AF_INET, SOCK_DGRAM | SOCK_CLOEXEC, 0), rc = -1;

    if (fd < 0)
        return -1;
    to.sin_addr.s_addr = htonl(0xc0000201); /* 192.0.2.1 */
    if (connect(fd, (const struct sockaddr *)&to, sizeof to) || getsockname(fd, (struct sockaddr *)&self, &len) ||
        self.sin_addr.s_addr == htonl(INADDR_ANY) || getifaddrs(&list)) {
        close(fd);
        return -1;
    }
    close(fd);
    for (a = list; a && rc; a = a->ifa_next) {
        size_t n = strlen(a->ifa_name);
        if (n < 16 && a->ifa_addr && a->ifa_addr->sa_family == AF_INET &&
            ((const struct sockaddr_in *)(const void *)a->ifa_addr)->sin_addr.s_addr == self.sin_addr.s_addr) {
            memcpy(name, a->ifa_name, n + 1);
            rc = 0;
        }
    }
    freeifaddrs(list);
    return rc;
}

int read_uptime(int64_t *seconds)
{
    struct timespec t;

    if (clock_gettime(CLOCK_UPTIME, &t) || t.tv_sec <= 0)
        return -1;
    *seconds = t.tv_sec;
    return 0;
}

/* 系统没有开机标识。网关在标识为空时改用运行时间判断是否为同一台设备。 */
int read_boot_id(char out[33])
{
    out[0] = 0;
    return -1;
}

static struct statfs mounts[MAX_MOUNTS];

/* 从挂载列表中查找，不需要分区目录的访问权限。同一挂载点可能被多次覆盖，以最后一条为准。 */
static int find_mount(const char *mount, struct statfs *out)
{
    int n = getfsstat(mounts, sizeof mounts, MNT_NOWAIT), i, state;

    if (n <= 0)
        return DISK_ERROR;
    state = n >= MAX_MOUNTS ? DISK_ERROR : DISK_MISSING; /* 列表可能不完整时不能断定缺失 */
    for (i = 0; i < n; i++)
        if (!strcmp(mounts[i].f_mntonname, mount)) {
            *out = mounts[i];
            state = mounts[i].f_flags & MNT_RDONLY ? DISK_READONLY : DISK_OK;
        }
    return state;
}

int mount_state(const char *mount)
{
    struct statfs s;

    return find_mount(mount, &s);
}

void read_disk(const char *mount, struct record *r)
{
    struct statfs s, fresh;
    uint64_t avail;

    r->disk_pct = UNKNOWN;
    r->disk_avail = UNKNOWN;
    r->disk_state = find_mount(mount, &s);
    if (r->disk_state != DISK_OK && r->disk_state != DISK_READONLY)
        return;
    /* 列表中的容量可能是缓存值，能直接查询时以查询结果为准。 */
    if (!statfs(mount, &fresh) && !strcmp(fresh.f_mntonname, mount))
        s = fresh;
    if (!s.f_blocks || !s.f_bsize) {
        r->disk_state = DISK_ERROR;
        return;
    }
    avail = s.f_bavail > 0 ? (uint64_t)s.f_bavail : 0; /* 只剩保留空间时为负数 */
    r->disk_pct = disk_percent(s.f_blocks, s.f_bfree, avail);
    if (r->disk_pct != UNKNOWN && avail <= (uint64_t)INT64_MAX / s.f_bsize)
        r->disk_avail = (int64_t)(avail * s.f_bsize);
}

void describe_system(void)
{
    static const char *const names[] = {"kern.cp_time", "kern.cp_times", "vm.stats.vm.v_page_count", "vm.stats.vm.v_free_count",
                                        "vm.stats.vm.v_inactive_count", "kern.osrelease", "hw.machine"};
    struct ifaddrs *list, *a;
    size_t i;
    int n, k;

    for (i = 0; i < sizeof names / sizeof names[0]; i++) {
        size_t len = 0;
        if (sysctlbyname(names[i], NULL, &len, NULL, 0))
            fprintf(stderr, "读不到 %s：%s\n", names[i], strerror(errno));
    }
    if (getifaddrs(&list)) {
        fprintf(stderr, "读不到网卡列表：%s\n", strerror(errno));
    } else {
        for (a = list; a; a = a->ifa_next) {
            const struct if_data *d = a->ifa_data;
            if (a->ifa_addr && a->ifa_addr->sa_family == AF_LINK && d)
                fprintf(stderr, "网卡 %s：结构长度 %u（应为 %u），下行 %llu 字节，上行 %llu 字节\n", a->ifa_name, (unsigned)d->ifi_datalen,
                        (unsigned)sizeof *d, (unsigned long long)d->ifi_ibytes, (unsigned long long)d->ifi_obytes);
        }
        freeifaddrs(list);
    }
    n = getfsstat(mounts, sizeof mounts, MNT_NOWAIT);
    if (n < 0)
        fprintf(stderr, "读不到分区列表：%s\n", strerror(errno));
    for (k = 0; k < n; k++) {
        uint64_t mib = mounts[k].f_blocks / 1024 * mounts[k].f_bsize / 1024;
        if (mib)
            fprintf(stderr, "分区 %s：共 %llu MiB%s\n", mounts[k].f_mntonname, (unsigned long long)mib,
                    mounts[k].f_flags & MNT_RDONLY ? "，只读" : "");
    }
}
#endif
