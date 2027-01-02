#include "sample.h"

#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <string.h>
#include <sys/statvfs.h>
#include <sys/syscall.h>
#include <sys/times.h>
#include <time.h>
#include <unistd.h>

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

int read_memory(int *pct, int *estimated)
{
    enum { TOTAL, FREE, AVAILABLE, BUFFERS, CACHED, FIELDS };
    static const char *const names[FIELDS] = {"MemTotal:", "MemFree:", "MemAvailable:", "Buffers:", "Cached:"};
    uint64_t v[FIELDS], usable;
    int seen[FIELDS] = {0}, i;
    struct lines l;
    char *s;

    if (lines_open(&l, proc_root, "meminfo"))
        return -1;
    while ((s = lines_next(&l))) {
        for (i = 0; i < FIELDS; i++) {
            size_t n = strlen(names[i]);
            const char *p = s + n;
            if (!strncmp(s, names[i], n) && !number(&p, &v[i]))
                seen[i] = 1;
        }
    }
    close(l.fd);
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
        const char *dest = s + n + strspn(s + n, "\t ");
        if (n && n < 16 && !strncmp(dest, "00000000", 8)) {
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

static int stat_filesystem(const char *mount, struct statvfs *out)
{
    if (!statvfs(mount, out))
        return 0;
#if defined(__linux__) && defined(SYS_statfs)
    if (errno == ENOSYS) {
        /* Linux 2.4 没有 statfs64，退回旧的 32 位 statfs 系统调用。MIPS 的内核布局不同。 */
        struct {
#if defined(__mips__)
            long f_type, f_bsize, f_frsize, f_blocks, f_bfree, f_files, f_ffree, f_bavail;
            int f_fsid[2];
            long f_namelen, f_flags, f_spare[5];
#else
            long f_type, f_bsize, f_blocks, f_bfree, f_bavail, f_files, f_ffree;
            int f_fsid[2];
            long f_namelen, f_frsize, f_flags, f_spare[4];
#endif
        } old;
        memset(&old, 0, sizeof old);
        if (syscall(SYS_statfs, mount, &old) == 0) {
            memset(out, 0, sizeof *out);
            out->f_bsize = (unsigned long)old.f_bsize;
            out->f_frsize = (unsigned long)(old.f_frsize ? old.f_frsize : old.f_bsize);
            out->f_blocks = (fsblkcnt_t)(unsigned long)old.f_blocks;
            out->f_bfree = (fsblkcnt_t)(unsigned long)old.f_bfree;
            out->f_bavail = (fsblkcnt_t)(unsigned long)old.f_bavail;
            return 0;
        }
    }
#endif
    return -1;
}

void read_disk(const char *mount, struct record *r)
{
    struct statvfs s;
    uint64_t unit;

    r->disk_pct = UNKNOWN;
    r->disk_avail = UNKNOWN;
    r->disk_state = mount_state(mount);
    if (r->disk_state != DISK_OK && r->disk_state != DISK_READONLY)
        return;
    if (stat_filesystem(mount, &s) || !s.f_blocks) {
        r->disk_state = DISK_ERROR;
        return;
    }
    unit = s.f_frsize ? s.f_frsize : s.f_bsize;
    r->disk_pct = disk_percent(s.f_blocks, s.f_bfree, s.f_bavail);
    if (r->disk_pct != UNKNOWN && unit && s.f_bavail <= (uint64_t)INT64_MAX / unit)
        r->disk_avail = (int64_t)(s.f_bavail * unit);
}

uint64_t mono_ticks_ms(struct mono_ticks *m, unsigned long ticks, long hz)
{
    uint64_t rate = hz > 0 ? (uint64_t)hz : 100;

    if (m->primed)
        m->total += (uint64_t)(unsigned long)(ticks - m->last);
    m->last = ticks;
    m->primed = 1;
    /* 从 1000 ms 起步，保证非零，使调用方能用 at_ms == 0 表示尚未采样。 */
    return 1000 + (m->total / rate) * 1000 + (m->total % rate) * 1000 / rate;
}

uint64_t monotonic_ms_fallback(void)
{
    static struct mono_ticks state;
    struct tms unused;

    return mono_ticks_ms(&state, (unsigned long)times(&unused), sysconf(_SC_CLK_TCK));
}

uint64_t monotonic_ms(void)
{
    struct timespec t;

    if (!clock_gettime(CLOCK_MONOTONIC, &t))
        return (uint64_t)t.tv_sec * 1000 + (uint64_t)t.tv_nsec / 1000000;
    return monotonic_ms_fallback();
}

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

    if (after < before || bytes > UINT64_MAX / 8000)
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
