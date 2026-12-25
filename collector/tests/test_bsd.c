/* FreeBSD 系采样的单元测试，由 tests/bsd.sh 在 FreeBSD 上编译执行。
 * PS5 可能去掉部分统计值或改变格式，这里替换系统调用，逐项构造这些情形。 */
#include <sys/param.h>
#include <sys/mount.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/sysctl.h>

#include <errno.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <net/if_dl.h>
#include <netinet/in.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "sample.h"

static struct entry {
    const char *name;
    const void *data;
    size_t len;
} table[8];

static int fake_sysctl(const char *name, void *out, size_t *len, const void *in, size_t in_len)
{
    size_t i;

    (void)in;
    (void)in_len;
    for (i = 0; i < sizeof table / sizeof table[0] && table[i].name; i++)
        if (!strcmp(table[i].name, name)) {
            if (*len < table[i].len) {
                errno = ENOMEM;
                return -1;
            }
            memcpy(out, table[i].data, table[i].len);
            *len = table[i].len;
            return 0;
        }
    errno = ENOENT;
    return -1;
}

static struct ifaddrs links[2];
static struct sockaddr_dl link_address = {.sdl_family = AF_LINK};
static struct if_data traffic;
static int no_links;

static int fake_links(struct ifaddrs **out)
{
    *out = links;
    return no_links ? -1 : 0;
}
static void fake_free(struct ifaddrs *list) { (void)list; }

static struct statfs disks[3];
static int disk_count;
static int fake_fsstat(struct statfs *out, long size, int mode)
{
    (void)size;
    (void)mode;
    if (disk_count > 0)
        memcpy(out, disks, (size_t)disk_count * sizeof disks[0]);
    return disk_count;
}
static int fake_statfs(const char *path, struct statfs *out)
{
    (void)path;
    (void)out;
    errno = EACCES;
    return -1;
}

#define sysctlbyname fake_sysctl
#define getifaddrs fake_links
#define freeifaddrs fake_free
#define getfsstat fake_fsstat
#define statfs(path, out) fake_statfs(path, out)
#include "sample_bsd.c"
#undef statfs

static int failures, checks;

