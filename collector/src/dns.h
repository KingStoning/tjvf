/* 只查询 IPv4 地址的最小域名解析。不分配内存，不监听端口。 */
#ifndef LITEMON_DNS_H
#define LITEMON_DNS_H

#include <netinet/in.h>
#include <stddef.h>
#include <stdint.h>

#define DNS_QUERY_MAX 160

/* 生成查询报文，返回长度，域名无效返回 -1。 */
int dns_encode(const char *host, uint16_t id, unsigned char out[DNS_QUERY_MAX]);

/* 校验应答并取出第一个 A 记录。query 为原查询报文。成功返回 0。 */
int dns_parse(const unsigned char *reply, size_t len, const unsigned char *query, size_t query_len, struct in_addr *addr);

/* 从 resolv.conf 的内容中取出第 index 个域名服务器，没有则返回 -1。 */
int dns_server(const char *text, unsigned index, struct sockaddr_storage *out, socklen_t *out_len);

/* 解析域名。server 为空字符串时使用 /etc/resolv.conf。成功返回 0。 */
int dns_resolve(const char *host, const char *server, struct in_addr *addr);

#endif
