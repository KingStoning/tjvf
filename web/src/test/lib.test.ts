import i18n from "i18next";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchNodes, fetchSession } from "@/lib/api";
import { errorText } from "@/lib/error-text";
import {
	formatBitRate,
	formatBytes,
	formatDuration,
	formatPercent,
	formatTick,
	formatTime,
} from "@/lib/format";
import { ApiError, requestJson } from "@/lib/http";
import { isChunkLoadError } from "@/lib/lazy-load-error";
import { lazyPage } from "@/lib/lazy-page";
import en from "@/locales/en-US.json";
import zh from "@/locales/zh-CN.json";

const t = i18n.t.bind(i18n);
const reply = (status: number, body: unknown) =>
	vi.stubGlobal(
		"fetch",
		vi.fn(async () => new Response(JSON.stringify(body), { status })),
	);
afterEach(() => vi.unstubAllGlobals);

describe("格式化", () => {
	it("未知值显示为 —，不显示为零", () => {
		expect(formatPercent(null)).toBe("—");
		expect(formatBitRate(null)).toBe("—");
		expect(formatBytes(null)).toBe("—");
		expect(formatDuration(null, t)).toBe("—");
		expect(formatPercent(0)).toBe("0.00%");
		expect(formatBitRate(0)).toBe("0b/s");
	});

	it.each([
		[999, "999b/s"],
		[1000, "1.00Kb/s"],
		[82_400, "82.4Kb/s"],
		[999_400, "999Kb/s"],
		[999_600, "1.00Mb/s"],
		[2.5e12, "2500Gb/s"],
	])("速率 %d 为 %s", (value, text) => {
		expect(formatBitRate(value)).toBe(text);
	});

	it.each([
		[512, "512 B"],
		[1024, "1.00 KiB"],
		[7_340_032, "7.00 MiB"],
	])("容量 %d 为 %s", (value, text) => {
		expect(formatBytes(value)).toBe(text);
	});

	it("时长取最大的一到两个单位", () => {
		expect(formatDuration(30, t)).toBe("不到 1 分钟");
		expect(formatDuration(-5, t)).toBe("不到 1 分钟");
		expect(formatDuration(93_784, t)).toBe("1 天");
		expect(formatDuration(93_784, t, 2)).toBe("1 天 2 小时");
		// 1 天零 5 分钟不写成“1 天 5 分钟”。
		expect(formatDuration(86_700, t, 2)).toBe("1 天");
	});

	it("同一天只显示时刻", () => {
		const time = new Date(2026, 0, 2, 3, 4, 5).getTime();
		expect(formatTime(time, time + 1000)).toBe("03:04:05");
		expect(formatTime(time)).toBe("2026-01-02 03:04:05");
		expect(formatTick(time, 3_600_000)).toBe("03:04");
		expect(formatTick(time, 7 * 86_400_000)).toBe("01-02");
	});
});

describe("接口", () => {
	it("读取错误码与说明", async () => {
		reply(429, { error: { code: "rate_limited", message: "查询过于频繁" } });
		const error = await requestJson("/x").catch((e) => e);
		expect(error).toMatchObject({ status: 429, code: "rate_limited" });
		expect(errorText(error, t)).toBe("查询过于频繁");
		expect(errorText(new TypeError("x"), t)).toContain("无法连接");
	});

	it("非 JSON 响应按状态码报错", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(async () => new Response("<html>", { status: 502 })),
		);
		await expect(requestJson("/x")).rejects.toEqual(
			new ApiError("HTTP 502", 502),
		);
	});

	it("未登录返回 null，服务故障不当作未登录", async () => {
		reply(401, { error: { code: "unauthenticated", message: "" } });
		expect(await fetchSession()).toBeNull();
		reply(503, {});
		await expect(fetchSession()).rejects.toMatchObject({ status: 503 });
	});

	it("翻页读取并按编号去重", async () => {
		const pages = [
			{ items: [{ id: "a" }, { id: "b", v: 1 }], nextCursor: "c/1" },
			{ items: [{ id: "b", v: 2 }], nextCursor: null },
		];
		const fetch = vi.fn(async (_url: string) =>
			Response.json(pages[fetch.mock.calls.length - 1]),
		);
		vi.stubGlobal("fetch", fetch);
		expect((await fetchNodes()).items).toEqual([
			{ id: "a" },
			{ id: "b", v: 2 },
		]);
		expect(fetch.mock.calls[1][0]).toContain("cursor=c%2F1");
	});
});

it("页面加载失败后可以重试，成功后直接渲染", async () => {
	const Page = () => null;
	const importer = vi
		.fn()
		.mockRejectedValueOnce(
			new Error("Failed to fetch dynamically imported module: x"),
		)
		.mockResolvedValue({ default: Page });
	const page = lazyPage(importer);
	expect(isChunkLoadError(await page.load().catch((e) => e))).toBe(true);
	expect(page.getLoaded()).toBeUndefined();
	await page.load();
	expect(page.getLoaded()).toBe(Page);
});

it("中英文文案的键一致", () => {
	const keys = (value: object, prefix = ""): string[] =>
		Object.entries(value).flatMap(([key, item]) =>
			typeof item === "object"
				? keys(item, `${prefix}${key}.`)
				: [prefix + key.replace(/_(one|other)$/, "")],
		);
	const shared = (value: object) =>
		[...new Set(keys(value))]
			// 服务端给出中文说明，只有英文需要按代码翻译。
			.filter((key) => !/^(error|reason)Code/.test(key))
			.sort();
	expect(shared(en)).toEqual(shared(zh));
});
