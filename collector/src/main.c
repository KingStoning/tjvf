/*
 * litemon-collector：旧固件只读采集器。
 *
 * 只读取固定的系统统计值，签名后单向提交到授权网关。没有命令执行、监听端口、
 * 代理、隧道或文件写入功能；运行期间不产生任何闪存写入。
 */
#include <errno.h>
#include <grp.h>
#include <signal.h>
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

/* 用最新读数覆盖记录。尚未送达的磁盘采样保留到网关确认为止。 */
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
    if (*s->cfg->disk_mount && now >= s->next_disk) {
        read_disk(s->cfg->disk_mount, r);
        r->disk_seq = ++s->disk_seq;
        r->disk_due = 1;
        s->next_disk = now + (uint64_t)s->cfg->disk_interval * 1000;
    }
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
#ifdef __FreeBSD__
    describe_system();
#endif
    /* 网络问题只提示。安装时可能还没有接线，不影响采样结果。 */
    if (gateway_resolve(c))
        fprintf(stderr, "提醒：无法解析网关域名 %s，请检查设备的 DNS 设置\n", c->gateway_host);
    else if (gateway_probe(c))
        fputs("提醒：无法连接网关，请检查网络、端口与防火墙\n", stderr);
    else
        fputs("可以连接网关\n", stderr);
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
        return "网关拒绝：存在相同编号的设备";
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

static void run(struct config *c)
{
    struct sampler s = {.cfg = c};
    struct record r = {0};
    uint64_t period = (uint64_t)c->interval * 1000, next_sample, due;
    uint32_t backoff = 0;
    int64_t offset = 0;
    int carrier = -1;

    random_bytes(&s.disk_seq, sizeof s.disk_seq);
    read_boot_id(r.boot);
    /* 同时上电的设备错开首次上报。 */
    next_sample = mono_ms() + random_below(c->interval < 30 ? c->interval * 1000 : 30000);
    due = 0;
    for (;;) {
        uint64_t now;

        sleep_until(!backoff || next_sample < due ? next_sample : due);
        now = mono_ms();
        if (now >= next_sample) {
            int up;
            sample(&s, &r);
            next_sample += period;
            if (next_sample <= now)
                next_sample = now + period;
            up = read_carrier(r.ifname);
            if (backoff && up == 1 && carrier != 1) {
                /* 本机网络刚恢复或网卡刚更名，不必等满退避时间。 */
                backoff = 0;
                due = now;
            }
            carrier = up;
            if (!backoff)
                due = now;
        }
        if (now >= due && r.at_ms) {
            int status;
            enum send_result rc = deliver(c, &r, &offset, &status);
            note(rc, status);
            if (rc == SEND_OK) {
                r.disk_due = 0;
                backoff = 0;
                due = UINT64_MAX;
            } else {
                backoff = backoff ? backoff * 2 : 15000;
                if (backoff > MAX_BACKOFF_MS)
                    backoff = MAX_BACKOFF_MS;
                /* 在退避上限内随机取 75% 到 100%。 */
                due = mono_ms() + backoff - random_below(backoff / 4);
            }
        }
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
