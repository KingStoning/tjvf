#include "sample.h"

#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

/* 与网关接受的上限一致。计数器异常跳变时只丢弃这一项，否则整条记录都会被网关拒绝。 */
#define MAX_RATE 400000000000ull

#ifndef __FreeBSD__ /* FreeBSD 系（含 PS5）没有 /proc，读取方式见 sample_bsd.c */
#include <sys/statvfs.h>
#include <sys/syscall.h>
#include <sys/utsname.h>

const char *proc_root = "/proc", *sys_root = "/sys";

/* 按行读取。超长行只保留开头，其余丢弃。 */
struct lines {
    int fd;
    unsigned pos, len;
    char in[512];
    char line[384];
};

static int lines_open(struct lines *l, const char *root, const char *name)
{
    char path[160];

    if ((unsigned)snprintf(path, sizeof path, "%s/%s", root, name) >= sizeof path)
        return -1;
    l->pos = l->len = 0;
    l->fd = open(path, O_RDONLY | O_CLOEXEC);
    return l->fd < 0 ? -1 : 0;
}

static char *lines_next(struct lines *l)
{
    unsigned out = 0;
    int any = 0;

    for (;;) {
        if (l->pos == l->len) {
            ssize_t n;
            do
                n = read(l->fd, l->in, sizeof l->in);
            while (n < 0 && errno == EINTR);
            if (n <= 0)
                break;
            l->pos = 0;
            l->len = (unsigned)n;
        }
        any = 1;
        if (l->in[l->pos] == '\n') {
            l->pos++;
            l->line[out] = 0;
            return l->line;
        }
        if (out < sizeof l->line - 1)
            l->line[out++] = l->in[l->pos];
        l->pos++;
    }
    if (!any)
        return NULL;
    l->line[out] = 0;
    return l->line;
}

/* 解析十进制数并前移指针，溢出或无数字返回 -1。 */
static int number(const char **p, uint64_t *out)
{
    const char *s = *p;
    uint64_t v = 0;

    while (*s == ' ' || *s == '\t')
        s++;
    if (*s < '0' || *s > '9')
        return -1;
    for (; *s >= '0' && *s <= '9'; s++) {
        unsigned d = (unsigned)(*s - '0');
        if (v > (UINT64_MAX - d) / 10)
            return -1;
        v = v * 10 + d;
    }
    *p = s;
    *out = v;
    return 0;
}

int read_cpu(uint64_t *total, uint64_t *idle)
{
    struct lines l;
    const char *p;
    uint64_t v[8] = {0};
    int i, n = 0;

    if (lines_open(&l, proc_root, "stat"))
        return -1;
    p = lines_next(&l);
    if (p && !strncmp(p, "cpu ", 4)) {
        p += 4;
        /* user nice system idle iowait irq softirq steal。
         * 其后的 guest 已计入 user、nice，不重复累加。 */
        while (n < 8 && !number(&p, &v[n]))
            n++;
    }
    close(l.fd);
    if (n < 4)
        return -1;
    *total = 0;
    for (i = 0; i < 8; i++)
        *total += v[i];
    *idle = v[3] + v[4];
    return 0;
}

/* 读取“名称: 数值”形式的文件，seen 标明哪些名称有值。 */
static int read_fields(const char *file, const char *const *names, int count, uint64_t *v, int *seen)
{
    struct lines l;
    char *s;
    int i;

    memset(seen, 0, (size_t)count * sizeof *seen);
    if (lines_open(&l, proc_root, file))
        return -1;
    while ((s = lines_next(&l))) {
        for (i = 0; i < count; i++) {
            size_t n = strlen(names[i]);
            const char *p = s + n;
            if (!strncmp(s, names[i], n) && !number(&p, &v[i]))
                seen[i] = 1;
        }
    }
    close(l.fd);
    return 0;
}

