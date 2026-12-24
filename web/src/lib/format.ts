// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import type { TFunction } from "i18next";

/** 未知值的统一写法。未采集与读取失败都不得显示为零。 */
export const UNKNOWN = "—";

export function formatPercent(value: number | null) {
	return value === null ? UNKNOWN : `${value.toFixed(2)}%`;
}

function scaled(value: number, base: number, units: string[]) {
	let index = 0;
	while (value >= base && index < units.length - 1) {
		value /= base;
		index += 1;
	}
	// 进位后保持三位有效数字，避免出现 1000Kb/s。
	if (index < units.length - 1 && Number(value.toPrecision(3)) >= base) {
		value /= base;
		index += 1;
	}
	const digits = index === 0 || value >= 100 ? 0 : value >= 10 ? 1 : 2;
	return [value.toFixed(digits), units[index]] as const;
}

/** 速率按十进制换算，单位是 bit/s。 */
export function formatBitRate(value: number | null, separator = "") {
	if (value === null) return UNKNOWN;
	const [number, unit] = scaled(value, 1000, ["b/s", "Kb/s", "Mb/s", "Gb/s"]);
	return `${number}${separator}${unit}`;
}

export function formatBytes(value: number | null) {
	if (value === null) return UNKNOWN;
	const [number, unit] = scaled(value, 1024, ["B", "KiB", "MiB", "GiB", "TiB"]);
	return `${number} ${unit}`;
}

const UNITS = [
	["day", 86400],
	["hour", 3600],
	["minute", 60],
] as const;

/** 时长取最大的一到两个单位，例如「12 天 3 小时」。 */
export function formatDuration(
	seconds: number | null,
	t: TFunction,
	parts: 1 | 2 = 1,
) {
	if (seconds === null) return UNKNOWN;
	let rest = Math.max(0, Math.floor(seconds));
	const out: string[] = [];
	for (const [unit, size] of UNITS) {
		const count = Math.floor(rest / size);
		if (count > 0) out.push(t(`time.${unit}`, { count }));
		else if (out.length > 0) break;
		rest %= size;
		if (out.length === parts) break;
	}
	return out.join(" ") || t("time.underMinute");
}

const pad = (value: number) => String(value).padStart(2, "0");

/** 按浏览器本地时区显示。reference 为同一天时只显示时刻。 */
export function formatTime(time: number, reference?: number) {
	const d = new Date(time);
	const clock = `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
	if (
		reference !== undefined &&
		new Date(reference).toDateString() === d.toDateString()
	) {
		return clock;
	}
	return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${clock}`;
}

/** 坐标轴刻度：一天以内显示时分，更长显示月日。 */
export function formatTick(time: number, spanMs: number) {
	const d = new Date(time);
	return spanMs > 86_400_000 * 1.5
		? `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
		: `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export const parseTime = (value: string | null) =>
	value === null ? null : Date.parse(value);
