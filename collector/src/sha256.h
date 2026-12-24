/* SHA-256 与 HMAC-SHA256，仅用于报文签名。 */
#ifndef LITEMON_SHA256_H
#define LITEMON_SHA256_H

#include <stddef.h>
#include <stdint.h>

#define SHA256_LEN 32

struct sha256 {
    uint32_t h[8];
    uint64_t len;
    unsigned char buf[64];
};

void sha256_init(struct sha256 *s);
void sha256_update(struct sha256 *s, const void *data, size_t len);
void sha256_final(struct sha256 *s, unsigned char out[SHA256_LEN]);

struct hmac {
    struct sha256 inner, outer;
};

void hmac_init(struct hmac *m, const void *key, size_t len);
void hmac_update(struct hmac *m, const void *data, size_t len);
void hmac_final(struct hmac *m, unsigned char out[SHA256_LEN]);

/* 固定时间比较，相等返回 1。 */
int equal_ct(const void *a, const void *b, size_t len);

#endif