int read_memory(int *pct, int *estimated)
{
    enum { TOTAL, FREE, AVAILABLE, BUFFERS, CACHED, FIELDS };
    static const char *const names[FIELDS] = {"MemTotal:", "MemFree:", "MemAvailable:", "Buffers:", "Cached:"};
    uint64_t v[FIELDS], usable;
    int seen[FIELDS];

    if (read_fields("meminfo", names, FIELDS, v, seen))
        return -1;
    if (!seen[TOTAL] || !v[TOTAL])
        return -1;
    if (seen[AVAILABLE]) {
        usable = v[AVAILABLE];
        *estimated = 0;
    } else {
        if (!seen[FREE] || !seen[BUFFERS] || !seen[CACHED])
            return -1;
        usable = v[FREE] + v[BUFFERS] + v[CACHED];
        *estimated = 1;
    }
    if (usable > v[TOTAL])
        usable = v[TOTAL];
    *pct = (int)(((v[TOTAL] - usable) * 10000 + v[TOTAL] / 2) / v[TOTAL]);
    return 0;
}

int read_interface(const char *name, uint64_t *rx, uint64_t *tx)
{
    struct lines l;
    size_t n = strlen(name);
    int rc = -1;
    char *s;

    if (!n || lines_open(&l, proc_root, "net/dev"))
        return -1;
    while ((s = lines_next(&l))) {
        const char *p = s;
        uint64_t skip;
        int i;

        while (*p == ' ')
            p++;
        /* 旧内核的计数可能紧跟冒号，没有空格。 */
        if (strncmp(p, name, n) || p[n] != ':')
            continue;
        p += n + 1;
        if (number(&p, rx))
            break;
        for (i = 0; i < 7; i++)
            if (number(&p, &skip))
                break;
        if (i == 7 && !number(&p, tx))
            rc = 0;
        break;
    }
    close(l.fd);
    return rc;
}

int read_default_route(char name[16])
{
    struct lines l;
    int rc = -1;
    char *s;

    if (lines_open(&l, proc_root, "net/route"))
        return -1;
    while (rc && (s = lines_next(&l))) {
        size_t n = strcspn(s, "\t ");
        const char *dest = s + n + strspn(s + n, "\t "), *mask = dest;
        int column;

        /* 目标之后第六列是掩码。0.0.0.0/1 这类由 VPN 添加的路由目标也是全 0，不是默认路由。 */
        for (column = 0; column < 6 && *mask; column++) {
            mask += strcspn(mask, "\t ");
            mask += strspn(mask, "\t ");
        }
        if (n && n < 16 && !strncmp(dest, "00000000", 8) && (!*mask || !strncmp(mask, "00000000", 8))) {
            memcpy(name, s, n);
            name[n] = 0;
            rc = 0;
        }
    }
    close(l.fd);
    return rc;
}

int read_uptime(int64_t *seconds)
{
    struct lines l;
    const char *p;
    uint64_t v;
    int rc = -1;

    if (lines_open(&l, proc_root, "uptime"))
        return -1;
    p = lines_next(&l);
    if (p && !number(&p, &v) && v < INT64_MAX) {
        *seconds = (int64_t)v;
        rc = 0;
    }
    close(l.fd);
    return rc;
}

int read_boot_id(char out[33])
{
    struct lines l;
    const char *p;
    unsigned n = 0;

    out[0] = 0;
    if (lines_open(&l, proc_root, "sys/kernel/random/boot_id"))
        return -1;
    p = lines_next(&l);
    for (; p && *p && n < 32; p++)
        if ((*p >= '0' && *p <= '9') || (*p >= 'a' && *p <= 'f'))
            out[n++] = *p;
    close(l.fd);
    out[n == 32 ? 32 : 0] = 0;
    return n == 32 ? 0 : -1;
}

int read_carrier(const char *name)
{
    struct lines l;
    char path[64];
    const char *p;
    int rc = -1;

    if (!*name)
        return -1;
    snprintf(path, sizeof path, "class/net/%.15s/carrier", name);
    if (lines_open(&l, sys_root, path))
        return -1;
    /* 网卡停用时读取会返回 EINVAL，等同于未连接。 */
    p = lines_next(&l);
    rc = p && *p == '1';
    close(l.fd);
    return rc;
}

