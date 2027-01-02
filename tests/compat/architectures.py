#!/usr/bin/env python3
"""核对各处登记的旧机采集器架构是否一致。只解析文本，不执行任何脚本，只用标准库。

用法（在仓库根目录执行）：
  python3 tests/compat/architectures.py             核对当前仓库
  python3 -m unittest discover -s tests/compat -v   核对规则本身的测试

退出码：0 一致，1 名单不一致，2 有文件无法解析。无法解析时单独报告，不当作空名单。
"""
import pathlib
import re
import sys
from collections import Counter

ROOT = pathlib.Path(__file__).resolve().parents[2]
EXPECTED = ("armv5te-soft", "armv7a-hard", "aarch64", "x86_64", "sh4", "sh4eb")
NAME = re.compile(r"[a-z][a-z0-9_]*(?:-[a-z0-9]+)*")


class ParseError(Exception):
    """文件格式与预期不同，无法得出名单。"""


def names(items, what):
    items = list(items)
    if not items:
        raise ParseError(f"{what}为空")
    if bad := [i for i in items if not NAME.fullmatch(i)]:
        raise ParseError(f"{what}含有无法识别的内容 {bad}")
    return items


def only(found, what):
    if len(found) != 1:
        raise ParseError(f"应有一处{what}，实际找到 {len(found)} 处")
    return found[0]


def from_makefile(text):
    text = text.replace("\\\n", " ")
    if re.search(r"^TARGETS\s*\+=", text, re.M):
        raise ParseError("TARGETS 被追加，无法只凭一处得出名单")
    body = only(re.findall(r"^TARGETS[ \t]*[:?]?=(.*)$", text, re.M), " TARGETS 赋值")
    return names(body.split("#")[0].split(), "TARGETS ")


def from_go(text):
    body = only(re.findall(r"\bArchitectures\s*=\s*\[\]string\{(.*?)\}", text, re.S), " Architectures 字符串列表")
    body = re.sub(r"//[^\n]*", "", body)
    if rest := re.sub(r'"[^"\\\n]*"', "", body).strip(", \t\r\n"):
        raise ParseError(f"Architectures 含有字符串以外的内容 {rest!r}")
    return names(re.findall(r'"([^"\\\n]*)"', body), "Architectures ")


def from_install_script(text):
    body = only(re.findall(r'case "\$arch" in\s*\(?([^)]*)\)', text), " $arch 判断")
    return names((w.strip() for w in body.split("|")), "--arch 可选值")


def from_dockerfile(text):
    body = only(re.findall(r"for \w+ in ([^;\n]*);[^\n]*litemon-collector", text), "打包采集器的循环")
    return names(body.split(), "打包的架构")


def descend(lines, path):
    """按缩进逐级定位 YAML 映射的键，返回该键的行内值与下属各行。只支持本仓库接口定义使用的写法。"""
    inline = ""
    for depth, key in enumerate(path):
        lines = [line for line in lines if line.strip() and not line.lstrip().startswith("#")]
        if not lines:
            raise ParseError(f"{' › '.join(path[:depth])} 下没有内容")
        indent = min(len(line) - len(line.lstrip()) for line in lines)
        at = [i for i, line in enumerate(lines) if re.match(rf" {{{indent}}}{re.escape(key)}:(?:\s|$)", line)]
        if len(at) != 1:
            raise ParseError(f"{' › '.join(path[:depth + 1])} 应出现一次，实际 {len(at)} 次")
        inline = lines[at[0]].strip()[len(key) + 1:].strip()
        block = []
        for line in lines[at[0] + 1:]:
            deeper = len(line) - len(line.lstrip())
            # 列表项可以与所属的键同级缩进。
            if deeper < indent or (deeper == indent and not line.lstrip().startswith("- ")):
                break
            block.append(line)
        lines = block
    return inline, lines


