// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import LocalErrorBoundary from "@/components/LocalErrorBoundary";
import AnimatedCircularProgressBar from "@/components/ui/animated-circular-progress-bar";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
	type ChartLine,
	HistoryChart,
} from "@/features/server-detail/HistoryChart";
import { PeriodSelector } from "@/features/server-detail/PeriodSelector";
import {
	type SampledMetric,
	SamplingCard,
} from "@/features/server-detail/SamplingCard";
import { niceCeil, toCurves } from "@/features/server-detail/series";
import { useDiskReading } from "@/features/servers/node-readings";
import { useHistory } from "@/hooks/use-monitoring";
import { errorText } from "@/lib/error-text";
import { formatBitRate, formatBytes, formatPercent } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { HistoryMetric, HistoryRange, NodeDetail } from "@/types/api";

/** 上行与下行取原调色板中色觉障碍者也能区分的一对颜色。 */
const COLORS: Record<HistoryMetric, string> = {
	cpuPct: "hsl(var(--chart-1))",
	memPct: "hsl(var(--chart-8))",
	diskPct: "hsl(var(--chart-5))",
	txBps: "hsl(var(--chart-1))",
	rxBps: "hsl(var(--chart-10))",
};

const CAPABILITY: Record<string, HistoryMetric[]> = {
	cpu: ["cpuPct"],
	mem: ["memPct"],
	disk: ["diskPct"],
	net: ["txBps", "rxBps"],
};

const percent = (value: number) => formatPercent(value);
const rate = (value: number) => formatBitRate(value);