/* 比较挂载点，处理 \040 这类八进制转义。 */
static int same_mount(const char *escaped, size_t len, const char *want)
{
    size_t i = 0;

    while (i < len && *want) {
        char c = escaped[i++];
        if (c == '\\' && i + 3 <= len) {
            c = (char)((escaped[i] - '0') << 6 | (escaped[i + 1] - '0') << 3 | (escaped[i + 2] - '0'));
            i += 3;
        }
        if (c != *want++)
            return 0;
    }
    return i == len && !*want;
}

int mount_state(const char *mount)
{
    struct lines l;
    int state = DISK_MISSING;
    char *s;

    if (lines_open(&l, proc_root, "mounts"))
        return DISK_ERROR;
    /* 同一挂载点可能被多次覆盖，以最后一条为准。 */
    while ((s = lines_next(&l))) {
        char *point = strchr(s, ' '), *type, *opts;
        if (!point || !(type = strchr(++point, ' ')) || !(opts = strchr(type + 1, ' ')))
            continue;
        if (same_mount(point, (size_t)(type - point), mount))
            state = strncmp(opts + 1, "ro", 2) || (opts[3] != ',' && opts[3] != ' ') ? DISK_OK : DISK_READONLY;
    }
    close(l.fd);
    return state;
}
#endif

int disk_percent(uint64_t blocks, uint64_t bfree, uint64_t bavail)
{
    uint64_t used = blocks - bfree, all;

    if (!blocks || bfree > blocks || bavail > bfree)
        return UNKNOWN;
    all = used + bavail;
    /* 以普通用户可用空间为准，与 df 口径一致。数值极大时先右移避免溢出。 */
    while (all > UINT64_MAX / 20000) {
        all >>= 1;
        used >>= 1;
    }
    return all ? (int)((used * 10000 + all / 2) / all) : 10000;
}

#ifndef __FreeBSD__
void read_disk(const char *mount, struct record *r)
{
    struct statvfs s;
    uint64_t unit;

    r->disk_pct = UNKNOWN;
    r->disk_avail = r->x.disk_total = UNKNOWN;
    r->disk_state = mount_state(mount);
    if (r->disk_state != DISK_OK && r->disk_state != DISK_READONLY)
        return;
    if (statvfs(mount, &s) || !s.f_blocks) {
        r->disk_state = DISK_ERROR;
        return;
    }
    unit = s.f_frsize ? s.f_frsize : s.f_bsize;
    r->disk_pct = disk_percent(s.f_blocks, s.f_bfree, s.f_bavail);
    if (r->disk_pct != UNKNOWN && unit && s.f_bavail <= (uint64_t)INT64_MAX / unit)
        r->disk_avail = (int64_t)(s.f_bavail * unit);
    if (r->disk_pct != UNKNOWN && unit && s.f_blocks <= (uint64_t)INT64_MAX / unit)
        r->x.disk_total = (int64_t)(s.f_blocks * unit);
}

static void read_load(int load[3])
{
    struct lines l;
    const char *p;
    int i;

    if (lines_open(&l, proc_root, "loadavg"))
        return;
    p = lines_next(&l);
    for (i = 0; p && i < 3; i++) {
        uint64_t whole;
        if (number(&p, &whole) || whole > 100000 || p[0] != '.' || p[1] < '0' || p[1] > '9' || p[2] < '0' || p[2] > '9')
            break;
        load[i] = (int)whole * 100 + (p[1] - '0') * 10 + (p[2] - '0');
        p += 3;
    }
    close(l.fd);
}

/* 在线的逻辑核数：stat 中 cpu0、cpu1 … 的行数。 */
static int read_cores(void)
{
    struct lines l;
    char *s;
    int n = 0;

    if (lines_open(&l, proc_root, "stat"))
        return UNKNOWN;
    while ((s = lines_next(&l)) && !strncmp(s, "cpu", 3))
        n += s[3] >= '0' && s[3] <= '9';
    close(l.fd);
    return n ? n : UNKNOWN;
}

/* 使用中的套接字个数，含监听，不含已关闭等待超时的。没有 IPv6 时只计 IPv4。 */
static void read_sockets(int *tcp, int *udp)
{
    static const char *const v4[] = {"TCP: inuse", "UDP: inuse"}, *const v6[] = {"TCP6: inuse", "UDP6: inuse"};
    uint64_t a[2], b[2];
    int seen[2], more[2], i, *out[2];

    out[0] = tcp;
    out[1] = udp;
    if (read_fields("net/sockstat", v4, 2, a, seen))
        return;
    read_fields("net/sockstat6", v6, 2, b, more);
    for (i = 0; i < 2; i++) {
        uint64_t n = seen[i] ? a[i] + (more[i] ? b[i] : 0) : UINT64_MAX;
        if (n <= INT32_MAX)
            *out[i] = (int)n;
    }
}

