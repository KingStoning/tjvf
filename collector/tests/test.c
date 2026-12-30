/* 单元测试。夹具取自 2.6.39 与 4.1.0 内核的 /proc 原文，异常情形在临时目录中构造。 */
#include <arpa/inet.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/statvfs.h>
#include <sys/syscall.h>
#include <sys/utsname.h>
#include <sys/vfs.h>
#include <time.h>
#include <unistd.h>

#include "config.h"
#include "dns.h"
#include "report.h"
#include "sample.h"
#include "sha256.h"

/* 引入主程序，以便测试把各项读数合成一条记录的过程。main 改名，不会被执行；时钟与上报结果由测试控制。 */
static uint64_t fake_ms = 1000000;
static int64_t fake_wall_ms; /* 系统时间与单调时钟的差 */
static int fake_clock(clockid_t id, struct timespec *t)
{
    (void)id;
    t->tv_sec = (time_t)(fake_ms / 1000);
    t->tv_nsec = (long)(fake_ms % 1000) * 1000000;
    return 0;
}
static time_t fake_time(time_t *out)
{
    (void)out;
    return (time_t)((int64_t)fake_ms + fake_wall_ms) / 1000;
}
static enum send_result next_result;
static int sends;
static struct record last_sent;
static enum send_result fake_send(const struct config *c, const struct record *r, uint64_t now_ms, int64_t *offset, int *status)
{
    (void)c;
    (void)now_ms;
    (void)offset;
    sends++;
    last_sent = *r;
    *status = next_result == SEND_OK ? 200 : 0;
    return next_result;
}
int litemon_main(int argc, char **argv);
#define main litemon_main
#define clock_gettime fake_clock
#define time fake_time
#define report_send fake_send
#include "main.c"
#undef report_send
#undef time
#undef clock_gettime
#undef main

static int failures, checks;