export default function ServerDetailChart({ node }: { node: NodeDetail }) {
	const { t } = useTranslation();
	const [range, setRange] = useState<HistoryRange>("1h");
	const metrics = useMemo(
		() =>
			Object.keys(CAPABILITY)
				.filter((name) => node.capabilities.includes(name))
				.flatMap((name) => CAPABILITY[name]),
		[node.capabilities],
	);
	const history = useHistory(node.id, range, metrics);
	const data = useMemo(() => toCurves(history.data), [history.data]);
	const disk = useDiskReading(node);

	const line = (metric: HistoryMetric, label: string): ChartLine[] => {
		const curve = data?.curves[metric];
		return curve ? [{ curve, label, color: COLORS[metric] }] : [];
	};
	const network = [
		...line("txBps", t("metric.up")),
		...line("rxBps", t("metric.down")),
	];
	const usage = [
		{
			metric: "cpuPct" as const,
			title: t("metric.cpu"),
			value: formatPercent(node.cpuPct),
			ring: node.cpuPct,
			note: null,
		},
		{
			metric: "memPct" as const,
			title: t("metric.mem"),
			value: formatPercent(node.memPct),
			ring: node.memPct,
			note:
				node.memEstimated && node.memPct !== null
					? t("metric.estimatedHint")
					: null,
		},
		{
			metric: "diskPct" as const,
			title: t("metric.disk"),
			value: disk.value,
			ring: disk.bar,
			note:
				[
					disk.tag,
					node.diskAvailBytes === null || disk.bar === null
						? null
						: t("disk.available", { size: formatBytes(node.diskAvailBytes) }),
				]
					.filter(Boolean)
					.join(" · ") || null,
		},
	].filter(({ metric }) => metrics.includes(metric));

	if (metrics.length === 0 || node.state === "pending") {
		return (
			<p className="py-10 text-center text-sm text-muted-foreground">
				{t(node.state === "pending" ? "chart.pending" : "chart.reachableOnly")}
			</p>
		);
	}

	const sampled: SampledMetric[] = [
		...usage.flatMap(({ metric, title }) =>
			line(metric, title).map((item) => ({ ...item, format: percent })),
		),
		...network.map((item) => ({ ...item, format: rate })),
	];
	const resetKey = `${node.id}:${range}`;

	return (
		<section className="flex flex-col">
			<PeriodSelector range={range} onRangeChange={setRange} />
			{history.isError && (
				<div
					role="alert"
					className="mb-3 flex items-center justify-between gap-3 rounded-lg border bg-card px-4 py-2 text-sm"
				>
					<span>{errorText(history.error, t)}</span>
					<Button
						variant="outline"
						size="sm"
						disabled={history.isFetching}
						onClick={() => history.refetch()}
					>
						{t("error.retry")}
					</Button>
				</div>
			)}
			{(data || !history.isError) && (
				<section
					aria-busy={history.isFetching}
					className={cn(
						"grid grid-cols-1 gap-3 transition-opacity md:grid-cols-2 lg:grid-cols-3 server-charts",
						history.isPlaceholderData && "opacity-60",
					)}
				>
					{usage.map(({ metric, title, value, ring, note }) => (
						<ChartCard key={metric} title={title} resetKey={resetKey}>
							<div className="flex items-center justify-between">
								<p className="font-medium">{title}</p>
								<section className="flex flex-col items-end gap-0.5">
									<section
										className={cn(
											"flex items-center gap-2",
											node.stale && "opacity-50",
										)}
									>
										<p className="text-end text-xs font-medium">{value}</p>
										{ring !== null && (
											<AnimatedCircularProgressBar
												className="size-3 text-[0px]"
												max={100}
												min={0}
												value={ring}
												primaryColor={COLORS[metric]}
											/>
										)}
									</section>
									{note && (
										<div className="flex items-center gap-2 text-[11px] font-medium">
											{note}
										</div>
									)}
								</section>
							</div>
							<HistoryChart
								label={title}
								kind="area"
								lines={line(metric, title)}
								span={data?.span ?? null}
								max={100}
								format={percent}
								formatAxis={(tick) => `${tick}%`}
							/>
						</ChartCard>
					))}
					{metrics.includes("txBps") && (
						<ChartCard
							title={t("metric.network")}
							resetKey={resetKey}
							className="lg:col-span-2"
						>
							<section
								className={cn(
									"flex items-center gap-4",
									node.stale && "opacity-50",
								)}
							>
								<RateLegend
									label={t("metric.up")}
									value={node.txBps}
									color={COLORS.txBps}
								/>
								<RateLegend
									label={t("metric.down")}
									value={node.rxBps}
									color={COLORS.rxBps}
								/>
							</section>
							<HistoryChart
								label={t("metric.network")}
								kind="line"
								lines={network}
								span={data?.span ?? null}
								max={niceCeil(
									Math.max(
										0,
										...network.flatMap(({ curve }) =>
											curve.segments.flat().map(([, value]) => value),
										),
									),
								)}
								format={rate}
								formatAxis={rate}
							/>
						</ChartCard>
					)}
					{data && <SamplingCard metrics={sampled} now={data.span[1]} />}
				</section>
			)}
		</section>
	);
}

function ChartCard({
	title,
	resetKey,
	className,
	children,
}: {
	title: string;
	resetKey: string;
	className?: string;
	children: ReactNode;
}) {
	return (
		<LocalErrorBoundary title={title} resetKey={resetKey} className={className}>
			<Card className={className}>
				<CardContent className="px-6 py-3">
					<section className="flex flex-col gap-1">{children}</section>
				</CardContent>
			</Card>
		</LocalErrorBoundary>
	);
}

function RateLegend({
	label,
	value,
	color,
}: {
	label: string;
	value: number | null;
	color: string;
}) {
	return (
		<div className="flex w-20 flex-col">
			<p className="text-xs text-muted-foreground">{label}</p>
			<div className="flex items-center gap-1">
				<span
					aria-hidden="true"
					className="relative inline-flex size-1.5 rounded-full"
					style={{ backgroundColor: color }}
				/>
				<p className="text-xs font-medium">{formatBitRate(value)}</p>
			</div>
		</div>
	);
}
