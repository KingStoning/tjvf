#include "report.h"

#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

#include "dns.h"
#include "sha256.h"

#define TIMEOUT_MS 15000

#ifndef VERSION
#define VERSION "dev"
#endif
#ifndef ABI
#define ABI "dev" /* 构建目标的名称，由 Makefile 给出 */
#endif

static uint64_t mono_ms(void)
{
    struct timespec t;

    clock_gettime(CLOCK_MONOTONIC, &t);
    return (uint64_t)t.tv_sec * 1000 + (uint64_t)t.tv_nsec / 1000000;
}

void random_bytes(void *out, size_t len)
{
    unsigned char *p = out;
    struct timespec t;
    int fd = open("/dev/urandom", O_RDONLY | O_CLOEXEC);
    size_t used = 0, i;

    memset(p, 0, len);
    while (fd >= 0 && used < len) {
        ssize_t n = read(fd, p + used, len - used);
        if (n < 0 && errno == EINTR)
            continue;
        if (n <= 0)
            break;
        used += (size_t)n;
    }
    if (fd >= 0)
        close(fd);
    /* 混入时钟，设备节点缺失时随机数仍不会恒定。这里只要求不重复，不用作密钥。 */
    clock_gettime(CLOCK_REALTIME, &t);
    for (i = 0; i < len; i++)
        p[i] ^= (unsigned char)((uint64_t)t.tv_nsec >> (8 * (i % 4)));
}

static void to_hex(const unsigned char *in, size_t len, char *out)
{
    static const char digits[] = "0123456789abcdef";
    size_t i;

    for (i = 0; i < len; i++) {
        *out++ = digits[in[i] >> 4];
        *out++ = digits[in[i] & 15];
    }
    *out = 0;
}

void random_hex(char *out, size_t len)
{
    unsigned char raw[32];

    random_bytes(raw, len);
    to_hex(raw, len, out);
}

struct writer {
    char *p;
    size_t left;
    int failed;
};

static void put(struct writer *w, const char *fmt, ...) __attribute__((format(printf, 2, 3)));
static void put(struct writer *w, const char *fmt, ...)
{
    va_list ap;
    int n;

    if (w->failed)
        return;
    va_start(ap, fmt);
    n = vsnprintf(w->p, w->left, fmt, ap);
    va_end(ap);
    if (n < 0 || (size_t)n >= w->left) {
        w->failed = 1;
        return;
    }
    w->p += n;
    w->left -= (size_t)n;
}

static void put_pct(struct writer *w, const char *name, int v)
{
    if (v < 0)
        put(w, ",\"%s\":null", name);
    else
        put(w, ",\"%s\":%d.%02d", name, v / 100, v % 100);
}

static void put_int(struct writer *w, const char *name, int64_t v)
{
    if (v < 0)
        put(w, ",\"%s\":null", name);
    else
        put(w, ",\"%s\":%lld", name, (long long)v);
}

int report_encode(const struct config *c, const struct record *r, uint64_t now_ms, char *out, size_t size)
{
    struct writer w = {out, size, 0};

    /* 字符串字段在读取时已限定字符集，无需转义。 */
    put(&w, "{\"v\":1,\"boot\":\"%s\",\"age\":%u", r->boot, (unsigned)((now_ms - r->at_ms) / 1000));
    put_int(&w, "uptime", r->uptime);
    put_pct(&w, "cpu", r->cpu);
    put_pct(&w, "mem", r->mem);
    if (r->mem >= 0)
        put(&w, ",\"memEstimated\":%s", r->mem_estimated ? "true" : "false");
    put_int(&w, "rx", r->rx);
    put_int(&w, "tx", r->tx);
    if (r->disk_due) {
        put(&w, ",\"disk\":{\"n\":%lu,\"mount\":\"%s\",\"state\":%d", (unsigned long)r->disk_seq, c->disk_mount, r->disk_state);
        put_pct(&w, "pct", r->disk_pct);
        put_int(&w, "avail", r->disk_avail);
        put(&w, "}");
    }
    put(&w, "}");
    return w.failed ? -1 : (int)(w.p - out);
}

static void put_scaled(struct writer *w, const char *name, int v, int scale)
{
    if (v < 0)
        return;
    if (scale == 100)
        put(w, " %s=%d.%02d", name, v / 100, v % 100);
    else
        put(w, " %s=%d.%d", name, v / 10, v % 10);
}

static void put_count(struct writer *w, const char *name, int64_t v)
{
    if (v >= 0)
        put(w, " %s=%lld", name, (long long)v);
}

