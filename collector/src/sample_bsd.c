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
#include <sys/socketvar.h>
#include <sys/sysctl.h>
#include <sys/user.h>
#include <vm/vm_param.h>

#include <arpa/inet.h>
#include <errno.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <netinet/in.h>
#include <netinet/in_systm.h>
#include <netinet/ip.h>
#include <netinet/in_pcb.h>
#include <stdio.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#ifdef __PROSPERO__
#include <sys/syscall.h>
/* 主机系统库中的只读查询。声明为弱符号：某个系统版本没有提供时地址为空，程序仍能启动。 */
extern int sceKernelGetCpuTemperature(int *) __attribute__((weak));
extern int sceKernelGetSocSensorTemperature(int, int *) __attribute__((weak));
extern int sceKernelGetHwModelName(char *) __attribute__((weak));
extern int sceKernelGetProsperoSystemSwVersion(void *) __attribute__((weak));
#else
#include <sys/utsname.h>
#endif

#define MAX_MOUNTS 128
#define MAX_CPUS 64
#define NAME "litemon-collector" /* 本程序的进程名，用于发现重复运行 */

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
    r->disk_avail = r->x.disk_total = UNKNOWN;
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
    if (r->disk_pct != UNKNOWN && s.f_blocks <= (uint64_t)INT64_MAX / s.f_bsize)
        r->x.disk_total = (int64_t)(s.f_blocks * s.f_bsize);
}

/* 进程表。只使用其中的进程号、启动时间与名称，名称只与本程序比较。 */
static union {
    struct kinfo_proc align;
    char bytes[2 << 20];
} processes;

static size_t read_processes(void)
{
    int mib[] = {CTL_KERN, KERN_PROC, KERN_PROC_PROC};
    size_t len = sizeof processes;

    return sysctl(mib, 3, processes.bytes, &len, NULL, 0) || len > sizeof processes ? 0 : len;
}

static const struct kinfo_proc *next_process(size_t *at, size_t len)
{
    const struct kinfo_proc *p = (const void *)(processes.bytes + *at);

    /* 结构比预期短说明系统使用了另一种布局，不能解读。 */
    if (len - *at < sizeof *p || p->ki_structsize < (int)sizeof *p || (size_t)p->ki_structsize > len - *at)
        return NULL;
    *at += (size_t)p->ki_structsize;
    return p;
}

/* 看不到 1 号进程说明系统隐藏了其他用户的进程，此时个数没有意义。 */
static int read_procs(void)
{
    const struct kinfo_proc *p;
    size_t at = 0, len = read_processes();
    int n = 0, init = 0;

    while ((p = next_process(&at, len))) {
        n += p->ki_pid > 0; /* 0 号是内核 */
        init |= p->ki_pid == 1;
    }
    return n && init && at == len ? n : UNKNOWN;
}

int find_running(void)
{
    const struct kinfo_proc *p, *self = NULL;
    size_t at = 0, len;
    int pid = getpid(), other = 0;

#ifdef __PROSPERO__
    syscall(SYS_thr_set_name, -1L, NAME); /* 加载器给每个程序相同的名称 */
#endif
    len = read_processes();
    while ((p = next_process(&at, len)))
        if (p->ki_pid == pid)
            self = p;
    /* 名称没有设置成功时，也无法认出另一份。 */
    if (!self || (strcmp(self->ki_comm, NAME) && strncmp(self->ki_tdname, NAME, TDNAMLEN)))
        return -1;
    for (at = 0; (p = next_process(&at, len));) {
        long earlier = p->ki_start.tv_sec - self->ki_start.tv_sec;
        if (p->ki_pid == pid || p->ki_stat == SZOMB || (strcmp(p->ki_comm, NAME) && strncmp(p->ki_tdname, NAME, TDNAMLEN)))
            continue;
        if (!earlier)
            earlier = p->ki_start.tv_usec - self->ki_start.tv_usec;
        /* 两份几乎同时启动时，后启动的退出，避免互相退让。 */
        if (earlier < 0 || (!earlier && p->ki_pid < pid))
            other = p->ki_pid;
    }
    return other;
}

static int read_uint(const char *name)
{
    int v;

    return fixed(name, &v, sizeof v) || v < 0 ? UNKNOWN : v;
}

