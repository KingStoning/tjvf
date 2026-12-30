#include "config.h"
#include "sha256.h"

#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

#define DEFAULT_PORT 8460

static int fail(char *err, size_t errlen, const char *what)
{
    snprintf(err, errlen, "%s", what);
    return -1;
}

static int is_id_char(char c, int first)
{
    if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'))
        return 1;
    return !first && (c == '.' || c == '_' || c == '-');
}

static int hex(char c)
{
    if (c >= '0' && c <= '9')
        return c - '0';
    if (c >= 'a' && c <= 'f')
        return c - 'a' + 10;
    if (c >= 'A' && c <= 'F')
        return c - 'A' + 10;
    return -1;
}

static int parse_uint(const char *s, unsigned lo, unsigned hi, unsigned *out)
{
    char *end;
    unsigned long v;

    if (*s < '0' || *s > '9')
        return -1;
    errno = 0;
    v = strtoul(s, &end, 10);
    if (errno || *end || v < lo || v > hi)
        return -1;
    *out = (unsigned)v;
    return 0;
}

/* 采集协议有签名但不加密。内网以外的地址须由管理员用 allow_public 明确允许。 */
static int private_v4(uint32_t a)
{
    return a >> 24 == 10 || a >> 20 == 0xac1 || a >> 16 == 0xc0a8 || a >> 24 == 127 || a >> 16 == 0xa9fe;
}

static int private_v6(const unsigned char *b)
{
    static const unsigned char loopback[16] = {[15] = 1};
    return (b[0] & 0xfe) == 0xfc || memcmp(b, loopback, 16) == 0;
}

static int is_domain(const char *s)
{
    size_t n = strlen(s), i;

    if (n < 4 || n >= sizeof ((struct config *)0)->gateway_host || !strchr(s, '.') || s[n - 1] == '.')
        return 0;
    for (i = 0; i < n; i++)
        if (!is_id_char(s[i], i == 0 || s[i - 1] == '.') || s[i] == '_')
            return 0;
    /* 末段须含字母，避免把写错的 IP 当作域名。 */
    s = strrchr(s, '.') + 1;
    return strspn(s, "0123456789") != strlen(s);
}

static const char *parse_gateway(struct config *c, char *v)
{
    struct sockaddr_in *in4 = (struct sockaddr_in *)&c->gateway;
    struct sockaddr_in6 *in6 = (struct sockaddr_in6 *)&c->gateway;
    unsigned port = DEFAULT_PORT;
    char *host = v, *colon;

    memset(&c->gateway, 0, sizeof c->gateway);
    c->gateway_len = 0;
    c->gateway_host[0] = 0;
    if (*v == '[') {
        char *close = strchr(v, ']');
        if (!close || (close[1] && close[1] != ':'))
            return "gateway 格式错误";
        *close = 0;
        host = v + 1;
        colon = close[1] ? close + 1 : NULL;
    } else {
        colon = strrchr(v, ':');
        if (colon && strchr(v, ':') != colon)
            colon = NULL; /* 不带端口的 IPv6 */
        if (colon)
            *colon = 0;
    }
    if (colon && parse_uint(colon + 1, 1, 65535, &port))
        return "gateway 端口无效";
    c->gateway_port = port;
    if (inet_pton(AF_INET, host, &in4->sin_addr) == 1) {
        in4->sin_family = AF_INET;
        in4->sin_port = htons((uint16_t)port);
        c->gateway_len = sizeof *in4;
        return NULL;
    }
    memset(&c->gateway, 0, sizeof c->gateway);
    if (inet_pton(AF_INET6, host, &in6->sin6_addr) == 1) {
        in6->sin6_family = AF_INET6;
        in6->sin6_port = htons((uint16_t)port);
        c->gateway_len = sizeof *in6;
        return NULL;
    }
    memset(&c->gateway, 0, sizeof c->gateway);
    if (*v == '[' || !is_domain(host))
        return "gateway 应为 IP 地址或域名";
    strcpy(c->gateway_host, host);
    return NULL;
}

static int is_private(const struct config *c)
{
    if (c->gateway_host[0])
        return 0;
    if (c->gateway.ss_family == AF_INET)
        return private_v4(ntohl(((const struct sockaddr_in *)&c->gateway)->sin_addr.s_addr));
    return private_v6(((const struct sockaddr_in6 *)&c->gateway)->sin6_addr.s6_addr);
}

