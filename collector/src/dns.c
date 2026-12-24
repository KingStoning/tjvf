#include "dns.h"

#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <string.h>
#include <strings.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

#include "report.h"

#define HEADER 12
#define ATTEMPTS 2
#define MAX_SERVERS 3
#define WAIT_MS 3000

int dns_encode(const char *host, uint16_t id, unsigned char out[DNS_QUERY_MAX])
{
    static const unsigned char flags[] = {1, 0, 0, 1, 0, 0, 0, 0, 0, 0}, tail[] = {0, 0, 1, 0, 1};
    size_t used = HEADER;

    out[0] = (unsigned char)(id >> 8);
    out[1] = (unsigned char)id;
    memcpy(out + 2, flags, sizeof flags);
    for (;;) {
        size_t n = strcspn(host, ".");
        if (!n || n > 63 || used + 1 + n + sizeof tail > DNS_QUERY_MAX)
            return -1;
        out[used++] = (unsigned char)n;
        memcpy(out + used, host, n);
        used += n;
        host += n;
        if (!*host)
            break;
        host++;
    }
    memcpy(out + used, tail, sizeof tail);
    return (int)(used + sizeof tail);
}

/* 跳过一个名称，返回其后的位置，越界返回 0。压缩指针只占两个字节，无需跟随。 */
static size_t skip_name(const unsigned char *p, size_t len, size_t at)
{
    while (at < len) {
        if (p[at] >= 0xc0)
            return at + 2 <= len ? at + 2 : 0;
        if (p[at] > 63)
            return 0;
        if (!p[at])
            return at + 1;
        at += 1u + p[at];
    }
    return 0;
}

int dns_parse(const unsigned char *r, size_t len, const unsigned char *q, size_t qlen, struct in_addr *addr)
{
    unsigned answers;
    size_t at = qlen;

    /* 编号与问题须与查询一致；必须是成功的应答。 */
    if (len < qlen || memcmp(r, q, 2) || (r[2] & 0xf8) != 0x80 || (r[3] & 0x0f) || r[4] || r[5] != 1 ||
        strncasecmp((const char *)r + HEADER, (const char *)q + HEADER, qlen - HEADER - 4) ||
        memcmp(r + qlen - 4, q + qlen - 4, 4))
        return -1;
    for (answers = (unsigned)r[6] << 8 | r[7]; answers; answers--) {
        size_t size;

        at = skip_name(r, len, at);
        if (!at || len - at < 10)
            return -1;
        size = (size_t)r[at + 8] << 8 | r[at + 9];
        if (len - at - 10 < size)
            return -1;
        if (!r[at] && r[at + 1] == 1 && !r[at + 2] && r[at + 3] == 1 && size == 4) {
            memcpy(addr, r + at + 10, 4);
            return 0;
        }
        at += 10 + size;
    }
    return -1;
}

static int parse_server(const char *text, struct sockaddr_storage *out, socklen_t *out_len)
{
    struct sockaddr_in *in4 = (struct sockaddr_in *)out;
    struct sockaddr_in6 *in6 = (struct sockaddr_in6 *)out;

    memset(out, 0, sizeof *out);
    if (inet_pton(AF_INET, text, &in4->sin_addr) == 1) {
        in4->sin_family = AF_INET;
        in4->sin_port = htons(53);
        *out_len = sizeof *in4;
        return 0;
    }
    if (inet_pton(AF_INET6, text, &in6->sin6_addr) == 1) {
        in6->sin6_family = AF_INET6;
        in6->sin6_port = htons(53);
        *out_len = sizeof *in6;
        return 0;
    }
    return -1;
}

int dns_server(const char *text, unsigned index, struct sockaddr_storage *out, socklen_t *out_len)
{
    static const char keyword[] = "nameserver";
    char address[INET6_ADDRSTRLEN];

    while (*text) {
        const char *s = text + strspn(text, " \t");
        size_t n;

        text += strcspn(text, "\n");
        text += *text == '\n';
        if (strncmp(s, keyword, sizeof keyword - 1))
            continue;
        s += sizeof keyword - 1;
        n = strspn(s, " \t");
        s += n;
        if (!n)
            continue;
        n = strcspn(s, " \t\r\n#");
        if (n >= sizeof address)
            continue;
        memcpy(address, s, n);
        address[n] = 0;
        if (!parse_server(address, out, out_len) && !index--)
            return 0;
    }
    return -1;
}

static void read_resolv_conf(char *text, size_t size)
{
    int fd = open("/etc/resolv.conf", O_RDONLY | O_CLOEXEC);
    size_t used = 0;

    while (fd >= 0 && used < size - 1) {
        ssize_t n = read(fd, text + used, size - 1 - used);
        if (n < 0 && errno == EINTR)
            continue;
        if (n <= 0)
            break;
        used += (size_t)n;
    }
    if (fd >= 0)
        close(fd);
    text[used] = 0;
}

static int now_ms(void)
{
    struct timespec t;

    clock_gettime(CLOCK_MONOTONIC, &t);
    return (int)((unsigned)t.tv_sec * 1000u + (unsigned)(t.tv_nsec / 1000000));
}

/* 向一台服务器查询一次。不可信的应答直接忽略，继续等到超时。 */
static int ask(const struct sockaddr_storage *server, socklen_t server_len, const char *host, struct in_addr *addr)
{
    unsigned char query[DNS_QUERY_MAX], reply[512];
    uint16_t id;
    int fd, len, rc = -1, started = now_ms();

    random_bytes(&id, sizeof id);
    len = dns_encode(host, id, query);
    if (len < 0)
        return -1;
    fd = socket(server->ss_family, SOCK_DGRAM | SOCK_NONBLOCK | SOCK_CLOEXEC, 0);
    if (fd < 0)
        return -1;
    /* 连接后内核只接收来自该服务器的应答。 */
    if (!connect(fd, (const struct sockaddr *)server, server_len) && send(fd, query, (size_t)len, 0) == len) {
        for (;;) {
            struct pollfd p = {fd, POLLIN, 0};
            int left = WAIT_MS - (int)((unsigned)now_ms() - (unsigned)started), ready;
            ssize_t n;

            if (left <= 0 || left > WAIT_MS)
                break;
            ready = poll(&p, 1, left);
            if (ready < 0 && errno == EINTR)
                continue;
            if (ready <= 0)
                break;
            n = recv(fd, reply, sizeof reply, 0);
            if (n < 0 && errno != EAGAIN && errno != EINTR)
                break;
            if (n > 0 && !dns_parse(reply, (size_t)n, query, (size_t)len, addr)) {
                rc = 0;
                break;
            }
            if (n >= HEADER && !memcmp(reply, query, 2))
                break; /* 服务器明确答复查不到，换下一台 */
        }
    }
    close(fd);
    return rc;
}

int dns_resolve(const char *host, const char *server, struct in_addr *addr)
{
    char text[1024];
    struct sockaddr_storage to;
    socklen_t to_len;
    unsigned attempt, i;

    if (*server)
        return !parse_server(server, &to, &to_len) &&
                       (!ask(&to, to_len, host, addr) || !ask(&to, to_len, host, addr))
                   ? 0
                   : -1;
    read_resolv_conf(text, sizeof text);
    for (attempt = 0; attempt < ATTEMPTS; attempt++)
        for (i = 0; i < MAX_SERVERS && !dns_server(text, i, &to, &to_len); i++)
            if (!ask(&to, to_len, host, addr))
                return 0;
    return -1;
}
