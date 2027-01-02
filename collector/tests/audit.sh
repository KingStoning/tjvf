#!/bin/sh
# 检查发布产物：体积、静态链接，以及不得出现的能力。
# 采集器不应能执行命令、监听端口、创建进程或写文件。
set -eu
dir=$1
shift
limit=1048576
banned='^(execve|execv|execl|execlp|execvp|execvpe|fexecve|posix_spawn|posix_spawnp|fork|vfork|clone|system|popen|bind|listen|accept|accept4|getaddrinfo|gethostbyname|res_query|malloc|dlopen|openpty|forkpty|ptrace|creat|mkstemp|rename|unlink|mkdir|fopen|syslog)$'
status=0
for abi in "$@"; do
    bin=$dir/$abi/litemon-collector
    size=$(wc -c < "$bin")
    kind=$(file -b "$bin")
    syms=$("${NM:-nm}" "$bin.debug")
    found=$(printf '%s\n' "$syms" | awk '$2 ~ /^[TtWw]$/ {print $3}' | grep -Ex "$banned" || true)
    result=通过
    [ "$size" -le "$limit" ] || result="体积超限"
    case $kind in *"statically linked"*stripped*) ;; *) result="链接方式不符" ;; esac
    case $abi in
        sh4)   case $kind in *"32-bit LSB"*"Renesas SH"*) ;; *) result="架构或端序不符" ;; esac ;;
        sh4eb) case $kind in *"32-bit MSB"*"Renesas SH"*) ;; *) result="架构或端序不符" ;; esac ;;
    esac
    [ -z "$found" ] || result="含禁用符号: $(echo $found)"
    [ "$result" = 通过 ] || status=1
    printf '%-14s %7s 字节  %s\n' "$abi" "$size" "$result"
done
exit $status
