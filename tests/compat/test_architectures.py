"""架构一致性核对规则的测试。样例都是文本，不读取也不执行仓库中的脚本。"""
import unittest

import architectures as a

NAMES = list(a.EXPECTED)
MAKEFILE = "ZIG ?= zig\nTARGETS := {}\nrelease: $(TARGETS)\n"
GO = "var (\n\t// Architectures 是可选的架构。\n\tArchitectures = []string{{{}}}\n)\n"
SHELL = 'pack() {{\n\tcase "$arch" in {}) ;; *) die "架构无效" ;; esac\n}}\n'
DOCKER = "RUN make release \\\n && for a in {}; do install -Dm644 \"build/$a/litemon-collector\" \"/out/$a/litemon-collector\"; done\n"


def openapi(arch, response="            type: array\n            items:\n              type: string\n"):
    """与 docs/openapi.yaml 相同的层级，列表项与所属的键同级缩进。"""
    return ("openapi: 3.1.0\npaths:\n  /admin/assist/installs:\n    post:\n      requestBody:\n        content:\n          application/json:\n"
            "            schema:\n              type: object\n              required:\n              - kind\n              properties:\n"
            "                kind:\n                  type: string\n                  enum:\n                  - agent\n                  - collector\n"
            "                arch:\n" + arch +
            "      responses:\n        '201':\n          description: 成功\ncomponents:\n  schemas:\n    AssistOverview:\n      oneOf:\n      - type: object\n"
            "        properties:\n          architectures:\n" + response + "          mcpUrl:\n            type: string\n")


def enum(items, extra=("''",)):
    return "                  type: string\n                  enum:\n" + "".join(f"                  - {i}\n" for i in (*extra, *items))


def repo(names=NAMES, **override):
    """一套内容一致的样例文件，可替换其中的个别文件。"""
    files = {
        "collector/Makefile": MAKEFILE.format(" ".join(names)),
        "adapter/internal/identity/assist.go": GO.format(", ".join(f'"{n}"' for n in names)),
        "deploy/install/install.sh": SHELL.format(" | ".join(names)),
        "deploy/edge/Dockerfile": DOCKER.format(" ".join(names)),
        "docs/openapi.yaml": openapi(enum(names)),
    }
    files.update({k: v for k, v in override.items()})
    return files


def run(files):
    def read(path):
        if path not in files:
            raise FileNotFoundError(path)
        return files[path]
    rows = a.check(read)
    return {(path, what): (result, note) for path, what, result, note in rows}, a.exit_code(rows)


