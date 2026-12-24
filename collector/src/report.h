/* 报文：签名后单向提交到授权网关，并校验网关应答的签名。 */
#ifndef LITEMON_REPORT_H
#define LITEMON_REPORT_H

#include <stddef.h>
#include <stdint.h>

#include "config.h"
#include "sample.h"

enum send_result {
    SEND_OK = 0,      /* 网关已接受 */
    SEND_RESYNC = 1,  /* 时间偏差过大，已按网关时间校正，可立即重试 */
    SEND_REJECTED = 2, /* 网关拒绝：未授权、重复设备或字段无效 */
    SEND_FAILED = 3,  /* 连接失败、超时或应答不可信 */
};

/* 编码为 JSON，返回长度，空间不足返回 -1。 */
int report_encode(const struct config *c, const struct record *r, uint64_t now_ms, char *out, size_t size);

/* 发送一次。offset 是本机时钟与网关时钟的差，只保存在内存，不修改系统时间。
 * status 是网关的状态码，没有收到可识别的应答时为 0。 */
enum send_result report_send(const struct config *c, const struct record *r, uint64_t now_ms, int64_t *offset, int *status);

/* 解析并校验应答，成功返回 HTTP 状态码，签名无效返回 -1。 */
int reply_parse(const struct config *c, char *text, const char *nonce, int64_t *gateway_time);

void random_bytes(void *out, size_t len);

#endif
