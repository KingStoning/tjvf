import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
	Area,
	CartesianGrid,
	ComposedChart,
	Line,
	ReferenceArea,
	ReferenceDot,
	Tooltip,
	XAxis,
	YAxis,
} from "recharts";
import ChartSkeleton from "@/components/loading/ChartSkeleton";
import { ChartContainer } from "@/components/ui/chart";
import { formatTick, formatTime } from "@/lib/format";
import {
	type Curve,
	nearestSample,
	type TimeSpan,
	timeTicks,
	toRows,
} from "./series";

export interface ChartLine {
	curve: Curve;
	label: string;
	color: string;
}

interface Props {
	/** 无障碍名称。 */
	label: string;
	kind: "area" | "line";
	lines: ChartLine[];
	span: TimeSpan | null;
	max: number;
	format: (value: number) => string;
	formatAxis: (value: number) => string;
}

/** 不同图表的采样时刻不同，联动时取最近的一个。 */
const nearestTick = (
	ticks: readonly { value: unknown }[],
	{ activeLabel }: { activeLabel?: unknown },
) => {
	const target = Number(activeLabel);
	let best = 0;
	ticks.forEach((tick, index) => {
		const distance = Math.abs(Number(tick.value) - target);
		if (distance < Math.abs(Number(ticks[best].value) - target)) best = index;
	});
	return best;
};

export function HistoryChart({
	label,
	kind,
	lines,
	span,
	max,
	format,
	formatAxis,
}: Props) {
	const { t } = useTranslation();
	const curves = useMemo(() => lines.map((line) => line.curve), [lines]);
	const rows = useMemo(() => toRows(curves), [curves]);
	const ticks = useMemo(() => (span ? timeTicks(span) : []), [span]);

	if (!span) {
		return (
			<div className="h-[130px] w-full">
				<ChartSkeleton />
			</div>
		);
	}
	if (curves.every((curve) => curve.segments.length === 0)) {
		return (
			<div className="flex h-[130px] w-full items-center justify-center text-xs text-muted-foreground">
				{t("chart.noData")}
			</div>
		);
	}

	const length = span[1] - span[0];
	return (
		<ChartContainer className="aspect-auto h-[130px] w-full">
			<ComposedChart
				syncId="serverDetailCharts"
				syncMethod={nearestTick}
				accessibilityLayer
				aria-label={label}
				data={rows}
				margin={{ top: 12, left: 12, right: 12 }}
			>
				<CartesianGrid vertical={false} />
				{/* 同一张图的几条曲线来自同一设备，缺口按第一条标注。 */}
				{curves[0].gaps.map(([start, end]) => (
					<ReferenceArea
						key={start}
						x1={start}
						x2={end}
						fill="hsl(var(--muted-foreground))"
						fillOpacity={0.12}
						stroke="none"
					/>
				))}
				<XAxis
					dataKey="time"
					type="number"
					scale="time"
					domain={span}
					ticks={ticks}
					tickLine={false}
					axisLine={false}
					tickMargin={8}
					minTickGap={16}
					interval="preserveStartEnd"
					tickFormatter={(value) => formatTick(value, length)}
				/>
				<YAxis
					tickLine={false}
					axisLine={false}
					mirror
					tickMargin={-15}
					domain={[0, max]}
					ticks={[0, max / 2, max]}
					tickFormatter={formatAxis}
				/>
				<Tooltip
					isAnimationActive={false}
					filterNull={false}
					content={({ active, label: time }) =>
						active && time !== undefined ? (
							<ChartReadout time={Number(time)} lines={lines} format={format} />
						) : null
					}
				/>
				{lines.map(({ curve, color }) =>
					kind === "area" ? (
						<Area
							key={curve.metric}
							isAnimationActive={false}
							dataKey={curve.metric}
							type="step"
							fill={color}
							fillOpacity={0.3}
							stroke={color}
						/>
					) : (
						<Line
							key={curve.metric}
							isAnimationActive={false}
							dataKey={curve.metric}
							type="linear"
							stroke={color}
							strokeWidth={1.5}
							dot={false}
						/>
					),
				)}
				{/* 前后都是缺口的单个采样画不出线段，用圆点标出。 */}
				{lines.flatMap(({ curve, color }) =>
					curve.segments
						.filter((segment) => segment.length === 1)
						.map(([[time, value]]) => (
							<ReferenceDot
								key={`${curve.metric}-${time}`}
								x={time}
								y={value}
								r={2}
								fill={color}
								stroke="none"
							/>
						)),
				)}
			</ComposedChart>
		</ChartContainer>
	);
}

/** 悬停或触摸时的读数：采样时刻与真实采样值。 */
export function ChartReadout({
	time,
	lines,
	format,
}: {
	time: number;
	lines: ChartLine[];
	format: (value: number) => string;
}) {
	const { t } = useTranslation();
	const samples = lines.map(({ curve }) => nearestSample(curve, time));
	const shown = samples.find((sample) => sample !== null)?.[0] ?? time;
	return (
		<div className="grid min-w-32 items-start gap-1.5 overflow-hidden rounded-sm border border-border/50 bg-stone-100 text-xs dark:bg-stone-900">
			<div className="mx-auto -mb-1 px-2.5 pt-1 font-medium tabular-nums">
				{formatTime(shown)}
			</div>
			<div className="grid gap-1.5 border-t bg-white px-2.5 py-1.5 dark:bg-black">
				{lines.map(({ curve, label, color }, index) => {
					const sample = samples[index];
					return (
						<div
							key={curve.metric}
							className="flex w-full items-center gap-2 leading-none"
						>
							<span
								aria-hidden="true"
								className="size-1.5 shrink-0 rounded-full"
								style={{ backgroundColor: color }}
							/>
							<span className="text-muted-foreground">{label}</span>
							<span className="ml-auto pl-2 font-medium text-foreground tabular-nums">
								{sample ? format(sample[1]) : t("chart.gap")}
							</span>
						</div>
					);
				})}
			</div>
		</div>
	);
}
