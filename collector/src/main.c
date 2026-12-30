/*
 * litemon-collector：旧固件只读采集器。
 *
 * 只读取固定的系统统计值，签名后单向提交到授权网关。没有命令执行、监听端口、
 * 代理、隧道或文件写入功能；运行期间不产生任何闪存写入。
 */
#include <errno.h>
#include <grp.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#ifdef __FreeBSD__
#include <sys/types.h>
#include <sys/resource.h>
#else
#include <sys/prctl.h>
#endif
#include <time.h>
#include <unistd.h>

#include "config.h"
#include "report.h"
#include "sample.h"

#ifndef VERSION
#define VERSION "dev"
#endif

/* PS5 的构建改用自己的位置，并另有一个只做自检的程序：加载器不能传递命令行选项。 */
#ifndef CONFIG_PATH
#define CONFIG_PATH "/etc/litemon.conf"
#endif
#ifndef SELF_TEST
#define SELF_TEST 0
#endif

#define MAX_BACKOFF_MS 300000u
#define STALE_MS 540000u  /* 网关不接受超过 10 分钟的记录 */
#define RESUME_MS 10000
#define SLICE_MS 5000u

static uint64_t mono_ms(void)
{
    struct timespec t;

    clock_gettime(CLOCK_MONOTONIC, &t);
    return (uint64_t)t.tv_sec * 1000 + (uint64_t)t.tv_nsec / 1000000;
}

static void sleep_until(uint64_t when)
{
    uint64_t now = mono_ms();
    struct timespec t;

    if (when <= now)
        return;
    t.tv_sec = (time_t)((when - now) / 1000);
    t.tv_nsec = (long)((when - now) % 1000) * 1000000;
    nanosleep(&t, NULL);
}

static uint32_t random_below(uint32_t limit)
{
    uint32_t v;

    random_bytes(&v, sizeof v);
    return limit ? v % limit : 0;
}

/* 以 root 启动时永久放弃特权。密钥此时已读入内存。 */
static int drop_privileges(unsigned uid)
{
    if (geteuid() == 0 && (setgroups(0, NULL) || setgid(uid) || setuid(uid) || !setuid(0)))
        return -1;
#ifdef PR_SET_NO_NEW_PRIVS
    prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); /* 3.5 以前的内核不支持，忽略 */
#endif
#ifdef __FreeBSD__
    setrlimit(RLIMIT_CORE, &(struct rlimit){0, 0}); /* 内存中有密钥，不产生转储 */
#else
    prctl(PR_SET_DUMPABLE, 0, 0, 0, 0);
#endif
    return 0;
}

struct sampler {
    const struct config *cfg;
    struct counters prev;
    int primed;
    uint64_t next_disk;
    uint32_t disk_seq;
};

/* 用最新读数覆盖记录。尚未送达的磁盘采样保留到网关确认为止，数据盘总量保留到下次采样。 */
static void sample(struct sampler *s, struct record *r)
{
    struct counters cur;
    uint64_t now = mono_ms();

    take_counters(&cur, s->cfg->interface, now);
    if (s->primed) {
        compute_rates(&s->prev, &cur, r);
    } else {
        r->cpu = UNKNOWN;
        r->rx = r->tx = UNKNOWN;
        memcpy(r->ifname, cur.ifname, sizeof r->ifname);
    }
    s->prev = cur;
    s->primed = 1;
    r->at_ms = now;
    if (read_memory(&r->mem, &r->mem_estimated))
        r->mem = UNKNOWN;
    if (read_uptime(&r->uptime))
        r->uptime = UNKNOWN;
    read_extra(&r->x);
    if (*s->cfg->disk_mount && now >= s->next_disk) {
        read_disk(s->cfg->disk_mount, r);
        r->disk_seq = ++s->disk_seq;
        r->disk_due = 1;
        s->next_disk = now + (uint64_t)s->cfg->disk_interval * 1000;
    }
}

/* ---- 自检：逐项写明结果，便于整段发给维护者 ---- */

