import type { History, HistoryMetric, HistorySeries } from "@/types/api";

export type TimeSpan = [from: number, to: number];
export type Sample = [time: number, value: number];

/** 一条曲线及其在当前时间范围内的连续段与缺口。 */
export interface Curve {
	metric: HistoryMetric;
	intervalSec: number;
	downsampled: boolean;
	segments: Sample[][];
	gaps: TimeSpan[];
}

/** 与服务端判定断点的间隔一致：2.5 个采样周期。 */
const GAP_FACTOR = 2500;

export function toCurve(series: HistorySeries, [from, to]: TimeSpan): Curve {
	const segments: Sample[][] = [];
	let current: Sample[] = [];
	for (const [time, value] of series.points) {
		if (value !== null) {
			if (current.length === 0) segments.push(current);
			current.push([time, value]);
		} else {
			current = [];
		}
	}
	const gaps: TimeSpan[] = [];
	const tolerance = series.intervalSec * GAP_FACTOR;
	let last = from;
	segments.forEach((segment, index) => {
		const start = segment[0][0];
		// 时间范围两端允许有不足一个断点阈值的空白。
		if (index > 0 || start - from > tolerance) gaps.push([last, start]);
		last = segment[segment.length - 1][0];
	});
	if (to - last > tolerance) gaps.push([last, to]);
	return {
		metric: series.metric,
		intervalSec: series.intervalSec,
		downsampled: series.downsampled,
		segments,
		gaps,
	};
}

export function toCurves(history: History | undefined): {
	span: TimeSpan;
	curves: Partial<Record<HistoryMetric, Curve>>;
} | null {
	if (!history) return null;
	const span: TimeSpan = [Date.parse(history.from), Date.parse(history.to)];
	return {
		span,
		curves: Object.fromEntries(
			history.series.map((series) => [series.metric, toCurve(series, span)]),
		),
	};
}

export type ChartRow = { time: number } & Record<string, number | null>;

/** 曲线在 time 处的高度。位于缺口内时为 null。 */
function heightAt(curve: Curve, time: number): number | null {
	const segment = curve.segments.find(
		(s) => s[0][0] <= time && time <= s[s.length - 1][0],
	);
	if (!segment) return null;
	const index = segment.findIndex((sample) => sample[0] >= time);
	const [t1, v1] = segment[index];
	if (t1 === time) return v1;
	const [t0, v0] = segment[index - 1];
	return v0 + ((v1 - v0) * (time - t0)) / (t1 - t0);
}

/**
 * 把多条曲线放到同一时间轴上绘制。各指标的采样时刻不同，缺少的时刻按直线取高度，
 * 只用于连线，不改变图形。读数一律取自 nearestSample。
 */
export function toRows(curves: Curve[]): ChartRow[] {
	const times = new Set<number>();
	for (const { segments, gaps } of curves) {
		for (const segment of segments)
			for (const [time] of segment) times.add(time);
		for (const [start, end] of gaps) times.add((start + end) / 2);
	}
	return [...times]
		.sort((a, b) => a - b)
		.map((time) => {
			const row: ChartRow = { time };
			for (const curve of curves) row[curve.metric] = heightAt(curve, time);
			return row;
		});
}

/** 离 time 最近的真实采样。位于缺口内时为 null。 */
export function nearestSample(curve: Curve, time: number): Sample | null {
	if (curve.gaps.some(([start, end]) => start < time && time < end))
		return null;
	let best: Sample | null = null;
	for (const segment of curve.segments) {
		for (const sample of segment) {
			if (!best || Math.abs(sample[0] - time) < Math.abs(best[0] - time)) {
				best = sample;
			}
		}
	}
	return best;
}

export function lastSample(curve: Curve): Sample | null {
	const segment = curve.segments[curve.segments.length - 1];
	return segment ? segment[segment.length - 1] : null;
}

const MINUTE = 60_000;
const STEPS = [
	5, 10, 15, 30, 60, 120, 180, 360, 720, 1440, 2880, 10080, 14400,
].map((minutes) => minutes * MINUTE);

/** 对齐到本地整点的时间刻度。 */
export function timeTicks([from, to]: TimeSpan, limit = 4): number[] {
	const step =
		STEPS.find((size) => (to - from) / size <= limit) ??
		STEPS[STEPS.length - 1];
	const offset = new Date(to).getTimezoneOffset() * MINUTE;
	const ticks: number[] = [];
	for (
		let tick = Math.ceil((from - offset) / step) * step + offset;
		tick <= to;
		tick += step
	) {
		ticks.push(tick);
	}
	return ticks;
}

/** 不小于 max 的整齐上限：1、2、5 乘以 10 的幂。 */
export function niceCeil(max: number, floor = 1000): number {
	if (max <= floor) return floor;
	const power = 10 ** Math.floor(Math.log10(max));
	const scale = [1, 2, 5, 10].find((n) => n * power >= max) ?? 10;
	return scale * power;
}
