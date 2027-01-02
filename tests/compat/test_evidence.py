"""证据表核对规则的测试。样例以 demo- 开头，内容是模拟的。"""
import json
import pathlib
import subprocess
import sys
import unittest

import evidence as e

SAMPLES = pathlib.Path(__file__).with_name("samples")
REPORT = json.loads((SAMPLES / "demo-simulation.json").read_text(encoding="utf-8"))
GOOD, WRONG_TARGET = e.load((SAMPLES / "demo-evidence.csv").read_text(encoding="utf-8"))


def review(*rows, report=REPORT):
    def read(path):
        if path != "tests/compat/samples/demo-simulation.json":
            raise FileNotFoundError(path)
        return json.dumps(report)
    return e.review(rows, read)


def official(row, **change):
    """去掉 demo- 前缀，使该行参与统计。"""
    return {**row, "case_id": row["case_id"].removeprefix("demo-"), **change}


class VersionRules(unittest.TestCase):
    def test_wrong_busybox_is_a_mismatch_and_never_a_pass(self):
        [(_, actual, note, problems)] = review(official(WRONG_TARGET))
        self.assertEqual((actual, note), ("mismatch", "目标 busybox 1.24.2，日志为 1.18.4"))
        self.assertTrue(problems, "登记为通过而证据不符时必须报告问题")
        self.assertEqual(e.summarize(review(official(WRONG_TARGET)))["simulation"], (0, 0, 1))

    def test_matching_target_counts(self):
        [(_, actual, _, problems)] = review(official(GOOD))
        self.assertEqual((actual, problems), ("pass", []))
        self.assertEqual(e.summarize(review(official(GOOD), official(WRONG_TARGET)))["simulation"], (1, 1, 1))

    def test_other_targets_are_checked_too(self):
        for change, text in (({"kernel": "2.6.39"}, "kernel 2.6.39"), ({"ram_mib": "256"}, "ram_mib 256"), ({"kernel": "4.1"}, "kernel 4.1，")):
            with self.subTest(change):
                [(_, actual, note, _)] = review(official(GOOD, **change))
                self.assertEqual(actual, "mismatch")
                self.assertIn(text, note)

    def test_unobserved_value_is_not_evidence(self):
        report = json.loads(json.dumps(REPORT))
        for r in report["results"]:
            r["observed"]["busybox"] = "unknown"
        self.assertEqual(review(official(GOOD), report=report)[0][1], "mismatch")

    def test_unknown_target_claims_nothing_about_that_field(self):
        [(row, actual, _, problems)] = review(official(GOOD, busybox="unknown"))
        self.assertEqual((actual, problems), ("pass", []))
        self.assertIn("busybox", e.unknown_fields(row))


    def test_report_says_so_in_words(self):
        """命令行必须出现“版本不匹配”四个字，并以非零状态退出。"""
        out = subprocess.run([sys.executable, SAMPLES.with_name("evidence.py"), SAMPLES / "demo-evidence.csv"], capture_output=True, text=True)
        self.assertIn("版本不匹配  demo-target-1.24.2", out.stdout)
        self.assertIn("系统仿真：通过 0 / 实际执行 0，未执行 0", out.stdout)
        self.assertEqual(out.returncode, 1)


class EvidenceRules(unittest.TestCase):
    def outcome(self, row, report=REPORT):
        [(_, actual, note, problems)] = review(row, report=report)
        return actual, note, problems

    def test_demo_rows_are_not_counted(self):
        self.assertEqual(e.summarize(review(GOOD, WRONG_TARGET))["simulation"], (0, 0, 0))

    def test_one_failure_fails_the_row(self):
        report = json.loads(json.dumps(REPORT))
        report["results"][1]["result"] = "fail"
        actual, note, problems = self.outcome(official(GOOD), report)
        self.assertEqual(actual, "fail")
        self.assertIn("demo-410-reboot", note)
        self.assertTrue(problems)
        self.assertEqual(self.outcome(official(GOOD, result="fail"), report)[2], [])

    def test_other_commit_or_artifact_is_not_evidence(self):
        self.assertEqual(self.outcome(official(GOOD, commit="1111111"))[0], "unreviewed")
        self.assertEqual(self.outcome(official(GOOD, artifact_digest="1" * 64))[0], "unreviewed")
        self.assertEqual(self.outcome(official(GOOD), {**REPORT, "commit": REPORT["commit"] + "-dirty"})[0], "unreviewed")

    def test_missing_log_or_record(self):
        self.assertEqual(self.outcome(official(GOOD, evidence="docs/evidence/none.json#demo-410"))[0], "unreviewed")
        self.assertEqual(self.outcome(official(GOOD, evidence="tests/compat/samples/demo-simulation.json#demo-2639"))[0], "unreviewed")
        self.assertEqual(self.outcome(official(GOOD, evidence="tests/compat/samples/demo-simulation.json"))[0], "unreviewed")

    def test_selector_does_not_match_partial_names(self):
        self.assertEqual(self.outcome(official(GOOD, evidence="tests/compat/samples/demo-simulation.json#demo-41"))[0], "unreviewed")

    def test_pending_results_are_listed_separately(self):
        rows = [official(GOOD, case_id=f"x{i}", result=r) for i, r in enumerate(e.PENDING)]
        self.assertEqual(e.summarize(review(*rows))["simulation"], (0, 0, len(e.PENDING)))

    def test_container_and_device_are_separate(self):
        s = e.summarize(review(official(GOOD, test_type="container"), official(GOOD, case_id="b", test_type="device", result="blocked")))
        self.assertEqual((s["container"], s["simulation"], s["device"]), ((1, 1, 0), (0, 0, 0), (0, 0, 1)))


