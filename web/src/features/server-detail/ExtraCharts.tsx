import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useHistory } from "@/hooks/use-monitoring";
import { formatPercent, UNKNOWN } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { HistoryMetric, HistoryRange, NodeDetail } from "@/types/api";
import { ChartCard, ValueLegend } from "./ChartCard";
import { type ChartLine, HistoryChart } from "./HistoryChart";
import { SamplingCard } from "./SamplingCard";
import { formatCount, formatLoad, formatTemp } from "./SystemInfo";
import { niceCeil, toCurves } from "./series";

type ExtraMetric = Exclude<
	HistoryMetric,
	"cpuPct" | "memPct" | "diskPct" | "rxBps" | "txBps"
>;

interface Chart {
	capability: string;
	title: string;
	/** 纵轴上限不低于这个值，避免把细小波动放大成满幅。 */
	floor: number;
	/** 固定的纵轴上限。 */
	max?: number;
	format: (value: number) => string;
	lines: [metric: ExtraMetric, label: string, color: string][];
}

// 取自主题调色板，三色在浅色与深色下都通过色觉障碍校验。
const [FIRST, SECOND, THIRD] = [1, 10, 5].map(
	(slot) => `hsl(var(--chart-${slot}))`,
);

/** 负载、交换分区、进程、连接与温度。只显示设备确有数据的项目，单独查询，不拖慢上方的图。 */
export function ExtraCharts({
	node,
	range,
}: {
	node: NodeDetail;
	range: HistoryRange;
}) {
	const { t } = useTranslation();
	const charts = useMemo(() => {
		const all: Chart[] = [
			{
				capability: "load",
				title: t("hostInfo.load"),
				floor: 1,
				format: formatLoad,
				lines: [
					["load1", t("hostInfo.load1"), FIRST],
					["load5", t("hostInfo.load5"), SECOND],
					["load15", t("hostInfo.load15"), THIRD],
				],
			},
			{
				capability: "conns",
				title: t("hostInfo.connections"),
				floor: 10,
				format: formatCount,
				lines: [
					["tcpConns", "TCP", FIRST],
					["udpConns", "UDP", SECOND],
				],
			},
			{
				capability: "procs",
				title: t("hostInfo.processes"),
				floor: 10,
				format: formatCount,
				lines: [["processCount", t("hostInfo.processes"), FIRST]],
			},
			{
				capability: "swap",
				title: t("hostInfo.swap"),
				floor: 100,
				max: 100,
				format: formatPercent,
				lines: [["swapPct", t("hostInfo.swap"), FIRST]],
			},
			{
				capability: "temp",
				title: t("hostInfo.temp"),
				floor: 50,
				format: formatTemp,
				lines: [["tempC", t("hostInfo.temp"), FIRST]],
			},
		];
		return all.filter(({ capability }) =>
			node.capabilities.includes(capability),
		);
	}, [node.capabilities, t]);
	const metrics = useMemo(
		() => charts.flatMap(({ lines }) => lines.map(([metric]) => metric)),
		[charts],
	);
	const history = useHistory(node.id, range, metrics);
	const data = useMemo(() => toCurves(history.data), [history.data]);

	// 查询失败时上方已有提示与重试，这里只保留已有的曲线。
	if (charts.length === 0 || (history.isError && !data)) return null;
	const resetKey = `${node.id}:${range}`;
	const drawn = charts.map((chart) => ({
		...chart,
		curves: chart.lines.flatMap(([metric, label, color]): ChartLine[] => {
			const curve = data?.curves[metric];
			return curve ? [{ curve, label, color }] : [];
		}),
	}));

	return (
		<section
			aria-label={t("hostInfo.moreCharts")}
			aria-busy={history.isFetching}
			className={cn(
				"mt-3 grid grid-cols-1 gap-3 transition-opacity md:grid-cols-2 lg:grid-cols-3",
				history.isPlaceholderData && "opacity-60",
			)}
		>
			{drawn.map(({ title, lines, curves, floor, max, format }) => {
				const now = (metric: ExtraMetric) => {
					const value = node[metric];
					return value === null || value === undefined
						? UNKNOWN
						: format(value);
				};
				return (
					<ChartCard key={title} title={title} resetKey={resetKey}>
						<div
							className={cn(
								"flex min-h-8 items-center justify-between gap-2",
								node.stale && "opacity-50",
							)}
						>
							<p className="font-medium">{title}</p>
							{lines.length === 1 ? (
								<p className="text-xs font-medium tabular-nums">
									{now(lines[0][0])}
								</p>
							) : (
								<section className="flex gap-3 tabular-nums [&>div]:w-auto">
									{lines.map(([metric, label, color]) => (
										<ValueLegend
											key={metric}
											label={label}
											value={now(metric)}
											color={color}
										/>
									))}
								</section>
							)}
						</div>
						<HistoryChart
							label={title}
							kind={lines.length === 1 ? "area" : "line"}
							lines={curves}
							span={data?.span ?? null}
							max={
								max ??
								niceCeil(
									Math.max(
										0,
										...curves.flatMap(({ curve }) =>
											curve.segments.flat().map(([, value]) => value),
										),
									),
									floor,
								)
							}
							format={format}
							formatAxis={(tick) =>
								max === 100 ? `${tick}%` : tick.toLocaleString("en-US")
							}
						/>
					</ChartCard>
				);
			})}
			{data && (
				<SamplingCard
					metrics={drawn.flatMap(({ title, lines, curves, format }) =>
						curves.map((line) => ({
							...line,
							label: lines.length > 1 ? `${title} ${line.label}` : title,
							format,
						})),
					)}
					now={data.span[1]}
					hourly={range === "30d"}
					title={t("hostInfo.moreSampling")}
				/>
			)}
		</section>
	);
}