def from_openapi(text, path):
    """返回 path 处的枚举，没有规定枚举时返回 None。空字符串表示不填写，不是架构。"""
    _, block = descend(text.splitlines(), path)
    keys = {m[1] for line in block if (m := re.match(r"\s*(?:- )?(\w+):", line))}
    if "type" not in keys:
        raise ParseError(f"{path[-1]} 没有 type，格式与预期不同")
    if "enum" not in keys:
        return None
    parent = [] if "items" not in keys else ["items"]
    inline, items = descend(block, [*parent, "enum"])
    if inline:
        if not (inline.startswith("[") and inline.endswith("]")):
            raise ParseError(f"无法识别的枚举写法 {inline!r}")
        values = [v.strip() for v in inline[1:-1].split(",")]
    else:
        values = []
        for line in items:
            if not (m := re.fullmatch(r"\s*- (.*?)\s*", line)):
                raise ParseError(f"无法识别的枚举项 {line.strip()!r}")
            values.append(m[1])
    values = [v[1:-1] if len(v) > 1 and v[0] == v[-1] and v[0] in "'\"" else v for v in values]
    return names((v for v in values if v), f"{path[-1]} 的枚举")


REQUEST = ["paths", "/admin/assist/installs", "post", "requestBody", "content", "application/json", "schema", "properties", "arch"]


def response_enum(text):
    """接入概况返回的 architectures。它在 oneOf 之中，按所在的唯一位置截取。"""
    lines = text.splitlines()
    at = [i for i, line in enumerate(lines) if re.fullmatch(r"\s+architectures:", line)]
    start = only(at, " architectures 字段")
    indent = len(lines[start]) - len(lines[start].lstrip())
    block = [lines[start].strip()]
    for line in lines[start + 1:]:
        if line.strip() and len(line) - len(line.lstrip()) <= indent:
            break
        block.append(line[indent:])
    return from_openapi("\n".join(block), ["architectures"])


SOURCES = (
    ("collector/Makefile", "构建目标 TARGETS", from_makefile),
    ("adapter/internal/identity/assist.go", "面板可选架构", from_go),
    ("deploy/install/install.sh", "安装脚本 --arch", from_install_script),
    ("deploy/edge/Dockerfile", "入口镜像打包的产物", from_dockerfile),
    ("docs/openapi.yaml", "生成安装命令的 arch", lambda text: from_openapi(text, REQUEST)),
    ("docs/openapi.yaml", "接入概况的 architectures", response_enum),
)


def compare(found, expected=EXPECTED):
    """比较集合，与顺序无关。"""
    count = Counter(found)
    return {"缺失": [e for e in expected if e not in count], "多余": sorted(set(count) - set(expected)),
            "重复": sorted(n for n, c in count.items() if c > 1)}


def check(read, sources=SOURCES, expected=EXPECTED):
    """逐个来源核对，返回 (文件, 位置, 结论, 说明)。read 按路径返回文本。"""
    rows = []
    for path, what, parse in sources:
        try:
            found = parse(read(path))
        except (ParseError, OSError, UnicodeDecodeError) as e:
            rows.append((path, what, "解析失败", str(e)))
            continue
        if found is None:
            rows.append((path, what, "无枚举约束", "接口只规定了类型，没有规定可选值"))
            continue
        diff = {k: v for k, v in compare(found, expected).items() if v}
        rows.append((path, what, "不一致" if diff else "一致", "；".join(f"{k} {'、'.join(v)}" for k, v in diff.items())))
    return rows


def exit_code(rows):
    results = {r[2] for r in rows}
    return 2 if "解析失败" in results else 1 if "不一致" in results else 0


def main():
    rows = check(lambda path: (ROOT / path).read_text(encoding="utf-8"))
    print("预期架构：" + "、".join(EXPECTED))
    for path, what, result, note in rows:
        print(f"{result}  {path}（{what}）" + (f"：{note}" if note else ""))
    return exit_code(rows)


if __name__ == "__main__":
    sys.exit(main())