class FieldRules(unittest.TestCase):
    def problems(self, **change):
        return e.field_problems({**GOOD, **change})

    def test_valid_row(self):
        self.assertEqual(self.problems(), [])

    def test_contradictions(self):
        for change, text in (
            ({"cpu": "AArch64", "abi": "aarch64"}, "aarch64 是 64 位"), ({"endian": "big"}, "little 端序"), ({"cpu": "x86_64"}, "不能在 x86_64 上运行"),
            ({"cpu": "ARMv5TE", "abi": "armv7a-hard"}, "不能在 ARMv5TE 上运行"), ({"cpu": "RV64", "abi": "unknown"}, "RV64 不能运行 32 位"),
            ({"cpu": "SH-4", "abi": "sh4", "endian": "big"}, "little 端序"), ({"cpu": "SH-4", "abi": "sh4eb", "endian": "little"}, "big 端序"),
            ({"cpu": "SH-4", "abi": "sh4", "userspace_bits": "64"}, "SH-4 不能运行 64 位"),
            ({"os": "alpine 3.25", "libc": "glibc 2.39"}, "alpine 3.25 使用 musl"), ({"abi": "mips-soft"}, "没有定义构建目标"), ({"cpu": "sam9"}, "不认识的指令集"),
        ):
            with self.subTest(change):
                self.assertTrue(any(text in p for p in self.problems(**change)), self.problems(**change))

    def test_sh4_variants_are_valid(self):
        for change in ({"cpu": "SH-4", "abi": "sh4", "endian": "little"}, {"cpu": "SH-4A", "abi": "sh4eb", "endian": "big"}):
            with self.subTest(change):
                self.assertEqual(self.problems(**change), [])

    def test_mips_endianness_stays_unknown_until_confirmed(self):
        row = {**GOOD, "cpu": "MIPS32", "abi": "unknown", "endian": "unknown", "result": "blocked"}
        self.assertEqual(e.field_problems(row), [])
        self.assertIn("endian", e.unknown_fields(row))

    def test_unknown_has_one_spelling(self):
        for value in ("", "N/A", "?", "未知", "none"):
            with self.subTest(value):
                self.assertTrue(self.problems(libc=value))

    def test_sensitive_content(self):
        for text in ("网关 203.0.113.7", "00:11:22:33:44:55", "lmk_0123abcd", "key=abc", "a" * 64):
            with self.subTest(text):
                self.assertTrue(any("疑似" in p for p in self.problems(notes=text)))
        self.assertEqual(self.problems(kernel="2.6.39.4", notes="BusyBox 1.24.2，共 12 项"), [])

    def test_table_format(self):
        header = ",".join(e.FIELDS)
        for text in ("", "\ufeff" + header + "\n", header.replace("abi,", "") + "\n", header + "\na,b\n"):
            with self.subTest(text[:20]), self.assertRaises(ValueError):
                e.load(text)

    def test_duplicate_case_id(self):
        self.assertIn("case_id 重复", review(GOOD, GOOD)[1][3])


class Repository(unittest.TestCase):
    def setUp(self):
        self.reviewed = e.review(e.load(e.CSV.read_text(encoding="utf-8")), lambda path: (e.ROOT / path).read_text(encoding="utf-8"))

    def test_every_claim_matches_its_evidence(self):
        self.assertEqual({row["case_id"]: problems for row, _, _, problems in self.reviewed if problems}, {})

    def test_document_shows_the_current_summary(self):
        self.assertIn(e.markdown(e.summarize(self.reviewed)), (e.ROOT / "docs/compatibility.md").read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
