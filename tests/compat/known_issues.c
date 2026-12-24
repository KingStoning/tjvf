/* 已知产品问题的最小复现。逐项输出实际值与预期值，返回值为仍然存在的问题数。
 *
 * 在仓库根目录执行：
 *   cc -D_GNU_SOURCE -Icollector/src -o /tmp/known tests/compat/known_issues.c collector/src/sample.c && /tmp/known
 *
 * 这些问题没有放进 make -C collector test。修复产品代码后，应把对应检查移入 collector/tests/test.c。
 * 说明见 docs/compatibility-report.md。 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include "sample.h"

static char dir[] = "/tmp/litemon-known-XXXXXX";

static void put_file(const char *name, const char *text)
{
    char path[128];
    FILE *f;

    snprintf(path, sizeof path, "%s/%s", dir, name);
    f = fopen(path, "w");
    if (!f || fputs(text, f) < 0 || fclose(f)) {
        perror(path);
        exit(1);
    }
}

static int report(const char *what, int ok, const char *actual, const char *wanted)
{
    printf("%s  %s\n      实际 %s，预期 %s\n", ok ? "已修复" : "仍存在", what, actual, wanted);
    return !ok;
}

int main(void)
{
    char path[128], text[64], name[16] = "";
    int pct = UNKNOWN, estimated = 0, rc, issues = 0;

    if (!mkdtemp(dir))
        return 1;
    proc_root = dir;
    snprintf(path, sizeof path, "%s/net", dir);
    mkdir(path, 0700);

    /* 1. 数值后面带有其他字符时取了前半段，得到错误但看似正常的读数。 */
    put_file("meminfo", "MemTotal: 1000 kB\nMemAvailable: 2x50 kB\n");
    rc = read_memory(&pct, &estimated);
    snprintf(text, sizeof text, rc ? "未知" : "%d.%02d%%", pct / 100, pct % 100);
    issues += report("MemAvailable 为 2x50 时的内存使用率", rc != 0, text, "未知");

    /* 2. VPN 常用 0.0.0.0/1 与 128.0.0.0/1 两条路由覆盖默认路由。目标同为 0，但掩码不是 0，不是默认路由。 */
    put_file("net/route", "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"
                          "tun0\t00000000\t0100080A\t0003\t0\t0\t0\t00000080\t0\t0\t0\n"
                          "eth0\t00000000\t0202000A\t0003\t0\t0\t0\t00000000\t0\t0\t0\n");
    rc = read_default_route(name);
    issues += report("存在 0.0.0.0/1 路由时自动选择的网卡", !rc && !strcmp(name, "eth0"), rc ? "未找到" : name, "eth0");

    snprintf(path, sizeof path, "%s/meminfo", dir);
    remove(path);
    snprintf(path, sizeof path, "%s/net/route", dir);
    remove(path);
    snprintf(path, sizeof path, "%s/net", dir);
    rmdir(path);
    rmdir(dir);
    return issues;
}