int extra_encode(const struct record *r, char *out, size_t size)
{
    const struct extra *x = &r->x;
    struct writer w = {out, size, 0};

    put(&w, "run=%s", r->run);
    put_scaled(&w, "load1", x->load[0], 100);
    put_scaled(&w, "load5", x->load[1], 100);
    put_scaled(&w, "load15", x->load[2], 100);
    put_scaled(&w, "swap", x->swap, 100);
    put_scaled(&w, "temp", x->temp, 10);
    put_count(&w, "procs", x->procs);
    put_count(&w, "tcp", x->tcp);
    put_count(&w, "udp", x->udp);
    /* 以下各项为 0 没有意义，说明还没有读到。 */
    put_count(&w, "cores", x->cores ? x->cores : UNKNOWN);
    put_count(&w, "mem", x->mem_total ? x->mem_total : UNKNOWN);
    put_count(&w, "disk", x->disk_total ? x->disk_total : UNKNOWN);
    return w.failed ? -1 : (int)(w.p - out);
}

static void sign(const struct config *c, char out[2 * SHA256_LEN + 1], int parts, ...)
{
    unsigned char mac[SHA256_LEN];
    struct hmac m;
    va_list ap;

    hmac_init(&m, c->key, sizeof c->key);
    va_start(ap, parts);
    while (parts--) {
        const char *s = va_arg(ap, const char *);
        hmac_update(&m, s, strlen(s));
        if (parts)
            hmac_update(&m, "\n", 1);
    }
    va_end(ap);
    hmac_final(&m, mac);
    to_hex(mac, sizeof mac, out);
}

static int wait_for(int fd, short events, uint64_t deadline)
{
    for (;;) {
        struct pollfd p = {fd, events, 0};
        uint64_t now = mono_ms();
        int n;

        if (now >= deadline)
            return -1;
        n = poll(&p, 1, (int)(deadline - now));
        if (n > 0)
            return 0;
        if (n < 0 && errno != EINTR)
            return -1;
    }
}

int gateway_resolve(struct config *c)
{
    struct sockaddr_in *in4 = (struct sockaddr_in *)&c->gateway;

    if (c->gateway_len)
        return 0;
    memset(&c->gateway, 0, sizeof c->gateway);
    if (dns_resolve(c->gateway_host, c->dns, &in4->sin_addr))
        return -1;
    in4->sin_family = AF_INET;
    in4->sin_port = htons((uint16_t)c->gateway_port);
    c->gateway_len = sizeof *in4;
    return 0;
}

static int dial(const struct config *c, uint64_t deadline)
{
    int fd = socket(c->gateway.ss_family, SOCK_STREAM | SOCK_NONBLOCK | SOCK_CLOEXEC, 0), err = 0;
    socklen_t errlen = sizeof err;

    if (fd < 0)
        return -1;
    if ((connect(fd, (const struct sockaddr *)&c->gateway, c->gateway_len) && errno != EINPROGRESS) ||
        wait_for(fd, POLLOUT, deadline) || getsockopt(fd, SOL_SOCKET, SO_ERROR, &err, &errlen) || err) {
        close(fd);
        return -1;
    }
    return fd;
}

int gateway_probe(const struct config *c)
{
    int fd = dial(c, mono_ms() + TIMEOUT_MS);

    if (fd < 0)
        return -1;
    close(fd);
    return 0;
}

/* 建立连接、发送请求并读取应答，全程共用一个截止时间。返回应答长度，失败返回 -1。 */
static int exchange(const struct config *c, const char *req, size_t len, char *reply, size_t size)
{
    uint64_t deadline = mono_ms() + TIMEOUT_MS;
    int fd = dial(c, deadline), rc = -1;
    size_t done = 0;

    if (fd < 0)
        return -1;
    while (done < len) {
        ssize_t n = send(fd, req + done, len - done, MSG_NOSIGNAL);
        if (n > 0)
            done += (size_t)n;
        else if (n < 0 && errno != EINTR && (errno != EAGAIN || wait_for(fd, POLLOUT, deadline)))
            goto out;
    }
    for (done = 0; done < size - 1;) {
        ssize_t n = recv(fd, reply + done, size - 1 - done, 0);
        if (n > 0)
            done += (size_t)n;
        else if (n == 0)
            break;
        else if (errno != EINTR && (errno != EAGAIN || wait_for(fd, POLLIN, deadline)))
            goto out;
    }
    reply[done] = 0;
    rc = (int)done;
out:
    close(fd);
    return rc;
}

static const char *header(char *text, const char *name)
{
    size_t n = strlen(name);
    char *s = text;

    while ((s = strstr(s, "\r\n"))) {
        s += 2;
        if (!strncasecmp(s, name, n) && s[n] == ':') {
            s += n + 1;
            s += strspn(s, " ");
            return s;
        }
        if (s[0] == '\r')
            break;
    }
    return NULL;
}