/* 较早的系统没有 UDP 个数，但套接字列表的开头写明了总数。缓冲区只放得下开头，因此总会返回“空间不足”。 */
static int read_udp(void)
{
    struct xinpgen head;
    size_t len = sizeof head;
    int n = read_uint("net.inet.udp.pcbcount");

    if (n != UNKNOWN)
        return n;
    memset(&head, 0, sizeof head);
    if (sysctlbyname("net.inet.udp.pcblist", &head, &len, NULL, 0) && errno != ENOMEM)
        return UNKNOWN;
    return head.xig_len == sizeof head && head.xig_count <= INT32_MAX ? (int)head.xig_count : UNKNOWN;
}

/* 所有交换设备合计。没有启用时为未知。 */
static int read_swap(void)
{
    int mib[16];
    size_t depth = sizeof mib / sizeof *mib - 1;
    uint64_t total = 0, used = 0;

    if (sysctlnametomib("vm.swap_info", mib, &depth))
        return UNKNOWN;
    for (mib[depth] = 0; mib[depth] < 64; mib[depth]++) {
        struct xswdev d;
        size_t len = sizeof d;

        if (sysctl(mib, (u_int)depth + 1, &d, &len, NULL, 0))
            break;
        if (len != sizeof d || d.xsw_version != XSWDEV_VERSION || d.xsw_nblks < 0 || d.xsw_used < 0)
            return UNKNOWN;
        total += (uint64_t)d.xsw_nblks;
        used += (uint64_t)d.xsw_used;
    }
    return total && used <= total ? (int)((used * 10000 + total / 2) / total) : UNKNOWN;
}

/* 最高的一处温度，以 0.1 摄氏度为单位。明显无效的读数不采用。 */
static int read_temp(void)
{
    int best = UNKNOWN;
#ifdef __PROSPERO__
    int t = 0;

    if (sceKernelGetCpuTemperature && !sceKernelGetCpuTemperature(&t) && t > 0 && t < 150)
        best = t * 10;
    t = 0;
    if (sceKernelGetSocSensorTemperature && !sceKernelGetSocSensorTemperature(0, &t) && t > 0 && t < 150 && t * 10 > best)
        best = t * 10;
#else
    static const struct { const char *name; int count; } sources[] = {{"dev.cpu.%d.temperature", MAX_CPUS}, {"hw.acpi.thermal.tz%d.temperature", 16}};
    char name[48];
    size_t s;
    int i;

    for (s = 0; s < sizeof sources / sizeof *sources; s++)
        for (i = 0; i < sources[s].count; i++) {
            int kelvin; /* 以 0.1 开尔文为单位 */
            snprintf(name, sizeof name, sources[s].name, i);
            if (fixed(name, &kelvin, sizeof kelvin))
                break;
            kelvin -= 2731;
            if (kelvin > 0 && kelvin < 1500 && kelvin > best)
                best = kelvin;
        }
#endif
    return best;
}

void read_extra(struct extra *x)
{
    struct loadavg load;
    unsigned long bytes;
    uint64_t n;
    int i;

    x->load[0] = x->load[1] = x->load[2] = UNKNOWN;
    if (!fixed("vm.loadavg", &load, sizeof load) && load.fscale > 0)
        for (i = 0; i < 3; i++) {
            n = (uint64_t)load.ldavg[i] * 100 / (uint64_t)load.fscale;
            x->load[i] = n <= 10000000 ? (int)n : UNKNOWN;
        }
    x->swap = read_swap();
    x->tcp = read_uint("net.inet.tcp.pcbcount");
    x->udp = read_udp();
    x->procs = read_procs();
    x->cores = read_uint("hw.ncpu");
    x->temp = read_temp();
    x->mem_total = UNKNOWN;
    if (!fixed("hw.physmem", &bytes, sizeof bytes) && bytes && bytes <= INT64_MAX)
        x->mem_total = (int64_t)bytes;
    else if (!pages("vm.stats.vm.v_page_count", &n) && n && n <= (uint64_t)(INT64_MAX / getpagesize()))
        x->mem_total = (int64_t)n * getpagesize();
}