#define CHECK(cond)                                                     \
    do {                                                                \
        checks++;                                                       \
        if (!(cond)) {                                                  \
            failures++;                                                 \
            fprintf(stderr, "%s:%d: %s\n", __FILE__, __LINE__, #cond);  \
        }                                                               \
    } while (0)

static void only(const struct entry *e, size_t n)
{
    memset(table, 0, sizeof table);
    memcpy(table, e, n * sizeof *e);
}
#define ONLY(...) only((const struct entry[]){__VA_ARGS__}, sizeof((const struct entry[]){__VA_ARGS__}) / sizeof(struct entry))

static void test_cpu(void)
{
    long one[CPUSTATES] = {10, 1, 20, 2, 67}, cores[2 * CPUSTATES] = {1, 0, 1, 0, 8, 2, 0, 2, 0, 6}, zero[CPUSTATES] = {0};
    uint64_t total, idle;

    ONLY({"kern.cp_time", one, sizeof one}, {"kern.cp_times", cores, sizeof cores});
    CHECK(!read_cpu(&total, &idle) && total == 100 && idle == 67);
    ONLY({"kern.cp_times", cores, sizeof cores}); /* 没有合计时改用各核统计 */
    CHECK(!read_cpu(&total, &idle) && total == 20 && idle == 14);
    ONLY({"kern.cp_time", one, sizeof one / 2}); /* 32 位计数等其他格式 */
    CHECK(read_cpu(&total, &idle));
    ONLY({"kern.cp_times", cores, sizeof cores - sizeof cores[0]});
    CHECK(read_cpu(&total, &idle));
    ONLY({"kern.cp_time", zero, sizeof zero});
    CHECK(read_cpu(&total, &idle));
    ONLY({NULL, NULL, 0});
    CHECK(read_cpu(&total, &idle));
}

static void test_memory(void)
{
    uint32_t all = 1000, unused = 200, inactive = 300, cache = 100, none = 0, odd = 5000;
    uint64_t wide = 1000;
    int pct = -7, estimated = 0;

    ONLY({"vm.stats.vm.v_page_count", &all, 4}, {"vm.stats.vm.v_free_count", &unused, 4}, {"vm.stats.vm.v_inactive_count", &inactive, 4});
    CHECK(!read_memory(&pct, &estimated) && pct == 5000 && estimated == 1);
    ONLY({"vm.stats.vm.v_page_count", &wide, 8}, {"vm.stats.vm.v_free_count", &unused, 4}, {"vm.stats.vm.v_inactive_count", &inactive, 4},
         {"vm.stats.vm.v_cache_count", &cache, 4});
    CHECK(!read_memory(&pct, &estimated) && pct == 4000);
    ONLY({"vm.stats.vm.v_page_count", &all, 4}, {"vm.stats.vm.v_free_count", &unused, 4});
    CHECK(read_memory(&pct, &estimated));
    ONLY({"vm.stats.vm.v_page_count", &none, 4}, {"vm.stats.vm.v_free_count", &none, 4}, {"vm.stats.vm.v_inactive_count", &none, 4});
    CHECK(read_memory(&pct, &estimated));
    ONLY({"vm.stats.vm.v_page_count", &all, 4}, {"vm.stats.vm.v_free_count", &none, 4}, {"vm.stats.vm.v_inactive_count", &none, 4});
    CHECK(read_memory(&pct, &estimated));
    ONLY({"vm.stats.vm.v_page_count", &all, 4}, {"vm.stats.vm.v_free_count", &odd, 4}, {"vm.stats.vm.v_inactive_count", &none, 4});
    CHECK(read_memory(&pct, &estimated));
    ONLY({NULL, NULL, 0});
    CHECK(read_memory(&pct, &estimated));
}

static void test_interface(void)
{
    static char name[] = "eth0";
    uint64_t rx, tx;

    links[0] = (struct ifaddrs){.ifa_name = name, .ifa_flags = IFF_UP, .ifa_addr = (struct sockaddr *)&link_address, .ifa_data = &traffic};
    traffic = (struct if_data){.ifi_datalen = sizeof traffic, .ifi_link_state = LINK_STATE_UP, .ifi_ibytes = 5000000000, .ifi_obytes = 7};
    CHECK(!read_interface("eth0", &rx, &tx) && rx == 5000000000 && tx == 7 && read_carrier("eth0") == 1);
    CHECK(read_interface("wlan0", &rx, &tx) && read_interface("", &rx, &tx) && read_carrier("") == -1);
    links[0].ifa_flags = 0;
    CHECK(read_carrier("eth0") == 0);
    traffic.ifi_link_state = LINK_STATE_UNKNOWN;
    CHECK(read_carrier("eth0") == -1);
    traffic.ifi_ibytes = traffic.ifi_obytes = 0; /* 系统没有提供计数 */
    CHECK(read_interface("eth0", &rx, &tx));
    traffic = (struct if_data){.ifi_datalen = sizeof traffic - 8, .ifi_ibytes = 1, .ifi_obytes = 1};
    CHECK(read_interface("eth0", &rx, &tx));
    links[0].ifa_data = NULL;
    CHECK(read_interface("eth0", &rx, &tx));
    no_links = 1;
    CHECK(read_interface("eth0", &rx, &tx) && read_carrier("eth0") == -1);
}

static struct statfs disk(const char *mount, uint64_t blocks, uint64_t bfree, int64_t bavail, uint64_t flags)
{
    struct statfs s = {.f_blocks = blocks, .f_bfree = bfree, .f_bavail = bavail, .f_bsize = 4096, .f_flags = flags};

    snprintf(s.f_mntonname, sizeof s.f_mntonname, "%s", mount);
    return s;
}

static void test_disk(void)
{
    struct record r;

    disks[0] = disk("/", 10, 0, 0, MNT_RDONLY);
    disks[1] = disk("/data", 1, 1, 1, MNT_RDONLY);
    disks[2] = disk("/data", 1000, 500, 400, 0); /* 后挂载的覆盖先挂载的 */
    disk_count = 3;
    read_disk("/data", &r); /* 目录没有访问权限时使用列表中的数值 */
    CHECK(r.disk_state == DISK_OK && r.disk_pct == 5556 && r.disk_avail == 400 * 4096);
    read_disk("/", &r);
    CHECK(r.disk_state == DISK_READONLY && r.disk_pct == 10000 && r.disk_avail == 0);
    read_disk("/dat", &r);
    CHECK(r.disk_state == DISK_MISSING && r.disk_pct == UNKNOWN && r.disk_avail == UNKNOWN);
    disks[2].f_bavail = -20; /* 只剩保留空间 */
    read_disk("/data", &r);
    CHECK(r.disk_state == DISK_OK && r.disk_pct == 10000 && r.disk_avail == 0);
    disks[2].f_blocks = 0;
    read_disk("/data", &r);
    CHECK(r.disk_state == DISK_ERROR && r.disk_pct == UNKNOWN);
    disk_count = -1;
    read_disk("/data", &r);
    CHECK(r.disk_state == DISK_ERROR && r.disk_pct == UNKNOWN && mount_state("/data") == DISK_ERROR);
}

static void test_identity(void)
{
    char boot[33] = "x";
    int64_t up = -1;

    CHECK(read_boot_id(boot) && !*boot);
    CHECK(!read_uptime(&up) && up > 0);
}

int main(void)
{
    test_cpu();
    test_memory();
    test_interface();
    test_disk();
    test_identity();
    printf("%d 项检查，%d 项失败\n", checks, failures);
    return failures != 0;
}