int reply_parse(const struct config *c, char *text, const char *nonce, int64_t *gateway_time)
{
    char status[4], when[21], want[2 * SHA256_LEN + 1];
    const char *t, *sig;
    size_t n;

    if (strncmp(text, "HTTP/1.", 7) || strlen(text) < 12 || strspn(text + 9, "0123456789") != 3)
        return -1;
    memcpy(status, text + 9, 3);
    status[3] = 0;
    t = header(text, "X-Litemon-Time");
    sig = header(text, "X-Litemon-Signature");
    if (!t || !sig || strspn(sig, "0123456789abcdef") != 2 * SHA256_LEN)
        return -1;
    n = strspn(t, "0123456789");
    if (!n || n >= sizeof when)
        return -1;
    memcpy(when, t, n);
    when[n] = 0;
    sign(c, want, 4, "litemon-reply-v1", status, nonce, when);
    if (!equal_ct(want, sig, 2 * SHA256_LEN))
        return -1;
    *gateway_time = strtoll(when, NULL, 10);
    return atoi(status);
}

/* 复制一个字段，其他字符换成连字符，保证请求头中没有空格与换行。 */
static void copy_token(char *out, size_t size, const char *in)
{
    static const char allowed[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._+-";
    size_t i;

    for (i = 0; in[i] && i < size - 1; i++)
        out[i] = strchr(allowed, in[i]) ? in[i] : '-';
    if (!i)
        out[i++] = '-';
    out[i] = 0;
}

int report_request(const struct config *c, const struct record *r, uint64_t now_ms, int64_t offset, char *nonce, char *out, size_t size)
{
    char body[640], when[24], sig[2 * SHA256_LEN + 1], probe[96], probe_sig[2 * SHA256_LEN + 1];
    char extra[384], extra_sig[2 * SHA256_LEN + 1], release[65], hardware[65], kernel[33], machine[17];
    int n;

    if (report_encode(c, r, now_ms, body, sizeof body) < 0 || extra_encode(r, extra, sizeof extra) < 0)
        return -1;
    random_hex(nonce, 8);
    snprintf(when, sizeof when, "%lld", (long long)time(NULL) + (long long)offset);
    sign(c, sig, 5, "litemon-report-v1", c->device_id, when, nonce, body);
    /* 版本与平台、附加指标分别放在单独签名的请求头中。旧网关拒绝报文里的未知字段，但会忽略未知请求头。 */
    read_system(release, hardware);
    copy_token(kernel, sizeof kernel, release);
    copy_token(machine, sizeof machine, hardware);
    snprintf(probe, sizeof probe, VERSION " " ABI " %s %s", kernel, machine);
    sign(c, probe_sig, 4, "litemon-probe-v1", c->device_id, nonce, probe);
    sign(c, extra_sig, 4, "litemon-extra-v1", c->device_id, nonce, extra);
    n = snprintf(out, size,
                 "POST /v1/report HTTP/1.1\r\nHost: litemon-gateway\r\nContent-Type: application/json\r\n"
                 "Content-Length: %u\r\nConnection: close\r\nX-Litemon-Device: %s\r\nX-Litemon-Time: %s\r\n"
                 "X-Litemon-Nonce: %s\r\nX-Litemon-Signature: %s\r\nX-Litemon-Probe: %s\r\nX-Litemon-Probe-Signature: %s\r\n"
                 "X-Litemon-Extra: %s\r\nX-Litemon-Extra-Signature: %s\r\n\r\n%s",
                 (unsigned)strlen(body), c->device_id, when, nonce, sig, probe, probe_sig, extra, extra_sig, body);
    return n < 0 || (size_t)n >= size ? -1 : n;
}

enum send_result report_send(const struct config *c, const struct record *r, uint64_t now_ms, int64_t *offset, int *status)
{
    char req[1920], reply[768], nonce[17];
    int64_t gateway_time;
    int n, code;

    *status = 0;
    n = report_request(c, r, now_ms, *offset, nonce, req, sizeof req);
    if (n < 0 || exchange(c, req, (size_t)n, reply, sizeof reply) < 0)
        return SEND_FAILED;
    code = reply_parse(c, reply, nonce, &gateway_time);
    if (code < 0) {
        /* 编号或密钥不匹配时网关无法签名。该应答不可信，只用于日志提示，不影响重试。 */
        if (!strncmp(reply, "HTTP/1.1 401", 12))
            *status = 401;
        return SEND_FAILED;
    }
    *status = code;
    *offset = gateway_time - (int64_t)time(NULL);
    if (code == 200)
        return SEND_OK;
    return code == 409 ? SEND_RESYNC : code == 429 || code >= 500 ? SEND_FAILED : SEND_REJECTED;
}