class Rules(unittest.TestCase):
    def outcome(self, path, text):
        rows, code = run(repo(**{path: text}))
        return next(v for (p, what), v in rows.items() if p == path), code

    def test_same_names(self):
        rows, code = run(repo())
        self.assertEqual(code, 0)
        self.assertEqual([r for r, _ in rows.values()], ["一致"] * 5 + ["无枚举约束"])

    def test_order_does_not_matter(self):
        rows, code = run(repo(names=NAMES[::-1]))
        self.assertEqual(code, 0)
        self.assertNotIn("不一致", [r for r, _ in rows.values()])

    def test_missing_one_names_the_file(self):
        for path, text in repo(names=NAMES[:-1]).items():
            with self.subTest(path):
                (result, note), code = self.outcome(path, text)
                self.assertEqual((result, note, code), ("不一致", f"缺失 {NAMES[-1]}", 1))

    def test_extra_one(self):
        (result, note), code = self.outcome("collector/Makefile", MAKEFILE.format(" ".join([*NAMES, "mips-soft"])))
        self.assertEqual((result, note, code), ("不一致", "多余 mips-soft", 1))

    def test_duplicate_is_reported_even_if_the_set_matches(self):
        for path, text in repo(names=[*NAMES, "aarch64"]).items():
            with self.subTest(path):
                (result, note), code = self.outcome(path, text)
                self.assertEqual((result, note, code), ("不一致", "重复 aarch64", 1))

    def test_all_differences_together(self):
        (_, note), _ = self.outcome("collector/Makefile", MAKEFILE.format("armv5te-soft armv5te-soft aarch64 riscv64"))
        self.assertEqual(note, "缺失 armv7a-hard、x86_64、sh4、sh4eb；多余 riscv64；重复 armv5te-soft")

    def test_changed_format_is_a_parse_failure_not_an_empty_list(self):
        changed = {
            "collector/Makefile": ("TARGETS += aarch64\n", "ARCHES := armv5te-soft\n", "TARGETS :=\n", "TARGETS := $(shell ls)\n",
                                   "TARGETS := aarch64\nTARGETS := x86_64\n", MAKEFILE.format(" ".join(NAMES)) + "TARGETS += mips-soft\n"),
            "adapter/internal/identity/assist.go": ("var Architectures = load()\n", GO.format(""), GO.format('"aarch64", other'),
                                                    'var Architectures = map[string]bool{"aarch64": true}\n'),
            "deploy/install/install.sh": ('[ "$arch" = aarch64 ] || die\n', SHELL.format("*"), SHELL.format('"$known"')),
            "deploy/edge/Dockerfile": ("RUN cp -r build/* /out\n", DOCKER.format("$(ls build)")),
            "docs/openapi.yaml": ("{}", openapi("                  $ref: '#/components/schemas/Arch'\n"), openapi(enum([], extra=("''",))),
                                  openapi("                  type: string\n                  enum: {a: b}\n"), openapi(enum(["ARM v5"]))),
        }
        for path, texts in changed.items():
            for text in texts:
                with self.subTest(path, text=text[:60]):
                    (result, note), code = self.outcome(path, text)
                    self.assertEqual((result, code), ("解析失败", 2))
                    self.assertTrue(note)

    def test_unreadable_file_is_a_parse_failure(self):
        files = repo()
        del files["deploy/install/install.sh"]
        rows, code = run(files)
        self.assertEqual((rows["deploy/install/install.sh", "安装脚本 --arch"][0], code), ("解析失败", 2))

    def test_equivalent_spellings_are_accepted(self):
        for path, text in {
            "collector/Makefile": "TARGETS = armv5te-soft armv7a-hard \\\n  aarch64 x86_64 sh4 sh4eb # 全部架构\n",
            "adapter/internal/identity/assist.go": 'var Architectures = []string{\n\t"armv5te-soft", // ARM926\n\t"armv7a-hard",\n\t"aarch64",\n\t"x86_64",\n\t"sh4",\n\t"sh4eb",\n}\n',
            "deploy/install/install.sh": SHELL.format("armv5te-soft|armv7a-hard|aarch64|x86_64|sh4|sh4eb"),
            "docs/openapi.yaml": openapi("                  type: string\n                  enum: ['', armv5te-soft, \"armv7a-hard\", aarch64, x86_64, sh4, sh4eb]\n"),
        }.items():
            with self.subTest(path):
                self.assertEqual(self.outcome(path, text)[0][0], "一致")

    def test_interface_without_enum_is_not_a_mismatch(self):
        (result, _), code = self.outcome("docs/openapi.yaml", openapi("                  type: string\n"))
        self.assertEqual((result, code), ("无枚举约束", 0))

    def test_response_enum_is_checked_once_defined(self):
        text = openapi(enum(NAMES), "            type: array\n            items:\n              type: string\n              enum:\n              - aarch64\n")
        rows, code = run(repo(**{"docs/openapi.yaml": text}))
        self.assertEqual((rows["docs/openapi.yaml", "接入概况的 architectures"], code), (("不一致", "缺失 armv5te-soft、armv7a-hard、x86_64、sh4、sh4eb"), 1))


class Repository(unittest.TestCase):
    def test_current_repository(self):
        rows = a.check(lambda path: (a.ROOT / path).read_text(encoding="utf-8"))
        self.assertEqual([r for r in rows if r[2] not in ("一致", "无枚举约束")], [])


if __name__ == "__main__":
    unittest.main()
