import i18n from "i18next";
import { describe, expect, it } from "vitest";
import { describeNode } from "@/features/servers/node-state";
import {
	ALL_GROUPS,
	type Filters,
	selectAttention,
	selectNodes,
} from "@/features/servers/selectors";
import { expireNode } from "@/hooks/use-monitoring";
import type { Node } from "@/types/api";

const NOW = Date.parse("2026-01-01T00:10:00Z");
const node = (id: string, patch: Partial<Node> = {}): Node => ({
	id,
	name: id,
	state: "online",
	intervalSec: 60,
	asOf: "2026-01-01T00:09:40Z",
	cpuPct: 1,
	memPct: 1,
	memEstimated: false,
	diskPct: 1,
	diskState: "ok",
	diskMount: "/data",
	diskAvailBytes: 1,
	rxBps: 1,
	txBps: 1,
	uptimeSec: 90_000,
	groups: [{ id: "1", name: "旧固件" }],
	capabilities: ["cpu"],
	maintenance: false,
	stale: false,
	...patch,
});
const base: Filters = {
	group: ALL_GROUPS,
	query: "",
	status: "all",
	country: "",
	sortType: "default",
	sortOrder: "desc",
};
const pick = (nodes: Node[], filters: Partial<Filters>) =>
	selectNodes(
		nodes,
		{ ...base, ...filters },
		new Intl.Collator("zh-CN", { numeric: true }),
	);
const ids = (nodes: Node[], filters: Partial<Filters>) =>
	pick(nodes, filters).nodes.map((item) => item.id);

describe("列表筛选", () => {
	it("按分组、别名、编号和状态筛选，概览只随分组变化", () => {
		const nodes = [
			node("a", { name: "Router 东区" }),
			node("b", { state: "offline", rxBps: null, txBps: null }),
			node("c", { groups: [{ id: "2", name: "VPS" }] }),
		];
		expect(ids(nodes, { query: " router " })).toEqual(["a"]);
		expect(ids(nodes, { query: "C" })).toEqual(["c"]);
		expect(ids(nodes, { status: "offline" })).toEqual(["b"]);
		const { overview } = pick(nodes, { group: "旧固件", query: "无匹配" });
		expect(overview).toMatchObject({ total: 2, upload: 1, download: 1 });
		expect(overview.counts.offline).toBe(1);
	});

	it("没有速率数据时合计为未知", () => {
		expect(pick([node("a", { rxBps: null })], {}).overview.download).toBeNull();
	});

	it("未知值在升序与降序中都排最后", () => {
		const nodes = [
			node("x", { cpuPct: null }),
			node("lo", { cpuPct: 5 }),
			node("hi", { cpuPct: 90 }),
		];
		expect(ids(nodes, { sortType: "cpu" })).toEqual(["hi", "lo", "x"]);
		expect(ids(nodes, { sortType: "cpu", sortOrder: "asc" })).toEqual([
			"lo",
			"hi",
			"x",
		]);
	});

	it("名称按数字大小排序，默认排列把失联放在后面", () => {
		const nodes = [node("终端 10", { state: "offline" }), node("终端 2")];
		expect(ids(nodes, { sortType: "name", sortOrder: "asc" })).toEqual([
			"终端 2",
			"终端 10",
		]);
		expect(ids(nodes, {})).toEqual(["终端 2", "终端 10"]);
	});

	it("需要关注的设备：先失联，再按占用排序，不含维护中的设备", () => {
		const items = selectAttention([
			node("m", { memPct: 95 }),
			node("d1", { diskPct: 91 }),
			node("d2", { diskPct: 99 }),
			node("off", { state: "offline" }),
			node("fix", { state: "offline", maintenance: true }),
		]);
		expect(items.map((item) => item.node.id)).toEqual(["off", "d2", "d1", "m"]);
	});
});

it.each<[Partial<Node>, string]>([
	[{}, "正常 · 运行 1 天"],
	[{ uptimeSec: null }, "正常"],
	[{ state: "delayed", asOf: "2026-01-01T00:07:30Z" }, "延迟 · 2 分钟前上报"],
	[{ state: "offline", maintenance: true, asOf: null }, "维护中 · 失联"],
	[{ state: "pending", asOf: null }, "待接入 · 等待首次上报"],
	[{ state: "reachable" }, "可达 · 仅检查网络"],
	[{ state: "source_error", asOf: null }, "采集异常"],
])("状态说明 %#", (patch, text) => {
	expect(describeNode(node("a", patch), NOW, i18n.t.bind(i18n))).toBe(text);
});

it("服务长时间不可达时旧状态变为采集异常，待接入不变", () => {
	expect(expireNode(node("a"))).toMatchObject({
		state: "source_error",
		stale: true,
	});
	expect(expireNode(node("a", { state: "pending" })).state).toBe("pending");
});