/* 进程个数：/proc 下以数字命名的目录数。只计数，不读取任何进程的内容。
 * 看不到 1 号进程说明系统隐藏了其他用户的进程，此时个数没有意义。 */
static int read_procs(void)
{
    /* 与内核 linux_dirent64 的布局一致。 */
    enum { RECLEN = 16, NAME = 19 };
    char buf[2048];
    int fd = open(proc_root, O_RDONLY | O_DIRECTORY | O_CLOEXEC), n = 0, init = 0;

    if (fd < 0)
        return UNKNOWN;
    for (;;) {
        long got = syscall(SYS_getdents64, fd, buf, sizeof buf), at;
        unsigned short len;

        if (got < 0) {
            n = 0;
            break;
        }
        if (!got)
            break;
        for (at = 0; at + NAME < got; at += len) {
            const char *name = buf + at + NAME;
            memcpy(&len, buf + at + RECLEN, sizeof len);
            if (len <= NAME)
                break;
            if (*name >= '1' && *name <= '9' && strspn(name, "0123456789") == strlen(name)) {
                n++;
                init |= !strcmp(name, "1");
            }
        }
    }
    close(fd);
    return n && init ? n : UNKNOWN;
}

/* 读取毫摄氏度，换算为 0.1 度。未接传感器时常见 0、负数或极大值，都不可信。 */
static int read_millidegrees(const char *path)
{
    struct lines l;
    const char *p;
    uint64_t v = 0;

    if (lines_open(&l, sys_root, path))
        return UNKNOWN;
    p = lines_next(&l);
    if (!p || number(&p, &v))
        v = 0;
    close(l.fd);
    return v >= 1000 && v < 150000 ? (int)(v / 100) : UNKNOWN;
}

/* 主板芯片的传感器常有没接线的通道，读数是假的，只采用处理器相关的。 */
static int is_cpu_sensor(const char *path)
{
    static const char *const known[] = {"core", "cpu", "soc", "k8temp", "k10temp", "zenpower", "therm"};
    struct lines l;
    const char *name;
    size_t i;
    int rc = 0;

    if (lines_open(&l, sys_root, path))
        return 0;
    name = lines_next(&l);
    for (i = 0; name && i < sizeof known / sizeof *known; i++)
        rc |= strstr(name, known[i]) != NULL;
    close(l.fd);
    return rc;
}

/* 最高的一处温度。优先用内核的温控区，没有时再看硬件监控。旧内核的硬件监控文件在 device 目录下。 */
static int read_temp(void)
{
    static const char *const dirs[] = {"", "device/"};
    char path[64];
    int best = UNKNOWN, i, j;
    size_t d;

    for (i = 0; i < 32; i++) {
        int t;
        snprintf(path, sizeof path, "class/thermal/thermal_zone%d/temp", i);
        t = read_millidegrees(path);
        best = t > best ? t : best;
    }
    for (i = 0; best == UNKNOWN && i < 16; i++) {
        for (d = 0; d < sizeof dirs / sizeof *dirs; d++) {
            snprintf(path, sizeof path, "class/hwmon/hwmon%d/%sname", i, dirs[d]);
            if (!is_cpu_sensor(path))
                continue;
            for (j = 1; j <= 16; j++) {
                int t;
                snprintf(path, sizeof path, "class/hwmon/hwmon%d/%stemp%d_input", i, dirs[d], j);
                t = read_millidegrees(path);
                best = t > best ? t : best;
            }
        }
    }
    return best;
}