static void line(const char *state, const char *fmt, ...) __attribute__((format(printf, 2, 3)));
static void line(const char *state, const char *fmt, ...)
{
    va_list ap;

    fprintf(stderr, "[%s] ", state);
    va_start(ap, fmt);
    vfprintf(stderr, fmt, ap);
    va_end(ap);
    fputc('\n', stderr);
}

/* 数值以 1/scale 为单位，为负表示未知。unit 紧跟在数值后。 */
static void reading(const char *name, int64_t v, int scale, const char *unit)
{
    if (v < 0)
        line("读不到", "%s：系统没有提供，面板显示 —，不影响其他项", name);
    else if (scale == 1)
        line("正常", "%s：%lld%s", name, (long long)v, unit);
    else
        line("正常", "%s：%lld.%0*lld%s", name, (long long)v / scale, scale == 100 ? 2 : 1, (long long)v % scale, unit);
}

static void capacity(const char *name, int64_t bytes)
{
    reading(name, bytes > 0 ? bytes / 1048576 : UNKNOWN, 1, " MiB");
}

static void checklist(const struct config *c, const struct record *r)
{
    char release[65], machine[65];

    read_system(release, machine);
    line("正常", "采集器 " VERSION "，系统 %s，机型 %s", *release ? release : "未知", *machine ? machine : "未知");
    reading("CPU 使用率", r->cpu, 100, "%");
    reading("内存使用率", r->mem, 100, r->mem_estimated ? "%（估算）" : "%");
    reading("运行时间", r->uptime, 1, " 秒");
    if (r->rx >= 0 || r->tx >= 0) {
        line("正常", "流量：网卡 %s，下行 %lld bit/s，上行 %lld bit/s", r->ifname, (long long)r->rx, (long long)r->tx);
    } else {
        line("需修改", "流量：%s%s。请把正在使用的网卡写入配置的 interface=", *r->ifname ? "读不到网卡 " : "没有找到默认路由所在的网卡", r->ifname);
        list_interfaces();
    }
    if (!*c->disk_mount) {
        line("未启用", "数据盘：配置中没有填写 disk_mount=，不采集磁盘");
    } else if (r->disk_state == DISK_MISSING) {
        line("需修改", "数据盘：%s 不是分区。请选一个写入配置的 disk_mount=", c->disk_mount);
        list_disks();
    } else if (r->disk_pct < 0) {
        line("读不到", "数据盘：%s 存在，但读不到容量", c->disk_mount);
    } else {
        line("正常", "数据盘：%s 已用 %d.%02d%%%s", c->disk_mount, r->disk_pct / 100, r->disk_pct % 100, r->disk_state == DISK_READONLY ? "，只读" : "");
    }
    reading("负载（1 分钟）", r->x.load[0], 100, "");
    if (r->x.swap < 0)
        line("未启用", "交换分区：没有启用或系统没有提供，面板显示 —");
    else
        reading("交换分区使用率", r->x.swap, 100, "%");
    reading("进程个数", r->x.procs, 1, "");
    reading("TCP 连接个数", r->x.tcp, 1, "");
    reading("UDP 连接个数", r->x.udp, 1, "");
    reading("温度", r->x.temp, 10, " °C");
    reading("CPU 核数", r->x.cores, 1, "");
    capacity("内存总量", r->x.mem_total);
    if (*c->disk_mount && r->disk_pct >= 0)
        capacity("数据盘总量", r->x.disk_total);
}

static int self_test(struct config *c)
{
    struct sampler s = {.cfg = c};
    struct record r = {0};
    char out[640];

    read_boot_id(r.boot);
    sample(&s, &r);
    sleep_until(mono_ms() + 5000);
    sample(&s, &r);
    if (report_encode(c, &r, r.at_ms, out, sizeof out) < 0)
        return 1;
    puts(out);
    fflush(stdout);
    checklist(c, &r);
    /* 网络问题只提示。安装时可能还没有接线，不影响采样结果。 */
    if (gateway_resolve(c))
        line("需修改", "网关：无法解析域名 %s，请检查设备的 DNS 设置，或在配置中加一行 dns=", c->gateway_host);
    else if (gateway_probe(c))
        line("需修改", "网关：无法连接网关，请检查 gateway= 的地址与端口、网络与防火墙");
    else
        line("正常", "网关：可以连接网关");
#ifdef __FreeBSD__
    describe_system();
#endif
    return 0;
}