static const char *set(struct config *c, const char *k, char *v)
{
    size_t n = strlen(v), i;

    if (!strcmp(k, "device_id")) {
        if (!n || n >= sizeof c->device_id)
            return "device_id 长度应为 1 到 64";
        for (i = 0; i < n; i++)
            if (!is_id_char(v[i], i == 0))
                return "device_id 含有不允许的字符";
        memcpy(c->device_id, v, n + 1);
    } else if (!strcmp(k, "key")) {
        if (n != 2 * sizeof c->key)
            return "key 应为 64 位十六进制";
        for (i = 0; i < n; i += 2) {
            int hi = hex(v[i]), lo = hex(v[i + 1]);
            if (hi < 0 || lo < 0)
                return "key 应为 64 位十六进制";
            c->key[i / 2] = (unsigned char)(hi << 4 | lo);
        }
    } else if (!strcmp(k, "gateway")) {
        return parse_gateway(c, v);
    } else if (!strcmp(k, "dns")) {
        unsigned char any[16];
        if (n >= sizeof c->dns || (n && inet_pton(AF_INET, v, any) != 1 && inet_pton(AF_INET6, v, any) != 1))
            return "dns 应为 IP 地址";
        memcpy(c->dns, v, n + 1);
    } else if (!strcmp(k, "allow_public")) {
        if (strcmp(v, "yes") && strcmp(v, "no"))
            return "allow_public 应为 yes 或 no";
        c->allow_public = v[0] == 'y';
    } else if (!strcmp(k, "interval")) {
        if (parse_uint(v, 10, 3600, &c->interval))
            return "interval 应为 10 到 3600";
    } else if (!strcmp(k, "disk_interval")) {
        if (parse_uint(v, 60, 86400, &c->disk_interval))
            return "disk_interval 应为 60 到 86400";
    } else if (!strcmp(k, "disk_mount")) {
        if (n && (v[0] != '/' || n >= sizeof c->disk_mount || (n > 1 && v[n - 1] == '/')))
            return "disk_mount 应为绝对路径且不以 / 结尾";
        for (i = 0; i < n; i++)
            if (v[i] <= ' ' || v[i] > '~' || v[i] == '"' || v[i] == '\\')
                return "disk_mount 含有不允许的字符";
        memcpy(c->disk_mount, v, n + 1);
    } else if (!strcmp(k, "interface")) {
        if (n >= sizeof c->interface)
            return "interface 过长";
        for (i = 0; i < n; i++)
            if (!is_id_char(v[i], 0))
                return "interface 含有不允许的字符";
        if (n && v[0] == '.')
            return "interface 含有不允许的字符";
        memcpy(c->interface, v, n + 1);
    } else if (!strcmp(k, "uid")) {
        if (parse_uint(v, 1, 0x7ffffffe, &c->uid))
            return "uid 无效，不能为 0";
    } else {
        return "未知配置项";
    }
    return NULL;
}

static char *trim(char *s)
{
    char *end;

    while (*s == ' ' || *s == '\t')
        s++;
    end = s + strlen(s);
    while (end > s && (end[-1] == ' ' || end[-1] == '\t' || end[-1] == '\r'))
        *--end = 0;
    return s;
}

int config_parse(struct config *c, char *text, char *err, size_t errlen)
{
    static const unsigned char no_key[sizeof c->key];
    unsigned line = 0;
    char *next = text;

    memset(c, 0, sizeof *c);
    c->interval = 60;
    c->disk_interval = 300;
    c->uid = 65534;
    if (!strncmp(next, "\xef\xbb\xbf", 3))
        next += 3; /* Windows 记事本保存时会在开头加上标记 */
    while (next) {
        char *s = next, *eq;
        const char *why;

        line++;
        next = strchr(s, '\n');
        if (next)
            *next++ = 0;
        s = trim(s);
        if (!*s || *s == '#')
            continue;
        eq = strchr(s, '=');
        if (!eq) {
            snprintf(err, errlen, "第 %u 行缺少等号", line);
            return -1;
        }
        *eq = 0;
        why = set(c, trim(s), trim(eq + 1));
        if (why) {
            snprintf(err, errlen, "第 %u 行：%s", line, why);
            return -1;
        }
    }
    if (!c->device_id[0])
        return fail(err, errlen, "缺少 device_id");
    if (equal_ct(c->key, no_key, sizeof c->key))
        return fail(err, errlen, "缺少 key");
    if (!c->gateway_len && !c->gateway_host[0])
        return fail(err, errlen, "缺少 gateway");
    if (!c->allow_public && !is_private(c))
        return fail(err, errlen, "gateway 不是内网地址。上报内容有签名但不加密，确认可经公网传输后设置 allow_public=yes");
    return 0;
}

int config_load(struct config *c, const char *path, char *err, size_t errlen)
{
    char text[2048];
    size_t used = 0;
    int fd = open(path, O_RDONLY | O_CLOEXEC), rc;

    if (fd < 0) {
        snprintf(err, errlen, "无法打开 %s: %s", path, strerror(errno));
        return -1;
    }
    for (;;) {
        ssize_t n = read(fd, text + used, sizeof text - 1 - used);
        if (n < 0 && errno == EINTR)
            continue;
        if (n <= 0)
            break;
        used += (size_t)n;
        if (used == sizeof text - 1) {
            close(fd);
            return fail(err, errlen, "配置文件过大");
        }
    }
    close(fd);
    text[used] = 0;
    rc = config_parse(c, text, err, errlen);
    memset(text, 0, sizeof text);
    __asm__ volatile("" : : "r"(text) : "memory"); /* 防止清零被优化掉 */
    return rc;
}
