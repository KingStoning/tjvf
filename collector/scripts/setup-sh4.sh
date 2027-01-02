#!/bin/sh
# 准备经典 SH-4（小端 sh4 与大端 sh4eb）的静态 musl 交叉编译环境。
#
# 用法：collector/scripts/setup-sh4.sh <输出目录> [--cache <缓存目录>] [--clean-cache]
#
# 产物：<输出目录>/bin/sh4-litemon-cc 与 <输出目录>/bin/sh4eb-litemon-cc。
# 说明：
# - Zig/LLVM 不支持 SuperH（SH-4），因此使用 Bootlin GCC 工具链 + 源码重编 musl。
# - 两端序均以经典 SH-4（-m4）编译 musl 与目标代码，不生成 SH-4A 专用指令，
#   且与工具链自带 libgcc 的标准 SH-4 浮点 ABI 一致，兼容经典 SH-4（SH7750/SH7751/ST40）、SH-4A 及 Linux 2.4+ 内核。
set -eu

here=$(cd "$(dirname "$0")/.." && pwd)
manifest=$here/sh4-toolchain.txt

usage() {
	echo "用法: $0 <输出目录> [--cache <缓存目录>] [--clean-cache]" >&2
	exit 2
}

[ $# -ge 1 ] || usage
prefix=$1
shift
cache=''
clean_cache=0
while [ $# -gt 0 ]; do
	case "$1" in
	--cache)
		[ $# -ge 2 ] || usage
		cache=$2
		shift
		;;
	--clean-cache) clean_cache=1 ;;
	*) usage ;;
	esac
	shift
done

mkdir -p "$prefix"
prefix=$(cd "$prefix" && pwd)
[ -n "$cache" ] || cache=$prefix/cache
mkdir -p "$cache"
cache=$(cd "$cache" && pwd)

stamp=$(sha256sum "$manifest" "$0" | sha256sum | cut -d' ' -f1)
if [ -x "$prefix/bin/sh4-litemon-cc" ] && [ -x "$prefix/bin/sh4eb-litemon-cc" ] &&
	[ -f "$prefix/.manifest.sha256" ] && [ "$(cat "$prefix/.manifest.sha256")" = "$stamp" ]; then
	echo "SH-4 工具链已就绪：$prefix"
	exit 0
fi

entry() { # key field(2=url, 3=sha256)
	awk -v k="$1" -v f="$2" '!/^[[:space:]]*#/ && NF == 3 && $1 == k { print $f; exit }' "$manifest"
}

