import { describe, expect, it } from "vitest";
import {
	lastSample,
	nearestSample,
	niceCeil,
	timeTicks,
	toCurve,
	toRows,
} from "@/features/server-detail/series";
import type { HistoryPoint, HistorySeries } from "@/types/api";

const series = (points: HistoryPoint[]): HistorySeries => ({
	metric: "txBps",
	unit: "bit/s",
	intervalSec: 60,
	downsampled: false,
	points,
});
const MIN = 60_000;

describe("曲线", () => {
	const curve = toCurve(
		series([
			[4 * MIN, 10],
			[5 * MIN, 20],
			[7 * MIN, null],
			[9 * MIN, 5],
		]),
		[0, 10 * MIN],
	);

	it("识别开头与中间的缺口，末尾不足阈值不算", () => {
		expect(curve.gaps).toEqual([
			[0, 4 * MIN],
			[5 * MIN, 9 * MIN],
		]);
		expect(curve.segments).toHaveLength(2);
		expect(lastSample(curve)).toEqual([9 * MIN, 5]);
	});

	it("没有数据时整段为缺口", () => {
		const empty = toCurve(series([]), [0, 10 * MIN]);
		expect(empty.gaps).toEqual([[0, 10 * MIN]]);
		expect(lastSample(empty)).toBeNull();
		expect(nearestSample(empty, 5 * MIN)).toBeNull();
	});

	it("读数取真实采样，缺口内没有读数", () => {
		expect(nearestSample(curve, 4.4 * MIN)).toEqual([4 * MIN, 10]);
		expect(nearestSample(curve, 7 * MIN)).toBeNull();
	});

	it("两条曲线采样时刻不同时不产生虚假断点", () => {
		const other = {
			...toCurve(
				series([
					[4 * MIN, 0],
					[6 * MIN, 100],
				]),
				[4 * MIN, 6 * MIN],
			),
			metric: "rxBps" as const,
		};
		const rows = toRows([curve, other]);
		expect(rows.find((row) => row.time === 5 * MIN)).toEqual({
			time: 5 * MIN,
			txBps: 20,
			rxBps: 50,
		});
		expect(rows.find((row) => row.time === 7 * MIN)?.txBps).toBeNull();
	});
});

it("刻度落在本地整点且数量有限", () => {
	const to = new Date(2026, 0, 8, 12, 34).getTime();
	for (const hours of [1, 24, 168, 720]) {
		const ticks = timeTicks([to - hours * 3_600_000, to]);
		expect(ticks.length).toBeGreaterThanOrEqual(3);
		expect(ticks.length).toBeLessThanOrEqual(5);
		expect(new Date(ticks[0]).getMinutes() % 15).toBe(0);
	}
});

it.each([
	[0, 1000],
	[1001, 2000],
	[4_200_000, 5_000_000],
	[7_000_000, 10_000_000],
])("坐标上限 %d 取 %d", (max, expected) => {
	expect(niceCeil(max)).toBe(expected);
});