/* 只在首次调用时查询，主程序在放弃特权之前调用一次。 */
void read_system(char release[65], char machine[65])
{
    static char known[2][65];

    if (!known[0][0] && !known[1][0]) {
#ifdef __PROSPERO__
        /* 开头 8 字节是结构长度，其后是 28 字节的版本文字，如“ 9.400.001”。多留空间以防系统写入更长的内容。 */
        union {
            uint64_t size;
            char bytes[256];
        } sw = {.size = 40};
        char model[1024] = "";
        size_t len = 64;

        if (sceKernelGetProsperoSystemSwVersion && !sceKernelGetProsperoSystemSwVersion(&sw)) {
            const char *v = sw.bytes + 8;
            size_t n;
            while (v < sw.bytes + 36 && (*v == ' ' || *v == '0'))
                v++;
            n = strspn(v, "0123456789.");
            if (n && n < 28)
                snprintf(known[0], sizeof known[0], "PS5-%.*s", (int)n, v);
        }
        if (!known[0][0])
            sysctlbyname("kern.osrelease", known[0], &len, NULL, 0);
        if (sceKernelGetHwModelName && !sceKernelGetHwModelName(model) && !strncmp(model, "CFI", 3))
            snprintf(known[1], sizeof known[1], "%.16s", model);
        len = 64;
        if (!known[1][0])
            sysctlbyname("hw.machine", known[1], &len, NULL, 0);
#else
        struct utsname u = {.release = "", .machine = ""};
        uname(&u);
        snprintf(known[0], sizeof known[0], "%.64s", u.release);
        snprintf(known[1], sizeof known[1], "%.64s", u.machine);
#endif
    }
    memcpy(release, known[0], 65);
    memcpy(machine, known[1], 65);
}

void list_disks(void)
{
    int n = getfsstat(mounts, sizeof mounts, MNT_NOWAIT), i;

    if (n < 0)
        fprintf(stderr, "          读不到分区列表：%s\n", strerror(errno));
    for (i = 0; i < n; i++) {
        uint64_t mib = mounts[i].f_blocks / 1024 * mounts[i].f_bsize / 1024;
        if (mib)
            fprintf(stderr, "          可选分区 %s：共 %llu MiB%s\n", mounts[i].f_mntonname, (unsigned long long)mib,
                    mounts[i].f_flags & MNT_RDONLY ? "，只读" : "");
    }
}

void list_interfaces(void)
{
    struct ifaddrs *list, *a;

    if (getifaddrs(&list)) {
        fprintf(stderr, "          读不到网卡列表：%s\n", strerror(errno));
        return;
    }
    for (a = list; a; a = a->ifa_next) {
        const struct if_data *d = a->ifa_data;
        if (a->ifa_addr && a->ifa_addr->sa_family == AF_LINK && d)
            fprintf(stderr, "          可选网卡 %s：结构长度 %u（应为 %u），下行 %llu 字节，上行 %llu 字节\n", a->ifa_name, (unsigned)d->ifi_datalen,
                    (unsigned)sizeof *d, (unsigned long long)d->ifi_ibytes, (unsigned long long)d->ifi_obytes);
    }
    freeifaddrs(list);
}

void describe_system(void)
{
    static const char *const names[] = {"kern.cp_time", "kern.cp_times", "vm.stats.vm.v_page_count", "vm.stats.vm.v_free_count",
                                        "vm.stats.vm.v_inactive_count", "vm.loadavg", "vm.swap_info", "net.inet.tcp.pcbcount",
                                        "net.inet.udp.pcbcount", "net.inet.udp.pcblist", "hw.ncpu", "hw.physmem", "kern.osrelease", "hw.machine"};
    char release[65], machine[65];
    size_t i;

    read_system(release, machine);
    fprintf(stderr, "诊断信息（供排查，不含密钥）\n  系统 %s，机型 %s，进程表 %u 字节\n", release, machine, (unsigned)read_processes());
#ifdef __PROSPERO__
    fprintf(stderr, "  系统库：处理器温度 %s，芯片温度 %s，机型 %s，系统版本 %s\n", sceKernelGetCpuTemperature ? "有" : "无",
            sceKernelGetSocSensorTemperature ? "有" : "无", sceKernelGetHwModelName ? "有" : "无",
            sceKernelGetProsperoSystemSwVersion ? "有" : "无");
#endif
    for (i = 0; i < sizeof names / sizeof names[0]; i++) {
        size_t len = 0;
        int mib[16];
        size_t depth = 16;
        /* vm.swap_info 是一组数值，只确认名称存在。 */
        if (sysctlbyname(names[i], NULL, &len, NULL, 0) && sysctlnametomib(names[i], mib, &depth))
            fprintf(stderr, "  系统没有提供 %s：%s\n", names[i], strerror(errno));
        else
            fprintf(stderr, "  系统提供了 %s，长度 %u\n", names[i], (unsigned)len);
    }
}
#endif