fetch() { # key -> prints archive path
	url=$(entry "$1" 2)
	want=$(entry "$1" 3)
	[ -n "$url" ] && [ -n "$want" ] || { echo "清单缺少 $1" >&2; exit 1; }
	file=$cache/${url##*/}
	if [ ! -f "$file" ]; then
		echo "下载 $url" >&2
		curl -fsSL --retry 3 --max-time 300 -o "$file.part" "$url"
		mv "$file.part" "$file"
	fi
	printf '%s  %s\n' "$want" "$file" | sha256sum -c - >&2
	printf '%s\n' "$file"
}

le_arc=$(fetch sh4-le)
be_arc=$(fetch sh4-be)
musl_arc=$(fetch musl)

le_dir=$prefix/sh4-le
be_dir=$prefix/sh4-be
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

echo "解压工具链与 musl 源码" >&2
rm -rf "$le_dir" "$be_dir" "$prefix/sysroot-sh4" "$prefix/sysroot-sh4eb" "$prefix/bin"
mkdir -p "$le_dir" "$be_dir" "$prefix/bin"
tar -xJf "$le_arc" --strip-components=1 -C "$le_dir"
tar -xJf "$be_arc" --strip-components=1 -C "$be_dir"
tar -xzf "$musl_arc" -C "$work"
musl_src=$(echo "$work"/musl-*)

jobs=$(nproc 2>/dev/null || echo 2)

echo "编译经典 SH-4 musl（小端 sh4）" >&2
mkdir -p "$work/build-le"
(
	cd "$work/build-le"
	"$musl_src/configure" --host=sh4-linux-musl --prefix="$prefix/sysroot-sh4" --disable-shared \
		CC="$le_dir/bin/sh4-linux-gcc -m4 -ml" \
		AR="$le_dir/bin/sh4-linux-ar" \
		RANLIB="$le_dir/bin/sh4-linux-ranlib" \
		CFLAGS="-Os" >/dev/null
	make -j"$jobs" install >/dev/null
)

echo "编译经典 SH-4 musl（大端 sh4eb）" >&2
mkdir -p "$work/build-be"
(
	cd "$work/build-be"
	"$musl_src/configure" --host=sh4eb-linux-musl --prefix="$prefix/sysroot-sh4eb" --disable-shared \
		CC="$le_dir/bin/sh4-linux-gcc -m4 -mb" \
		AR="$be_dir/bin/sh4aeb-linux-ar" \
		RANLIB="$be_dir/bin/sh4aeb-linux-ranlib" \
		CFLAGS="-Os" >/dev/null
	make -j"$jobs" install >/dev/null
)

gcc_inc=$("$le_dir/bin/sh4-linux-gcc" -print-file-name=include)

write_wrapper() { # name endian_flag linker strip_bin sysroot
	out=$prefix/bin/$1
	cat >"$out" <<EOF
#!/bin/sh
# 经典 SH-4（-m4 $2）静态 musl 包装编译器，由 setup-sh4.sh 生成。
set -eu
CC="$le_dir/bin/sh4-linux-gcc"
LD="$3"
STRIP="$4"
SYSROOT="$5"
GCC_INC="$gcc_inc"

tmp=\$(mktemp -d)
trap 'rm -rf "\$tmp"' EXIT

out=a.out
strip=0
compile_only=0
idx=0

# 分离编译参数、链接参数与源文件，避免 sh4eb 误用 sh4a 代码生成或预编译 libc。
set -- "\$@" --__END__
cflags=''
lflags=''
objs=''
srcs=''
quote() {
	printf "'%s'" "\$(printf '%s' "\$1" | sed "s/'/'\\\\''/g")"
}
add_c() { cflags="\$cflags \$(quote "\$1")"; }
add_l() { lflags="\$lflags \$(quote "\$1")"; }
add_s() { srcs="\$srcs \$(quote "\$1")"; }
add_o() { objs="\$objs \$(quote "\$1")"; }

while [ "\$1" != "--__END__" ]; do
	arg=\$1
	shift
	case "\$arg" in
	-o)
		out=\$1
		shift
		;;
	-o*)
		out=\${arg#-o}
		;;
	-s)
		strip=1
		;;
	-c)
		compile_only=1
		;;
	-I | -D | -U | -include | -isystem)
		add_c "\$arg"
		add_c "\$1"
		shift
		;;
	-L | -l | -T)
		add_l "\$arg"
		add_l "\$1"
		shift
		;;
	-static | -Wl,* | -L* | -l*)
		add_l "\$arg"
		;;
	*.c | *.S | *.s)
		add_s "\$arg"
		;;
	*.o | *.a)
		add_o "\$arg"
		;;
	*)
		add_c "\$arg"
		;;
	esac
done

if [ "\$compile_only" = 1 ]; then
	eval "exec \"\$CC\" -m4 $2 -nostdinc -isystem \"\$SYSROOT/include\" -isystem \"\$GCC_INC\" \$cflags -c \$srcs -o \"\$out\""
fi

eval "set -- \$srcs"
for src in "\$@"; do
	idx=\$((idx + 1))
	obj=\$tmp/obj_\$idx.o
	eval "\"\$CC\" -m4 $2 -nostdinc -isystem \"\$SYSROOT/include\" -isystem \"\$GCC_INC\" \$cflags -c \"\$src\" -o \"\$obj\""
	add_o "\$obj"
done

eval "\"\$LD\" -nostdlib \$lflags -o \"\$out\" \"\$SYSROOT/lib/crt1.o\" \"\$SYSROOT/lib/crti.o\" \$objs -L\"\$SYSROOT/lib\" -lc -lgcc \"\$SYSROOT/lib/crtn.o\""
if [ "\$strip" = 1 ]; then
	"\$STRIP" -s "\$out"
fi
EOF
	chmod 755 "$out"
}

write_wrapper sh4-litemon-cc -ml "$le_dir/bin/sh4-linux-gcc" "$le_dir/bin/sh4-linux-strip" "$prefix/sysroot-sh4"
write_wrapper sh4eb-litemon-cc -mb "$be_dir/bin/sh4aeb-linux-gcc" "$be_dir/bin/sh4aeb-linux-strip" "$prefix/sysroot-sh4eb"

if [ "$clean_cache" = 1 ]; then
	rm -f "$le_arc" "$be_arc" "$musl_arc"
fi
printf '%s\n' "$stamp" >"$prefix/.manifest.sha256"
echo "SH-4 工具链已就绪：$prefix/bin/sh4-litemon-cc、$prefix/bin/sh4eb-litemon-cc" >&2