#define CHECK(cond)                                                     \
    do {                                                                \
        checks++;                                                       \
        if (!(cond)) {                                                  \
            failures++;                                                 \
            fprintf(stderr, "%s:%d: %s\n", __FILE__, __LINE__, #cond);  \
        }                                                               \
    } while (0)

static char dir[] = "/tmp/litemon-test-XXXXXX";

static void put_file(const char *name, const char *text)
{
    char path[256];
    char *slash;
    FILE *f;

    snprintf(path, sizeof path, "%s/%s", dir, name);
    for (slash = path + strlen(dir) + 1; (slash = strchr(slash, '/')); slash++) {
        *slash = 0;
        mkdir(path, 0700);
        *slash = '/';
    }
    f = fopen(path, "w");
    if (!f || fputs(text, f) < 0 || fclose(f)) {
        perror(path);
        exit(1);
    }
}

static void hex_of(const unsigned char *in, char *out)
{
    int i;

    for (i = 0; i < SHA256_LEN; i++)
        sprintf(out + 2 * i, "%02x", in[i]);
}

/* 代替 C 库的 statvfs，用来模拟满盘与超大容量。没有设置模拟值时读取真实的文件系统。 */
static const struct statvfs *fake_disk;

int statvfs(const char *path, struct statvfs *out)
{
    struct statfs real;
#ifdef SYS_statfs64
    long rc = fake_disk ? 0 : syscall(SYS_statfs64, path, sizeof real, &real);
#else
    long rc = fake_disk ? 0 : syscall(SYS_statfs, path, &real);
#endif

    if (rc)
        return -1;
    if (fake_disk) {
        *out = *fake_disk;
        return 0;
    }
    memset(out, 0, sizeof *out);
    out->f_bsize = (unsigned long)real.f_bsize;
    out->f_frsize = (unsigned long)real.f_frsize;
    out->f_blocks = real.f_blocks, out->f_bfree = real.f_bfree, out->f_bavail = real.f_bavail;
    return 0;
}

/* 相等检查，失败时给出实际值。 */
#define SAME(actual, wanted)                                                                                  \
    do {                                                                                                      \
        long long got_ = (long long)(actual), want_ = (long long)(wanted);                                    \
        checks++;                                                                                             \
        if (got_ != want_) {                                                                                  \
            failures++;                                                                                       \
            fprintf(stderr, "%s:%d: %s 实际 %lld，预期 %lld\n", __FILE__, __LINE__, #actual, got_, want_);   \
        }                                                                                                     \
    } while (0)

static void test_sha256(void)
{
    /* FIPS 180-4 与 RFC 4231 的标准向量。 */
    static const struct { const char *in, *want; } v[] = {
        {"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
        {"abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
        {"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq",
         "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1"},
    };
    unsigned char out[SHA256_LEN], key[131];
    char hex[65];
    struct sha256 s;
    struct hmac m;
    size_t i, j;

    for (i = 0; i < sizeof v / sizeof *v; i++) {
        sha256_init(&s);
        for (j = 0; v[i].in[j]; j++)
            sha256_update(&s, v[i].in + j, 1); /* 逐字节输入，覆盖分块边界 */
        sha256_final(&s, out);
        hex_of(out, hex);
        CHECK(!strcmp(hex, v[i].want));
    }
    sha256_init(&s);
    for (i = 0; i < 1000000 / 50; i++)
        sha256_update(&s, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 50);
    sha256_final(&s, out);
    hex_of(out, hex);
    CHECK(!strcmp(hex, "cdc76e5c9914fb9281a1c7e284d73e67f1809a48a497200e046d39ccc7112cd0"));

    hmac_init(&m, "Jefe", 4);
    hmac_update(&m, "what do ya want for nothing?", 28);
    hmac_final(&m, out);
    hex_of(out, hex);
    CHECK(!strcmp(hex, "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"));

    memset(key, 0xaa, sizeof key); /* 长于分组的密钥先做摘要 */
    hmac_init(&m, key, sizeof key);
    hmac_update(&m, "Test Using Larger Than Block-Size Key - Hash Key First", 54);
    hmac_final(&m, out);
    hex_of(out, hex);
    CHECK(!strcmp(hex, "60e431591ee0b67f0d8a26aacbf5b77f8e0bc6213728c5140546040f0ee37f54"));
    CHECK(equal_ct("abc", "abc", 3) && !equal_ct("abc", "abd", 3));
}

static void test_fixtures(void)
{
    uint64_t total, idle, rx, tx;
    int pct, est;
    int64_t up;
    char name[16], boot[33];

    proc_root = "../../tests/fixtures/proc/2.6.39";
    CHECK(!read_cpu(&total, &idle) && idle > 0 && total > idle);
    CHECK(!read_memory(&pct, &est) && est == 1 && pct > 0 && pct < 2000);
    CHECK(!read_interface("eth0", &rx, &tx));
    CHECK(read_interface("eth", &rx, &tx) && read_interface("eth1", &rx, &tx));
    CHECK(!read_default_route(name) && !strcmp(name, "eth0"));
    CHECK(!read_uptime(&up) && up > 0 && up < 60);
    CHECK(!read_boot_id(boot) && strlen(boot) == 32);
    CHECK(mount_state("/data") == DISK_OK && mount_state("/dat") == DISK_MISSING && mount_state("/") == DISK_OK);

    proc_root = "../../tests/fixtures/proc/4.1.0";
    CHECK(!read_memory(&pct, &est) && est == 0 && pct > 0 && pct < 3000);
    CHECK(!read_cpu(&total, &idle) && !read_interface("eth0", &rx, &tx) && !read_uptime(&up));
}

static void test_cpu(void)
{
    struct counters a = {0}, b = {0};
    struct record r;
    uint64_t total, idle;

    proc_root = dir;
    /* guest 与 guest_nice 已包含在 user、nice 中，不能重复累加。 */
    put_file("stat", "cpu  1000 200 300 5000 500 10 20 30 400 100\ncpu0 1 2 3 4\n");
    CHECK(!read_cpu(&total, &idle) && total == 7060 && idle == 5500);
    put_file("stat", "cpu  1 2 3 4\n");
    CHECK(!read_cpu(&total, &idle) && total == 10 && idle == 4);
    put_file("stat", "cpu  1 2 3\n");
    CHECK(read_cpu(&total, &idle));
    put_file("stat", "");
    CHECK(read_cpu(&total, &idle));
    put_file("stat", "cpu  99999999999999999999999 1 1 1\n");
    CHECK(read_cpu(&total, &idle));

    a.at_ms = 1000, a.cpu_ok = 1, a.cpu_total = 1000, a.cpu_idle = 900;
    b.at_ms = 61000, b.cpu_ok = 1, b.cpu_total = 7000, b.cpu_idle = 6228;
    compute_rates(&a, &b, &r);
    CHECK(r.cpu == 1120); /* 6000 中空闲 5328，使用率 11.20% */
    b.cpu_idle = 899;     /* 空闲倒退 */
    compute_rates(&a, &b, &r);
    CHECK(r.cpu == UNKNOWN);
    b.cpu_total = 1000, b.cpu_idle = 900; /* 没有变化 */
    compute_rates(&a, &b, &r);
    CHECK(r.cpu == UNKNOWN);
    b.cpu_total = 10, b.cpu_idle = 5; /* 重启 */
    compute_rates(&a, &b, &r);
    CHECK(r.cpu == UNKNOWN);
    b.cpu_total = 1100, b.cpu_idle = 900; /* 满载 */
    compute_rates(&a, &b, &r);
    CHECK(r.cpu == 10000);
}

static void test_memory(void)
{
    int pct, est;

    proc_root = dir;
    put_file("meminfo", "MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 50 kB\nCached: 282 kB\nSwapCached: 900 kB\n");
    CHECK(!read_memory(&pct, &est) && est == 1 && pct == 5680);
    put_file("meminfo", "MemTotal: 1000 kB\nMemFree: 600 kB\nBuffers: 300 kB\nCached: 300 kB\n");
    CHECK(!read_memory(&pct, &est) && pct == 0); /* 合计超过总量时取总量 */
    put_file("meminfo", "MemTotal: 1000 kB\nMemFree: 1 kB\nMemAvailable: 250 kB\nBuffers: 1 kB\nCached: 1 kB\n");
    CHECK(!read_memory(&pct, &est) && est == 0 && pct == 7500);
    put_file("meminfo", "MemTotal: 1000 kB\nMemFree: 1 kB\n");
    CHECK(read_memory(&pct, &est)); /* 字段不足时不猜测 */
    put_file("meminfo", "MemTotal: 0 kB\nMemAvailable: 0 kB\n");
    CHECK(read_memory(&pct, &est));
}

static void test_network(void)
{
    struct counters a = {0}, b = {0};
    struct record r;
    uint64_t rx, tx;
    char name[16] = "", big[2048];

    proc_root = dir;
    put_file("net/dev", "Inter-|   Receive\n face |bytes\n"
                        "    lo:    1    0    0    0    0     0          0         0     2    0    0    0    0     0       0          0\n"
                        "  eth0:4294967295 7 0 0 0 0 0 0 123 4 0 0 0 0 0 0\n"
                        " eth01: 5 0 0 0 0 0 0 0 6 0 0 0 0 0 0 0\n");
    CHECK(!read_interface("eth0", &rx, &tx) && rx == 4294967295u && tx == 123);
    CHECK(!read_interface("eth01", &rx, &tx) && rx == 5 && tx == 6);
    CHECK(read_interface("wan0", &rx, &tx) && read_interface("", &rx, &tx));

    put_file("net/route", "Iface\tDestination\tGateway\nbr0\t0002000A\t00000000\n");
    CHECK(read_default_route(name));
    put_file("net/route", "Iface\tDestination\tGateway\neth0\t0002000A\t0\nbr0\t00000000\t0202000A\n");
    CHECK(!read_default_route(name) && !strcmp(name, "br0"));
    /* OpenVPN 用 0.0.0.0/1 与 128.0.0.0/1 覆盖默认路由，前者的目标也是全 0。 */
    put_file("net/route", "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"
                          "tun0\t00000000\t0100080A\t0003\t0\t0\t0\t00000080\t0\t0\t0\n"
                          "eth0\t00000000\t0102000A\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"
                          "tun0\t00000080\t0100080A\t0003\t0\t0\t0\t00000080\t0\t0\t0\n");
    CHECK(!read_default_route(name) && !strcmp(name, "eth0"));

    a.at_ms = 0, a.net_ok = 1, a.rx = 1000, a.tx = 1000, strcpy(a.ifname, "eth0");
    b = a, b.at_ms = 60000, b.rx = 1000 + 618000, b.tx = 1000 + 72000;
    compute_rates(&a, &b, &r);
    CHECK(r.rx == 82400 && r.tx == 9600);
    b.at_ms = 30000; /* 按实际经过的时间计算 */
    compute_rates(&a, &b, &r);
    CHECK(r.rx == 164800);
    a.rx = 4294967000u, b.rx = 500; /* 32 位回绕：丢弃该方向，不产生峰值 */
    compute_rates(&a, &b, &r);
    CHECK(r.rx == UNKNOWN && r.tx == 19200);
    b.rx = a.rx + 60000ull * 1000 * 1000 * 1000; /* 驱动重置造成的荒谬增量，超过网关接受的上限 */
    compute_rates(&a, &b, &r);
    CHECK(r.rx == UNKNOWN && r.tx == 19200);
    strcpy(b.ifname, "eth1"); /* 网卡更名 */
    compute_rates(&a, &b, &r);
    CHECK(r.rx == UNKNOWN && r.tx == UNKNOWN);
    strcpy(b.ifname, "eth0"), b.net_ok = 0;
    compute_rates(&a, &b, &r);
    CHECK(r.rx == UNKNOWN);
    b.net_ok = 1, b.at_ms = 500; /* 间隔过短 */
    compute_rates(&a, &b, &r);
    CHECK(r.tx == UNKNOWN);

    sys_root = dir;
    put_file("class/net/eth0/carrier", "1\n");
    CHECK(read_carrier("eth0") == 1);
    put_file("class/net/eth0/carrier", "0\n");
    CHECK(read_carrier("eth0") == 0 && read_carrier("none") == -1);

    /* 超长行不会越界，也不影响后续行。 */
    memset(big, 'x', sizeof big - 1), big[sizeof big - 1] = 0;
    strcpy(big + 1200, "\n  eth9: 8 0 0 0 0 0 0 0 9 0 0 0 0 0 0 0\n");
    put_file("net/dev", big);
    CHECK(!read_interface("eth9", &rx, &tx) && rx == 8 && tx == 9);
}

static void test_disk(void)
{
    struct record r;

    CHECK(disk_percent(1000, 580, 579) == 4204);
    CHECK(disk_percent(1000, 50, 0) == 10000); /* 仅剩保留块，普通用户已不可写 */
    CHECK(disk_percent(1000, 1000, 1000) == 0);
    CHECK(disk_percent(0, 0, 0) == UNKNOWN && disk_percent(10, 11, 0) == UNKNOWN && disk_percent(10, 5, 6) == UNKNOWN);
    CHECK(disk_percent(UINT64_MAX / 2, UINT64_MAX / 4, UINT64_MAX / 4) / 10 == 500);

    proc_root = dir;
    put_file("mounts", "rootfs / rootfs rw 0 0\n/dev/root / jffs2 ro,relatime 0 0\n"
                       "/dev/mtdblock5 /data ubifs rw,errors=remount-ro 0 0\n"
                       "/dev/sda1 /my\\040disk ext3 ro 0 0\n/dev/sdb1 /mnt/root vfat rw,uid=0 0 0\n");
    CHECK(mount_state("/") == DISK_READONLY); /* 以最后一次挂载为准 */
    CHECK(mount_state("/data") == DISK_OK);   /* errors=remount-ro 不是只读 */
    CHECK(mount_state("/my disk") == DISK_READONLY);
    CHECK(mount_state("/mnt") == DISK_MISSING && mount_state("/data/x") == DISK_MISSING);

    memset(&r, 0, sizeof r);
    read_disk("/not-mounted", &r);
    CHECK(r.disk_state == DISK_MISSING && r.disk_pct == UNKNOWN && r.disk_avail == UNKNOWN);
    read_disk("/data", &r); /* 挂载表中有但无法读取 */
    CHECK(r.disk_state == DISK_ERROR && r.disk_pct == UNKNOWN);
    put_file("mounts", "x / ext4 rw 0 0\n");
    read_disk("/", &r);
    CHECK(r.disk_state == DISK_OK && r.disk_pct >= 0 && r.disk_pct <= 10000 && r.disk_avail >= 0);
}

#define KEY "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
#define BASE "device_id=old-01\nkey=" KEY "\ngateway=192.168.10.2:8460\n"

static int parse(struct config *c, const char *text)
{
    char buf[1024], err[160] = "";
    int rc;

    snprintf(buf, sizeof buf, "%s", text);
    rc = config_parse(c, buf, err, sizeof err);
    CHECK(rc == 0 || err[0]);
    CHECK(!strstr(err, "0011")); /* 错误信息不含密钥 */
    return rc;
}

static void test_config(void)
{
    static const char *const bad[] = {
        "", "device_id=old-01\n", BASE "x=1\n", BASE "novalue\n", BASE "interval=9\n", BASE "interval=1e3\n", BASE "interval=-1\n",
        BASE "disk_mount=data\n", BASE "disk_mount=/data/\n", BASE "disk_mount=/a\"b\n", BASE "interface=../x\n",
        BASE "interface=abcdefghijklmnopq\n", BASE "uid=0\n", BASE "disk_interval=1\n", BASE "device_id=a b\n", BASE "device_id=-a\n",
        BASE "key=00\n", BASE "gateway=192.168.1.1:0\n", BASE "gateway=gateway.example\n",
        BASE "gateway=203.0.113.10\n", BASE "gateway=172.32.0.1\n", BASE "gateway=[2001:db8::1]:8460\n", BASE "gateway=0.0.0.0\n",
        BASE "gateway=gateway.example\nallow_public=no\n", BASE "allow_public=1\n", BASE "dns=dns.example.com\n", BASE "allow_public=yes\ngateway=203.0.113.300\n",
        BASE "allow_public=yes\ngateway=nodots\n", BASE "allow_public=yes\ngateway=a..example.com\n", BASE "allow_public=yes\ngateway=a_b.example.com\n",
        BASE "allow_public=yes\ngateway=x.example.com:0\n", BASE "allow_public=yes\ngateway=[x.example.com]\n", BASE "allow_public=yes\ngateway=x.example.com/a\n",
        "device_id=old-01\nkey=0000000000000000000000000000000000000000000000000000000000000000\ngateway=10.0.0.1\n",
    };
    struct config c;
    size_t i;

    CHECK(!parse(&c, "# 注释\r\n\r\n device_id = old-01 \r\nkey=" KEY "\ngateway=10.1.2.3\ninterval=120\ndisk_mount=/mnt/data\ninterface=br-lan.1"));
    CHECK(!strcmp(c.device_id, "old-01") && c.key[1] == 0x11 && c.interval == 120 && c.disk_interval == 300 && c.uid == 65534);
    CHECK(!strcmp(c.disk_mount, "/mnt/data") && !strcmp(c.interface, "br-lan.1"));
    CHECK(((struct sockaddr_in *)&c.gateway)->sin_port == htons(8460));
    CHECK(!parse(&c, BASE "gateway=[fd00::1]:9000\n") && c.gateway.ss_family == AF_INET6);
    CHECK(((struct sockaddr_in6 *)&c.gateway)->sin6_port == htons(9000));
    CHECK(!parse(&c, BASE "gateway=fd00::2\n") && !parse(&c, BASE "gateway=172.31.255.1\n") && !parse(&c, BASE "disk_mount=/\n"));
    /* 公网地址与域名须明确允许，两行的先后顺序不限。 */
    CHECK(!parse(&c, BASE "gateway=monitor.example.com:9460\nallow_public=yes\n"));
    CHECK(!strcmp(c.gateway_host, "monitor.example.com") && c.gateway_port == 9460 && !c.gateway_len);
    CHECK(!parse(&c, BASE "allow_public=yes\ngateway=203.0.113.10\n") && c.gateway_len && !c.gateway_host[0]);
    CHECK(!gateway_resolve(&c) && ((struct sockaddr_in *)&c.gateway)->sin_port == htons(8460));
    CHECK(!parse(&c, BASE "allow_public=yes\ngateway=x.example.com\ngateway=10.0.0.1\n") && !c.gateway_host[0]);
    CHECK(!parse(&c, "\xef\xbb\xbf" BASE) && !strcmp(c.device_id, "old-01")); /* 记事本保存的文件 */
    for (i = 0; i < sizeof bad / sizeof *bad; i++) {
        checks++;
        if (!parse(&c, bad[i])) {
            failures++;
            fprintf(stderr, "错误配置被接受：%s\n", bad[i]);
        }
    }
}

/* ---- 指标解析回归：从模拟的 /proc 文本到一条完整记录 ---- */

#define STAT "cpu  1000 0 500 8000 500 0 0 0\n"
#define MEMINFO "MemTotal: 1000 kB\nMemFree: 100 kB\nMemAvailable: 250 kB\nBuffers: 50 kB\nCached: 282 kB\n"
#define NETDEV(name, rx, tx) "Inter-|   Receive\n face |bytes\n" name ": " rx " 1 0 0 0 0 0 0 " tx " 1 0 0 0 0 0 0\n"
#define ROUTE(name) "Iface\tDestination\tGateway\n" name "\t00000000\t0202000A\n"

static void healthy(void)
{
    put_file("stat", STAT);
    put_file("meminfo", MEMINFO);
    put_file("net/route", ROUTE("eth0"));
    put_file("net/dev", NETDEV("eth0", "5000000000000", "7000000000000"));
    put_file("uptime", "86400.25 1.00\n");
    put_file("mounts", "/dev/mtd1 / jffs2 rw 0 0\n/dev/mtd5 /data ubifs rw 0 0\n");
}

/* 间隔 10 秒采样两次。second 在两次之间改写文件。 */
static void sample_twice(struct record *r, const struct config *c, void (*second)(void))
{
    struct sampler s = {.cfg = c};

    memset(r, 0, sizeof *r);
    healthy();
    sample(&s, r);
    fake_ms += 10000;
    second();
    sample(&s, r);
}

static void nothing_changes(void) {}
static void normal_traffic(void)
{
    put_file("stat", "cpu  1300 0 600 8500 600 0 0 0\n");
    put_file("net/dev", NETDEV("eth0", "5000000125000", "7000000012500"));
}
static void counters_drop(void) { put_file("net/dev", NETDEV("eth0", "120", "7000000012500")); }
static void interface_renamed(void)
{
    put_file("net/route", ROUTE("wan0"));
    put_file("net/dev", NETDEV("wan0", "9000000000000", "9000000000000"));
}
static void interface_gone(void) { put_file("net/dev", NETDEV("wan0", "9000000000000", "9000000000000")); }
static void stat_empty(void) { normal_traffic(), put_file("stat", ""); }
static void stat_short(void) { normal_traffic(), put_file("stat", "cpu  1300 0 600\n"); }
static void stat_garbage(void) { normal_traffic(), put_file("stat", "cpu  many 0 600 8500 600\n"); }
static void meminfo_empty(void) { normal_traffic(), put_file("meminfo", ""); }
static void meminfo_short(void) { normal_traffic(), put_file("meminfo", "MemTotal: 1000 kB\nMemFree: 100 kB\nCached: 282 kB\n"); }
static void meminfo_garbage(void) { normal_traffic(), put_file("meminfo", "MemTotal: lots kB\nMemAvailable: 250 kB\n"); }
static void netdev_empty(void) { normal_traffic(), put_file("net/dev", ""); }
static void netdev_short(void) { normal_traffic(), put_file("net/dev", "eth0: 5000000125000 1 0\n"); }
static void netdev_garbage(void) { normal_traffic(), put_file("net/dev", NETDEV("eth0", "-", "7000000012500")); }
static void uptime_garbage(void) { normal_traffic(), put_file("uptime", "?\n"); }

static void test_records(void)
{
    static const struct statvfs fine = {.f_frsize = 4096, .f_blocks = 1000, .f_bfree = 580, .f_bavail = 579};
    static const struct statvfs full = {.f_frsize = 4096, .f_blocks = 1000, .f_bfree = 50, .f_bavail = 0};
    /* 8 TiB，普通用户可用 3 TiB，块数本身超过 32 位能表示的字节数。 */
    static const struct statvfs large = {.f_frsize = 4096, .f_blocks = 2147483648u, .f_bfree = 1073741824u, .f_bavail = 805306368u};
    static const struct {
        void (*second)(void);
        const char *what;
        int cpu, mem;
        int64_t rx, uptime;
    } broken[] = {
        {stat_empty, "stat 为空", UNKNOWN, 7500, 100000, 86400},
        {stat_short, "stat 缺列", UNKNOWN, 7500, 100000, 86400},
        {stat_garbage, "stat 数值无效", UNKNOWN, 7500, 100000, 86400},
        {meminfo_empty, "meminfo 为空", 4000, UNKNOWN, 100000, 86400},
        {meminfo_short, "meminfo 缺必要字段", 4000, UNKNOWN, 100000, 86400},
        {meminfo_garbage, "meminfo 数值无效", 4000, UNKNOWN, 100000, 86400},
        {netdev_empty, "net/dev 为空", 4000, 7500, UNKNOWN, 86400},
        {netdev_short, "net/dev 缺列", 4000, 7500, UNKNOWN, 86400},
        {netdev_garbage, "net/dev 数值无效", 4000, 7500, UNKNOWN, 86400},
        {uptime_garbage, "uptime 数值无效", 4000, 7500, 100000, UNKNOWN},
    };
    struct config c;
    struct sampler first = {.cfg = &c};
    struct record r;
    char out[640];
    size_t i;

    proc_root = dir;
    CHECK(!parse(&c, BASE "disk_mount=/data\n"));
    fake_disk = &fine;

    /* 正常的两次采样。10 秒增加 125000 字节即 12500 字节/秒，本项目的单位是 bit/s，应为 100000。 */
    sample_twice(&r, &c, normal_traffic);
    SAME(r.cpu, 4000); /* 总时钟增加 1000，空闲与 iowait 增加 600 */
    SAME(r.mem, 7500);
    SAME(r.mem_estimated, 0);
    SAME(r.rx, 100000);
    SAME(r.tx, 10000);
    SAME(r.uptime, 86400);
    SAME(r.disk_state, DISK_OK);
    SAME(r.disk_pct, 4204);
    SAME(r.disk_avail, 579 * 4096);

    /* 第一次读到的累计值不是速度。 */
    healthy();
    memset(&r, 0, sizeof r);
    sample(&first, &r);
    SAME(r.cpu, UNKNOWN);
    SAME(r.rx, UNKNOWN);
    SAME(r.tx, UNKNOWN);
    SAME(r.mem, 7500);
    CHECK(report_encode(&c, &r, r.at_ms, out, sizeof out) > 0 && strstr(out, "\"cpu\":null") && strstr(out, "\"rx\":null,\"tx\":null"));

    /* 两次总计数相同：CPU 为未知，不除以零，也不输出 nan 或 inf。网卡没有流量则是确定的 0。 */
    sample_twice(&r, &c, nothing_changes);
    SAME(r.cpu, UNKNOWN);
    SAME(r.rx, 0);
    SAME(r.tx, 0);
    CHECK(report_encode(&c, &r, r.at_ms, out, sizeof out) > 0 && strstr(out, "\"cpu\":null") && strstr(out, "\"rx\":0,\"tx\":0"));
    CHECK(!strstr(out, "nan") && !strstr(out, "inf"));

    /* 缺 MemAvailable 时按空闲、缓冲与缓存合计估算，并标明是估算。 */
    healthy();
    put_file("meminfo", "MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 50 kB\nCached: 282 kB\n");
    sample(&first, &r);
    SAME(r.mem, 5680);
    SAME(r.mem_estimated, 1);

    /* 计数减少时只丢弃该方向；更名或消失时两个方向都未知。都不产生峰值。 */
    sample_twice(&r, &c, counters_drop);
    SAME(r.rx, UNKNOWN);
    SAME(r.tx, 10000);
    sample_twice(&r, &c, interface_renamed);
    SAME(r.rx, UNKNOWN);
    SAME(r.tx, UNKNOWN);
    CHECK(!strcmp(r.ifname, "wan0"));
    sample_twice(&r, &c, interface_gone);
    SAME(r.rx, UNKNOWN);
    SAME(r.tx, UNKNOWN);

    /* 缺失、只读、写满分别记录。缺失不等于占用为零。 */
    healthy();
    put_file("mounts", "/dev/mtd1 / jffs2 rw 0 0\n");
    read_disk("/data", &r);
    SAME(r.disk_state, DISK_MISSING);
    SAME(r.disk_pct, UNKNOWN);
    SAME(r.disk_avail, UNKNOWN);
    r.disk_due = 1;
    CHECK(report_encode(&c, &r, r.at_ms, out, sizeof out) > 0 && strstr(out, "\"state\":2,\"pct\":null,\"avail\":null"));
    put_file("mounts", "/dev/mtd5 /data ubifs ro 0 0\n");
    read_disk("/data", &r);
    SAME(r.disk_state, DISK_READONLY);
    SAME(r.disk_pct, 4204);
    put_file("mounts", "/dev/mtd5 /data ubifs rw 0 0\n");
    fake_disk = &full;
    read_disk("/data", &r);
    SAME(r.disk_state, DISK_OK);
    SAME(r.disk_pct, 10000);
    SAME(r.disk_avail, 0);
    fake_disk = NULL; /* 挂载表中有，但读取失败 */
    put_file("mounts", "/dev/mtd5 /litemon-none ubifs rw 0 0\n");
    read_disk("/litemon-none", &r);
    SAME(r.disk_state, DISK_ERROR);
    SAME(r.disk_pct, UNKNOWN);

    /* 大于 4 GiB 的容量不截断为 32 位。流量累计值也大于 4 GiB，见上面的 5000000000000。 */
    put_file("mounts", "/dev/mtd5 /data ubifs rw 0 0\n");
    fake_disk = &large;
    read_disk("/data", &r);
    SAME(r.disk_avail, 3298534883328);
    SAME(r.disk_pct, 5714);
    CHECK(report_encode(&c, &r, r.at_ms, out, sizeof out) > 0 && strstr(out, "\"avail\":3298534883328"));
    fake_disk = &fine;

    /* 单项异常不影响其他有效指标。 */
    for (i = 0; i < sizeof broken / sizeof *broken; i++) {
        int before = failures;
        sample_twice(&r, &c, broken[i].second);
        SAME(r.cpu, broken[i].cpu);
        SAME(r.mem, broken[i].mem);
        SAME(r.rx, broken[i].rx);
        SAME(r.uptime, broken[i].uptime);
        SAME(r.disk_pct, 4204);
        if (failures != before)
            fprintf(stderr, "  以上出现在：%s\n", broken[i].what);
    }
}

static void test_extra(void)
{
    struct extra x;
    struct record r = {.run = "0011223344556677"};
    char out[384], path[64];
    int i;

    proc_root = sys_root = dir;
    memset(&x, 0, sizeof x);
    read_extra(&x); /* 前面的测试留下了 stat 与 meminfo，其余文件都不存在 */
    CHECK(x.load[0] == UNKNOWN && x.load[2] == UNKNOWN && x.swap == UNKNOWN && x.tcp == UNKNOWN && x.udp == UNKNOWN && x.temp == UNKNOWN);
    CHECK(x.procs == UNKNOWN); /* 没有 1 号进程：系统隐藏了其他用户的进程 */

    put_file("loadavg", "0.20 1.05 12.34 1/80 11206\n");
    put_file("stat", "cpu  1 2 3 4\ncpu0 1 2 3 4\ncpu1 1 2 3 4\nintr 5\ncpufoo\n");
    put_file("meminfo", "MemTotal: 2048 kB\nMemFree: 1 kB\nSwapCached: 9 kB\nSwapTotal: 1000 kB\nSwapFree: 750 kB\n");
    put_file("net/sockstat", "sockets: used 200\nTCP: inuse 5 orphan 0 tw 9 alloc 7 mem 1\nUDP: inuse 3 mem 1\nUDPLITE: inuse 8\n");
    put_file("1/stat", "");
    put_file("27/stat", "");
    put_file("4096/stat", "");
    put_file("7up/stat", "");
    read_extra(&x);
    SAME(x.load[0], 20);
    SAME(x.load[1], 105);
    SAME(x.load[2], 1234);
    SAME(x.cores, 2);
    SAME(x.mem_total, 2097152);
    SAME(x.swap, 2500);
    SAME(x.tcp, 5);
    SAME(x.udp, 3);
    SAME(x.procs, 3);
    put_file("net/sockstat6", "TCP6: inuse 2\nUDP6: inuse 1\nUDPLITE6: inuse 0\n");
    put_file("meminfo", "MemTotal: 2048 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n"); /* 没有启用交换分区不等于使用率为 0 */
    put_file("loadavg", "0.20 garbage\n");
    read_extra(&x);
    SAME(x.tcp, 7);
    SAME(x.udp, 4);
    SAME(x.swap, UNKNOWN);
    SAME(x.load[0], 20);
    SAME(x.load[1], UNKNOWN);
    for (i = 1000; i < 1300; i++) { /* 目录项超过一次读取的大小 */
        snprintf(path, sizeof path, "%d/x", i);
        put_file(path, "");
    }
    read_extra(&x);
    SAME(x.procs, 303);

    /* 没有温控区时用处理器的硬件监控，旧内核的文件在 device 目录下；不采用主板芯片的假读数。 */
    put_file("class/hwmon/hwmon0/name", "nct6775\n");
    put_file("class/hwmon/hwmon0/temp1_input", "127500\n");
    put_file("class/hwmon/hwmon1/device/name", "coretemp\n");
    put_file("class/hwmon/hwmon1/device/temp2_input", "61000\n");
    put_file("class/hwmon/hwmon1/device/temp3_input", "58500\n");
    read_extra(&x);
    SAME(x.temp, 610);
    put_file("class/thermal/thermal_zone0/temp", "-274000\n");
    put_file("class/thermal/thermal_zone1/temp", "0\n");
    put_file("class/thermal/thermal_zone3/temp", "45678\n");
    put_file("class/thermal/thermal_zone4/temp", "40000\n");
    put_file("class/thermal/thermal_zone5/temp", "255000\n");
    read_extra(&x);
    SAME(x.temp, 456);

    r.x = x;
    r.x.disk_total = 8796093022208;
    CHECK(extra_encode(&r, out, sizeof out) == (int)strlen(out));
    CHECK(!strcmp(out, "run=0011223344556677 load1=0.20 temp=45.6 procs=303 tcp=7 udp=4 cores=2 mem=2097152 disk=8796093022208"));
    memset(&r.x, 0, sizeof r.x); /* 还没有读到的总量不写成 0 */
    r.x.load[0] = r.x.load[1] = r.x.load[2] = r.x.swap = r.x.temp = r.x.procs = r.x.tcp = r.x.udp = UNKNOWN;
    CHECK(extra_encode(&r, out, sizeof out) > 0 && !strcmp(out, "run=0011223344556677"));
    CHECK(extra_encode(&r, out, 10) == -1);
}

/* 推进到下一次唤醒，执行一步，返回经过的秒数。 */
static int64_t advance(struct loop *l, struct config *c)
{
    uint64_t from = fake_ms, when = loop_wake(l);

    fake_ms = when > fake_ms ? when : fake_ms;
    loop_step(l, c);
    return (int64_t)(fake_ms - from) / 1000;
}

static void test_loop(void)
{
    struct config c, slow;
    struct loop l, other;
    int i, before;
    uint32_t gap = 0;

    proc_root = sys_root = dir;
    healthy();
    CHECK(!parse(&c, BASE) && !parse(&slow, BASE "interval=3600\n"));
    put_file("class/net/eth0/carrier", "1\n");
    loop_start(&l, &c);
    loop_start(&other, &c);
    CHECK(strlen(l.r.run) == 16 && strcmp(l.r.run, other.r.run)); /* 每次运行都不同 */
    next_result = SEND_OK;
    sends = 0;
    CHECK(advance(&l, &c) <= 30 && sends == 1);
    CHECK(advance(&l, &c) == 60 && sends == 2 && last_sent.at_ms == fake_ms);

    /* 断网：退避逐步增加到 5 分钟，期间照常采样。 */
    next_result = SEND_FAILED;
    for (i = 0; i < 60; i++) {
        advance(&l, &c);
        gap = l.backoff > gap ? l.backoff : gap;
        CHECK(l.due - fake_ms <= MAX_BACKOFF_MS && fake_ms - l.r.at_ms <= 60000);
    }
    CHECK(gap == MAX_BACKOFF_MS);
    /* 网线重新接上：下一次采样时立即上报，不等退避结束。 */
    put_file("class/net/eth0/carrier", "0\n");
    while (l.carrier)
        advance(&l, &c);
    put_file("class/net/eth0/carrier", "1\n");
    next_result = SEND_OK;
    before = sends;
    for (i = 0; i < 3 && sends == before; i++)
        CHECK(advance(&l, &c) <= 60);
    CHECK(sends == before + 1 && l.backoff == 0);

    advance(&l, &c); /* 恢复可能发生在重试而不是采样的时刻，先对齐到下一次采样 */

    /* 系统时间后退或小幅校时不影响节奏。 */
    fake_wall_ms -= 86400000;
    CHECK(advance(&l, &c) == 60 && l.backoff == 0);
    fake_wall_ms += 5000;
    before = sends;
    loop_step(&l, &c);
    CHECK(sends == before);

    /* 休眠：单调时钟停止，系统时间前进。唤醒后立即重新采样上报，正在退避也不再等待。 */
    next_result = SEND_FAILED;
    advance(&l, &c);
    CHECK(l.backoff);
    fake_ms += 2000;
    fake_wall_ms += 90000;
    next_result = SEND_OK;
    before = sends;
    CHECK(resumed(&l));
    loop_step(&l, &c);
    CHECK(sends == before + 1 && last_sent.at_ms == fake_ms && !l.backoff && !resumed(&l));
    CHECK(advance(&l, &c) == 60);

    /* 间隔一小时且断网：重试时重新采样，记录不会旧到被网关拒绝。 */
    loop_start(&l, &slow);
    next_result = SEND_FAILED;
    for (i = 0; i < 40; i++) {
        before = sends;
        advance(&l, &slow);
        CHECK(sends == before || fake_ms - last_sent.at_ms <= STALE_MS);
    }
    next_result = SEND_OK;

    CHECK(strstr(describe(SEND_REJECTED, 412), "另一份") && strstr(describe(SEND_FAILED, 429), "限制") && strstr(describe(SEND_FAILED, 503), "不可用"));
}

static void test_dns(void)
{
    static const char text[] = "# nameserver 1.1.1.1\nsearch lan\n nameserver\t10.0.0.53 # 主\nnameserver bad\nnameservers 9.9.9.9\nnameserver fd00::53\r\n";
    static const unsigned char cname[] = {0xc0, 12, 0, 5, 0, 1, 0, 0, 0, 9, 0, 4, 1, 'b', 0xc0, 14};
    static const unsigned char a[] = {0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 9, 0, 4, 203, 0, 113, 7};
    unsigned char q[DNS_QUERY_MAX], r[512], copy[512];
    struct sockaddr_storage to;
    socklen_t to_len;
    struct in_addr addr;
    char longest[160];
    int n = dns_encode("Mon.example.com", 0x1234, q);
    size_t len, i;
    unsigned round;

    CHECK(n == 33 && !memcmp(q, "\x12\x34\1\0\0\1", 6) && !memcmp(q + 12, "\3Mon\7example\3com\0\0\1\0\1", 21));
    CHECK(dns_encode("", 1, r) == -1 && dns_encode("a..b", 1, r) == -1 && dns_encode("a.", 1, r) == -1);
    memset(longest, 'a', sizeof longest);
    longest[63] = longest[127] = '.', longest[159] = 0;
    CHECK(dns_encode(longest, 1, r) == -1);
    longest[127] = 0;
    CHECK(dns_encode(longest, 1, r) == 12 + 128 + 1 + 4);
    longest[63] = 'a';
    CHECK(dns_encode(longest, 1, r) == -1);

    CHECK(!dns_server(text, 0, &to, &to_len) && ((struct sockaddr_in *)&to)->sin_addr.s_addr == htonl(0x0a000035));
    CHECK(!dns_server(text, 1, &to, &to_len) && to.ss_family == AF_INET6 && ((struct sockaddr_in6 *)&to)->sin6_port == htons(53));
    CHECK(dns_server(text, 2, &to, &to_len) == -1 && dns_server("", 0, &to, &to_len) == -1);

    /* 应答：别名在前，地址在后。 */
    len = (size_t)n;
    memcpy(r, q, len);
    r[2] = 0x81, r[3] = 0x80, r[7] = 2, r[13] = 'm';
    memcpy(r + len, cname, sizeof cname), len += sizeof cname;
    memcpy(r + len, a, sizeof a), len += sizeof a;
    CHECK(!dns_parse(r, len, q, (size_t)n, &addr) && addr.s_addr == htonl(0xcb007107));
    for (i = 0; i < len; i++) /* 任何截断都不能得到地址 */
        CHECK(dns_parse(r, i, q, (size_t)n, &addr) == -1);
    r[1] ^= 1;
    CHECK(dns_parse(r, len, q, (size_t)n, &addr) == -1); /* 编号不符 */
    r[1] ^= 1, r[3] = 0x83;
    CHECK(dns_parse(r, len, q, (size_t)n, &addr) == -1); /* 域名不存在 */
    r[3] = 0x80, r[15] = 'x';
    CHECK(dns_parse(r, len, q, (size_t)n, &addr) == -1); /* 问题不符 */
    r[15] = 'n';
    CHECK(!dns_parse(r, len, q, (size_t)n, &addr));
    /* 随机改动不得越界，由地址检查器发现问题。 */
    srand(1);
    for (round = 0; round < 200000; round++) {
        size_t cut = (size_t)rand() % (len + 1);
        unsigned char *exact = malloc(cut ? cut : 1);
        memcpy(copy, r, len);
        for (i = 0; i < 4; i++)
            copy[(size_t)rand() % len] = (unsigned char)rand();
        memcpy(exact, copy, cut);
        dns_parse(exact, cut, q, (size_t)n, &addr);
        free(exact);
    }
}

static void test_report(void)
{
    struct config c;
    struct record r;
    char out[640], small[64];

    CHECK(!parse(&c, BASE "disk_mount=/data\n"));
    memset(&r, 0, sizeof r);
    strcpy(r.boot, "0123456789abcdef0123456789abcdef");
    r.at_ms = 1000, r.uptime = 86400, r.cpu = 1120, r.mem = 5680, r.mem_estimated = 1, r.rx = 82400, r.tx = 9600;
    CHECK(report_encode(&c, &r, 4000, out, sizeof out) == (int)strlen(out));
    CHECK(!strcmp(out, "{\"v\":1,\"boot\":\"0123456789abcdef0123456789abcdef\",\"age\":3,\"uptime\":86400,\"cpu\":11.20,"
                       "\"mem\":56.80,\"memEstimated\":true,\"rx\":82400,\"tx\":9600}"));
    r.cpu = r.mem = UNKNOWN, r.rx = r.tx = r.uptime = UNKNOWN; /* 未知写 null，不写 0 */
    r.disk_due = 1, r.disk_seq = 4294967295u, r.disk_state = DISK_READONLY, r.disk_pct = 5, r.disk_avail = 1024;
    report_encode(&c, &r, 1000, out, sizeof out);
    CHECK(strstr(out, "\"uptime\":null,\"cpu\":null,\"mem\":null,\"rx\":null,\"tx\":null") && !strstr(out, "memEstimated"));
    CHECK(strstr(out, "\"disk\":{\"n\":4294967295,\"mount\":\"/data\",\"state\":1,\"pct\":0.05,\"avail\":1024}"));
    CHECK(report_encode(&c, &r, 1000, small, sizeof small) == -1);
}

/* 替换系统调用，用来模拟不同固件的内核版本字符串。 */
static const char *fake_release;
int uname(struct utsname *u)
{
    memset(u, 0, sizeof *u);
    snprintf(u->release, sizeof u->release, "%s", fake_release);
    strcpy(u->machine, "armv5tejl");
    return 0;
}

static void header_value(const char *req, const char *name, char *out, size_t size)
{
    const char *p = strstr(req, name);

    out[0] = 0;
    CHECK(p);
    if (p)
        snprintf(out, size, "%.*s", (int)strcspn(p + strlen(name), "\r"), p + strlen(name));
}

static void expect_mac(const struct config *c, const char *text, const char *got)
{
    static const char digits[] = "0123456789abcdef";
    unsigned char mac[SHA256_LEN];
    char hex[2 * SHA256_LEN + 1] = "";
    struct hmac m;
    size_t i;

    hmac_init(&m, c->key, sizeof c->key);
    hmac_update(&m, text, strlen(text));
    hmac_final(&m, mac);
    for (i = 0; i < sizeof mac; i++) {
        hex[2 * i] = digits[mac[i] >> 4];
        hex[2 * i + 1] = digits[mac[i] & 15];
    }
    CHECK(!strcmp(hex, got));
}

/* 版本请求头：旧网关会忽略它，因此报文与原有签名不能有任何变化。 */
static void test_probe_header(void)
{
    struct config c = {.interval = 60, .gateway_port = 8460};
    struct record r = {.at_ms = 1000, .uptime = UNKNOWN, .cpu = UNKNOWN, .mem = UNKNOWN, .rx = UNKNOWN, .tx = UNKNOWN};
    char req[1920], nonce[17], when[24], probe[384], sig[80], text[900];
    const char *body;
    int n;

    memset(c.key, 7, sizeof c.key);
    strcpy(c.device_id, "dev-01");
    fake_release = "2.6.39 (x)\r\nX: 1";
    n = report_request(&c, &r, 1000, 0, nonce, req, sizeof req);
    CHECK(n > 0 && (size_t)n == strlen(req) && strlen(nonce) == 16);
    body = strstr(req, "\r\n\r\n") + 4;
    CHECK(strstr(body, "\"v\":1") && !strstr(body, "probe") && !strstr(body, "armv5tejl"));
    header_value(req, "X-Litemon-Time: ", when, sizeof when);
    header_value(req, "X-Litemon-Signature: ", sig, sizeof sig);
    snprintf(text, sizeof text, "litemon-report-v1\ndev-01\n%s\n%s\n%s", when, nonce, body);
    expect_mac(&c, text, sig);
    header_value(req, "X-Litemon-Probe: ", probe, sizeof probe);
    CHECK(!strcmp(probe, VERSION " dev 2.6.39--x---X--1 armv5tejl")); /* 换行与空格不能进入请求头 */
    header_value(req, "X-Litemon-Probe-Signature: ", sig, sizeof sig);
    snprintf(text, sizeof text, "litemon-probe-v1\ndev-01\n%s\n%s", nonce, probe);
    expect_mac(&c, text, sig);
    header_value(req, "X-Litemon-Extra: ", probe, sizeof probe);
    CHECK(!strncmp(probe, "run=", 4) && !strstr(body, "load") && !strstr(body, "run"));
    header_value(req, "X-Litemon-Extra-Signature: ", sig, sizeof sig);
    snprintf(text, sizeof text, "litemon-extra-v1\ndev-01\n%s\n%s", nonce, probe);
    expect_mac(&c, text, sig);

    fake_release = "";
    report_request(&c, &r, 1000, 0, nonce, req, sizeof req);
    header_value(req, "X-Litemon-Probe: ", probe, sizeof probe);
    CHECK(!strcmp(probe, VERSION " dev - armv5tejl"));

    /* 各字段都取最大长度时仍放得下，空间不足时报错而不是截断。 */
    memset(c.device_id, 'd', 64);
    memset(c.disk_mount, 'm', 128);
    memset(r.boot, 'a', 32);
    fake_release = "4.1.0-very-long-vendor-kernel-suffix-that-must-be-cut";
    r.uptime = r.rx = r.tx = r.disk_avail = 999999999999999999;
    r.cpu = r.mem = r.disk_pct = 10000;
    r.disk_due = 1;
    r.disk_seq = 4294967295u;
    memset(r.run, 'f', 16);
    r.x = (struct extra){{10000099, 10000099, 10000099}, 10000, INT32_MAX, INT32_MAX, INT32_MAX, INT32_MAX, 1499, INT64_MAX, INT64_MAX};
    n = report_request(&c, &r, 1000, 0, nonce, req, sizeof req);
    CHECK(n > 0 && n < 1800);
    header_value(req, "X-Litemon-Probe: ", probe, sizeof probe);
    CHECK(!strcmp(probe, VERSION " dev 4.1.0-very-long-vendor-kernel-su armv5tejl"));
    CHECK(report_request(&c, &r, 1000, 0, nonce, req, 600) == -1);
}

static void test_reply(void)
{
    static const char good[] = "HTTP/1.1 200 OK\r\nDate: x\r\nx-litemon-time: 1800000000\r\n"
                               "X-Litemon-Signature: SIG\r\nContent-Length: 0\r\n\r\n";
    struct config c;
    char text[512], *sig;
    int64_t when = 0;

    CHECK(!parse(&c, BASE));
    {
        static const char signed_text[] = "litemon-reply-v1\n200\n00000000000000aa\n1800000000";
        unsigned char mac[SHA256_LEN];
        char hex[65];
        struct hmac m;
        hmac_init(&m, c.key, sizeof c.key);
        hmac_update(&m, signed_text, strlen(signed_text));
        hmac_final(&m, mac);
        hex_of(mac, hex);
        strcpy(text, good);
        sig = strstr(text, "SIG");
        memmove(sig + 64, sig + 3, strlen(sig + 3) + 1);
        memcpy(sig, hex, 64);
    }
    CHECK(reply_parse(&c, text, "00000000000000aa", &when) == 200 && when == 1800000000);
    CHECK(reply_parse(&c, text, "00000000000000ab", &when) == -1); /* 旧应答不能用于新请求 */
    text[9] = '4';                                                /* 状态码被改 */
    CHECK(reply_parse(&c, text, "00000000000000aa", &when) == -1);
    text[9] = '2', sig[0] ^= 1;
    CHECK(reply_parse(&c, text, "00000000000000aa", &when) == -1);
    strcpy(text, "HTTP/1.1 200 OK\r\n\r\n");
    CHECK(reply_parse(&c, text, "00000000000000aa", &when) == -1); /* 未签名的 200 不算送达 */
    strcpy(text, "garbage");
    CHECK(reply_parse(&c, text, "00000000000000aa", &when) == -1);
    strcpy(text, "");
    CHECK(reply_parse(&c, text, "00000000000000aa", &when) == -1);
}

int main(void)
{
    char cmd[64];

    if (!mkdtemp(dir)) {
        perror("mkdtemp");
        return 1;
    }
    test_sha256();
    test_fixtures();
    test_cpu();
    test_memory();
    test_network();
    test_disk();
    test_config();
    test_records();
    test_extra();
    test_loop();
    test_dns();
    test_report();
    test_probe_header();
    test_reply();
    snprintf(cmd, sizeof cmd, "rm -rf %s", dir);
    if (system(cmd))
        fprintf(stderr, "清理临时目录失败\n");
    printf("%d 项检查，%d 项失败\n", checks, failures);
    return failures != 0;
}
