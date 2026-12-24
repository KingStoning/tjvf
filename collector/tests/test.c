/* 单元测试。夹具取自 2.6.39 与 4.1.0 内核的 /proc 原文，异常情形在临时目录中构造。 */
#include <arpa/inet.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include "config.h"
#include "dns.h"
#include "report.h"
#include "sample.h"
#include "sha256.h"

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
    for (i = 0; i < sizeof bad / sizeof *bad; i++) {
        checks++;
        if (!parse(&c, bad[i])) {
            failures++;
            fprintf(stderr, "错误配置被接受：%s\n", bad[i]);
        }
    }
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
    test_dns();
    test_report();
    test_reply();
    snprintf(cmd, sizeof cmd, "rm -rf %s", dir);
    if (system(cmd))
        fprintf(stderr, "清理临时目录失败\n");
    printf("%d 项检查，%d 项失败\n", checks, failures);
    return failures != 0;
}