void read_extra(struct extra *x)
{
    enum { TOTAL, SWAP, SWAP_FREE, FIELDS };
    static const char *const names[FIELDS] = {"MemTotal:", "SwapTotal:", "SwapFree:"};
    uint64_t v[FIELDS];
    int seen[FIELDS];

    x->load[0] = x->load[1] = x->load[2] = x->swap = x->tcp = x->udp = UNKNOWN;
    x->mem_total = UNKNOWN;
    read_load(x->load);
    if (!read_fields("meminfo", names, FIELDS, v, seen)) {
        if (seen[TOTAL] && v[TOTAL] && v[TOTAL] <= INT64_MAX / 1024)
            x->mem_total = (int64_t)(v[TOTAL] * 1024);
        if (seen[SWAP] && seen[SWAP_FREE] && v[SWAP] && v[SWAP_FREE] <= v[SWAP] && v[SWAP] <= UINT64_MAX / 20000)
            x->swap = (int)(((v[SWAP] - v[SWAP_FREE]) * 10000 + v[SWAP] / 2) / v[SWAP]);
    }
    read_sockets(&x->tcp, &x->udp);
    x->procs = read_procs();
    x->cores = read_cores();
    x->temp = read_temp();
}

void read_system(char release[65], char machine[65])
{
    struct utsname u = {.release = "", .machine = ""};

    uname(&u);
    snprintf(release, 65, "%s", u.release);
    snprintf(machine, 65, "%s", u.machine);
}

void list_disks(void)
{
    struct lines l;
    char *s;

    if (lines_open(&l, proc_root, "mounts"))
        return;
    while ((s = lines_next(&l))) {
        char *point = strchr(s, ' '), *end = point ? strchr(point + 1, ' ') : NULL;
        if (*s != '/' || !end) /* 只列出来自设备的分区 */
            continue;
        *end = 0;
        fprintf(stderr, "          可选分区 %s\n", point + 1);
    }
    close(l.fd);
}

void list_interfaces(void)
{
    struct lines l;
    char *s;

    if (lines_open(&l, proc_root, "net/dev"))
        return;
    while ((s = lines_next(&l))) {
        size_t n;
        s += strspn(s, " ");
        n = strcspn(s, ":");
        if (s[n] && n < 16 && !memchr(s, '|', n) && strncmp(s, "lo:", 3))
            fprintf(stderr, "          可选网卡 %.*s\n", (int)n, s);
    }
    close(l.fd);
}
#endif

void take_counters(struct counters *c, const char *interface, uint64_t now_ms)
{
    memset(c, 0, sizeof *c);
    c->at_ms = now_ms;
    c->cpu_ok = !read_cpu(&c->cpu_total, &c->cpu_idle);
    if (*interface)
        memcpy(c->ifname, interface, strlen(interface) + 1);
    else if (read_default_route(c->ifname))
        return;
    c->net_ok = !read_interface(c->ifname, &c->rx, &c->tx);
}

/* 计数器变小说明发生回绕或重启，丢弃该区间。 */
static int64_t rate(uint64_t before, uint64_t after, uint64_t ms)
{
    uint64_t bytes = after - before;

    if (after < before || bytes > UINT64_MAX / 8000 || bytes * 8000 / ms > MAX_RATE)
        return UNKNOWN;
    return (int64_t)((bytes * 8000 + ms / 2) / ms);
}

void compute_rates(const struct counters *prev, const struct counters *cur, struct record *r)
{
    uint64_t ms = cur->at_ms - prev->at_ms;

    r->cpu = UNKNOWN;
    r->rx = r->tx = UNKNOWN;
    memcpy(r->ifname, cur->ifname, sizeof r->ifname);
    if (cur->at_ms < prev->at_ms || ms < 1000)
        return;
    if (prev->cpu_ok && cur->cpu_ok && cur->cpu_total > prev->cpu_total && cur->cpu_idle >= prev->cpu_idle) {
        uint64_t total = cur->cpu_total - prev->cpu_total, idle = cur->cpu_idle - prev->cpu_idle;
        if (idle <= total && total <= UINT64_MAX / 20000)
            r->cpu = (int)(((total - idle) * 10000 + total / 2) / total);
    }
    if (prev->net_ok && cur->net_ok && !strcmp(prev->ifname, cur->ifname)) {
        r->rx = rate(prev->rx, cur->rx, ms);
        r->tx = rate(prev->tx, cur->tx, ms);
    }
}
