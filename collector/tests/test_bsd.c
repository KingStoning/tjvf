/* FreeBSD 系采样的单元测试，由 tests/bsd.sh 在 FreeBSD 上编译执行。
 * PS5 可能去掉部分统计值或改变格式，这里替换系统调用，逐项构造这些情形。 */
#include <sys/param.h>
#include <sys/mount.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/sysctl.h>
#include <sys/user.h>
#include <vm/vm_param.h>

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
} table[16];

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

/* 交换设备逐个查询：名称末尾的数字是序号。 */
static struct xswdev swaps[2];
static int swap_count = -1;
static int fake_nametomib(const char *name, int *mib, size_t *depth)
{
    if (swap_count < 0 || strcmp(name, "vm.swap_info")) {
        errno = ENOENT;
        return -1;
    }
    mib[0] = CTL_VM;
    mib[1] = 99;
    *depth = 2;
    return 0;
}

static struct kinfo_proc procs[4];
static size_t procs_len;
static int fake_mib(const int *mib, u_int depth, void *out, size_t *len, const void *in, size_t in_len)
{
    (void)in;
    (void)in_len;
    if (depth == 3 && mib[0] == CTL_VM && mib[2] < swap_count) {
        memcpy(out, &swaps[mib[2]], sizeof swaps[0]);
        *len = sizeof swaps[0];
        return 0;
    }
    if (depth == 3 && mib[0] == CTL_KERN && mib[1] == KERN_PROC && procs_len) {
        memcpy(out, procs, procs_len);
        *len = procs_len;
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
#define sysctlnametomib fake_nametomib
#define sysctl(mib, depth, out, len, in, in_len) fake_mib(mib, depth, out, len, in, in_len)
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
    CHECK(r.disk_state == DISK_OK && r.disk_pct == 5556 && r.disk_avail == 400 * 4096 && r.x.disk_total == 1000 * 4096);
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

static void process(int i, int pid, const char *name, long started)
{
    memset(&procs[i], 0, sizeof procs[i]);
    procs[i].ki_structsize = sizeof procs[i];
    procs[i].ki_pid = pid;
    procs[i].ki_stat = SSLEEP;
    procs[i].ki_start.tv_sec = started;
    snprintf(procs[i].ki_comm, sizeof procs[i].ki_comm, "%s", name);
    procs_len = (size_t)(i + 1) * sizeof procs[0];
}

static void test_extra(void)
{
    struct loadavg load = {.ldavg = {410, 2048, 20480}, .fscale = 2048};
    int cores = 8, tcp = 12, warm = 3181, hot = 3431, broken = 0;
    unsigned long bytes = 17179869184;
    struct xinpgen head = {.xig_len = sizeof head, .xig_count = 5};
    struct extra x;

    ONLY({NULL, NULL, 0}); /* 系统什么都不提供 */
    read_extra(&x);
    CHECK(x.load[0] == UNKNOWN && x.swap == UNKNOWN && x.tcp == UNKNOWN && x.udp == UNKNOWN && x.procs == UNKNOWN);
    CHECK(x.cores == UNKNOWN && x.temp == UNKNOWN && x.mem_total == UNKNOWN);

    ONLY({"vm.loadavg", &load, sizeof load}, {"hw.ncpu", &cores, 4}, {"net.inet.tcp.pcbcount", &tcp, 4}, {"net.inet.udp.pcblist", &head, sizeof head},
         {"hw.physmem", &bytes, sizeof bytes}, {"dev.cpu.0.temperature", &warm, 4}, {"dev.cpu.1.temperature", &hot, 4},
         {"hw.acpi.thermal.tz0.temperature", &broken, 4});
    swap_count = 0; /* 没有启用交换分区 */
    process(0, 0, "kernel", 0);
    process(1, 1, "init", 1);
    process(2, 50, "sh", 5);
    read_extra(&x);
    CHECK(x.load[0] == 20 && x.load[1] == 100 && x.load[2] == 1000 && x.cores == 8 && x.tcp == 12 && x.udp == 5);
    CHECK(x.mem_total == 17179869184 && x.temp == 700 && x.swap == UNKNOWN && x.procs == 2);
    swaps[0] = swaps[1] = (struct xswdev){.xsw_version = XSWDEV_VERSION, .xsw_nblks = 1000, .xsw_used = 250};
    swaps[1].xsw_used = 750;
    swap_count = 2;
    read_extra(&x);
    CHECK(x.swap == 5000);
    swaps[1].xsw_version = 9; /* 另一种布局 */
    head.xig_len = 1;
    load.fscale = 0;
    procs[1].ki_pid = 2; /* 看不到 1 号进程 */
    read_extra(&x);
    CHECK(x.swap == UNKNOWN && x.udp == UNKNOWN && x.load[0] == UNKNOWN && x.procs == UNKNOWN);
    procs[1].ki_pid = 1;
    procs[2].ki_structsize = 8;
    read_extra(&x);
    CHECK(x.procs == UNKNOWN);
}

static void test_running(void)
{
    int self = getpid();

    process(0, 1, "init", 1);
    process(1, self, NAME, 100);
    CHECK(find_running() == 0);
    process(2, 77, "litemon-other", 1);
    CHECK(find_running() == 0);
    process(2, 77, NAME, 50); /* 先启动的一份 */
    CHECK(find_running() == 77);
    process(2, 77, NAME, 150); /* 后启动的由它自己退出 */
    CHECK(find_running() == 0);
    process(2, 1, NAME, 100); /* 同时启动时，进程号较小的留下 */
    CHECK(find_running() == 1);
    process(2, 77, NAME, 50);
    procs[2].ki_stat = SZOMB;
    CHECK(find_running() == 0);
    process(2, 77, "payload.elf", 50); /* 只有线程名称 */
    snprintf(procs[2].ki_tdname, sizeof procs[2].ki_tdname, "%s", NAME);
    CHECK(find_running() == 77);
    process(1, self, "payload.elf", 100); /* 本进程的名称没有设置成功，无法判断 */
    CHECK(find_running() == -1);
    procs_len = 0;
    CHECK(find_running() == -1);
}

static void test_identity(void)
{
    char boot[33] = "x", release[65], machine[65];
    int64_t up = -1;

    CHECK(read_boot_id(boot) && !*boot);
    CHECK(!read_uptime(&up) && up > 0);
    read_system(release, machine);
    CHECK(*release && *machine);
}

int main(void)
{
    test_cpu();
    test_memory();
    test_interface();
    test_disk();
    test_extra();
    test_running();
    test_identity();
    printf("%d 项检查，%d 项失败\n", checks, failures);
    return failures != 0;
}