static const char *describe(enum send_result rc, int status)
{
    if (rc == SEND_OK)
        return "网关已接受上报";
    if (status < 0)
        return "无法解析网关域名，请检查 DNS 设置";
    if (status == 401)
        return "网关未识别本机，请核对设备编号与密钥";
    if (status == 403)
        return "网关拒绝：设备已停用或来源网段未授权";
    if (status == 412)
        return "网关拒绝：另一台设备，或本机上另一份采集程序，正在使用相同编号";
    if (status == 429)
        return "网关暂时限制了上报次数，稍后重试";
    if (status >= 500)
        return "网关暂时不可用，稍后重试";
    if (rc == SEND_REJECTED)
        return "网关拒绝：字段无效";
    if (rc == SEND_RESYNC)
        return "时间校正未成功";
    return "无法连接网关或应答不可信";
}

/* 脱离启动它的程序：不随终端退出，也不占用继承来的文件，以免妨碍关机时卸载分区。 */
static void detach(void)
{
#ifndef __FreeBSD__
    int fd;
#endif

    signal(SIGHUP, SIG_IGN);
    setsid();
#ifndef __FreeBSD__ /* PS5 的运行库自己占用几个文件，不能替它关闭 */
    for (fd = 3; fd < 256; fd++)
        close(fd);
#endif
}

/* 只在结果变化时输出一行，避免持续写日志。 */
static void note(enum send_result rc, int status)
{
    static const char *last;
    const char *text = describe(rc, status);

    if (text != last)
        fprintf(stderr, "litemon-collector: %s\n", text);
    last = text;
}

/* 上报一次。连接失败后重新解析域名，服务器更换地址时可自动跟随。 */
static enum send_result deliver(struct config *c, const struct record *r, int64_t *offset, int *status)
{
    enum send_result rc;

    if (gateway_resolve(c)) {
        *status = -1;
        return SEND_FAILED;
    }
    rc = report_send(c, r, mono_ms(), offset, status);
    if (rc == SEND_RESYNC)
        rc = report_send(c, r, mono_ms(), offset, status);
    if (rc == SEND_FAILED && c->gateway_host[0])
        c->gateway_len = 0;
    return rc;
}

/* 循环的状态。时间均为单调时钟的毫秒数。 */
struct loop {
    struct sampler s;
    struct record r;
    uint64_t period, next_sample, due;
    uint32_t backoff;
    int64_t offset; /* 本机时钟与网关的差，秒 */
    int64_t lead;   /* 系统时间领先单调时钟的毫秒数，突然变大说明刚从休眠恢复或刚完成校时 */
    int carrier;
};

static int64_t clock_lead(void) { return (int64_t)time(NULL) * 1000 - (int64_t)mono_ms(); }

static void loop_start(struct loop *l, const struct config *c)
{
    memset(l, 0, sizeof *l);
    l->s.cfg = c;
    l->period = (uint64_t)c->interval * 1000;
    l->carrier = -1;
    l->lead = clock_lead();
    random_bytes(&l->s.disk_seq, sizeof l->s.disk_seq);
    random_hex(l->r.run, 8);
    read_boot_id(l->r.boot);
    /* 同时上电的设备错开首次上报。 */
    l->next_sample = mono_ms() + random_below(c->interval < 30 ? c->interval * 1000 : 30000);
}

static uint64_t loop_wake(const struct loop *l) { return !l->backoff || l->next_sample < l->due ? l->next_sample : l->due; }

/* 休眠期间单调时钟不走，系统时间照常前进。留出余量，不受秒级取整与小幅校时影响。 */
static int resumed(const struct loop *l) { return clock_lead() - l->lead > RESUME_MS; }

/* 到时间则采样，需要时上报一次。 */
static void loop_step(struct loop *l, struct config *c)
{
    uint64_t now = mono_ms();
    int awake = resumed(l);

    l->lead = clock_lead();
    if (awake) {
        /* 休眠前的读数已经过时，网络也可能刚恢复：立即重新采样并上报。 */
        l->next_sample = now;
        l->backoff = 0;
    }
    /* 上报间隔很长而网络长时间不通时，网关不接受太旧的记录，重试前重新采样。 */
    if (now >= l->next_sample || (now >= l->due && l->r.at_ms && now - l->r.at_ms > STALE_MS)) {
        int up;
        sample(&l->s, &l->r);
        if (now >= l->next_sample) {
            l->next_sample += l->period;
            if (l->next_sample <= now)
                l->next_sample = now + l->period;
        }
        up = read_carrier(l->r.ifname);
        if (l->backoff && up == 1 && l->carrier != 1) {
            /* 本机网络刚恢复或网卡刚更名，不必等满退避时间。 */
            l->backoff = 0;
            l->due = now;
        }
        l->carrier = up;
        if (!l->backoff)
            l->due = now;
    }
    if (now >= l->due && l->r.at_ms) {
        int status;
        enum send_result rc = deliver(c, &l->r, &l->offset, &status);
        note(rc, status);
        if (rc == SEND_OK) {
            l->r.disk_due = 0;
            l->backoff = 0;
            l->due = UINT64_MAX;
        } else {
            l->backoff = l->backoff ? l->backoff * 2 : 15000;
            if (l->backoff > MAX_BACKOFF_MS)
                l->backoff = MAX_BACKOFF_MS;
            /* 在退避上限内随机取 75% 到 100%。 */
            l->due = mono_ms() + l->backoff - random_below(l->backoff / 4);
        }
    }
}

static void run(struct config *c)
{
    struct loop l;

    loop_start(&l, c);
    for (;;) {
        uint64_t when = loop_wake(&l);
#ifdef __FreeBSD__
        /* PS5 会休眠。分段等待，唤醒后最多几秒就能发现。 */
        while (when > mono_ms() + SLICE_MS && !resumed(&l))
            sleep_until(mono_ms() + SLICE_MS);
        if (!resumed(&l))
#endif
            sleep_until(when);
        loop_step(&l, c);
    }
}

int main(int argc, char **argv)
{
    const char *path = CONFIG_PATH;
    struct config c;
    char err[160];
    int opt, test = SELF_TEST;

    while ((opt = getopt(argc, argv, "c:tVh")) != -1) {
        switch (opt) {
        case 'c':
            path = optarg;
            break;
        case 't':
            test = 1;
            break;
        case 'V':
            puts("litemon-collector " VERSION);
            return 0;
        default:
            fputs("用法: litemon-collector [-c 配置文件] [-t] [-V]\n"
                  "  -t  采样 5 秒并输出结果，再检查能否连接网关，不上报数据\n", stderr);
            return opt == 'h' ? 0 : 2;
        }
    }
    if (config_load(&c, path, err, sizeof err)) {
        fprintf(stderr, "litemon-collector: 配置无效：%s\n", err);
        return 2;
    }
#ifdef __FreeBSD__
    {
        char release[65], machine[65];
        int other = find_running(); /* 放弃特权之后看不到其他进程 */

        read_system(release, machine);
        if (other > 0)
            fprintf(stderr, "litemon-collector: 已有一份采集程序在运行（进程 %d）%s\n", other,
                    test ? "，自检不影响它" : "，本次不再启动。更换配置或版本时，请先完全重启主机再发送");
        if (other > 0 && !test)
            return 0;
    }
#endif
    if (drop_privileges(c.uid)) {
        fprintf(stderr, "litemon-collector: 无法放弃特权：%s\n", strerror(errno));
        return 1;
    }
    signal(SIGPIPE, SIG_IGN);
    if (test)
        return self_test(&c);
    detach();
    run(&c);
    return 0;
}
