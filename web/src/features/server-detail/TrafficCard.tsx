import { useTranslation } from "react-i18next";
import { Bar, BarChart, CartesianGrid, Tooltip, XAxis, YAxis } from "recharts";
import ChartSkeleton from "@/components/loading/ChartSkeleton";
import { Button } from "@/components/ui/button";
import { ChartContainer } from "@/components/ui/chart";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogTitle,
	DialogTrigger,
} from "@/components/ui/dialog";
import { useTraffic } from "@/hooks/use-monitoring";
import { errorText } from "@/lib/error-text";
import { formatBytes } from "@/lib/format";
import type { Traffic, TrafficDay } from "@/types/api";
import { ChartCard, ValueLegend } from "./ChartCard";

const UP = "hsl(var(--chart-1))";
const DOWN = "hsl(var(--chart-10))";
/** 日期只取月日，按服务端给出的字符串显示，不受浏览器时区影响。 */
const shortDate = (date: string) => date.slice(5);

/** 不小于 max 的整齐上限，按 1024 进位。 */
export function byteCeil(max: number) {
	let unit = 1024 ** 2;
	while (max > unit * 1000) unit *= 1024;
	const steps = [1, 2, 4, 8, 10, 20, 40, 80, 100, 200, 400, 800, 1000];
	return (steps.find((step) => step * unit >= max) ?? 1000) * unit;
}

/** 本月与最近 30 天每日流量。时间范围固定，不随上方的选择变化。 */
export function TrafficCard({ nodeId }: { nodeId: string }) {
	const { t } = useTranslation();
	const { data, error, isFetching, refetch } = useTraffic(nodeId);
	const title = t("hostInfo.traffic");
	return (
		<div className="mt-3">
			<ChartCard title={title} resetKey={nodeId}>
				<div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-1">
					<div>
						<p className="font-medium">{title}</p>
						<p className="text-xs text-muted-foreground">
							{t("hostInfo.trafficHint")}
						</p>
					</div>
					{data && (
						<section className="flex items-center gap-4 tabular-nums [&>div]:w-auto">
							<ValueLegend
								label={t("hostInfo.monthUp")}
								value={formatBytes(data.month.txBytes)}
								color={UP}
							/>
							<ValueLegend
								label={t("hostInfo.monthDown")}
								value={formatBytes(data.month.rxBytes)}
								color={DOWN}
							/>
							<TrafficTable traffic={data} />
						</section>
					)}
				</div>
				{data ? (
					<TrafficBars days={data.days} label={title} />
				) : error ? (
					<div
						role="alert"
						className="flex h-[130px] items-center justify-center gap-3 text-xs text-muted-foreground"
					>
						<span>{errorText(error, t)}</span>
						<Button
							variant="outline"
							size="sm"
							disabled={isFetching}
							onClick={() => refetch()}
						>
							{t("error.retry")}
						</Button>
					</div>
				) : (
					<div className="h-[130px] w-full">
						<ChartSkeleton />
					</div>
				)}
			</ChartCard>
		</div>
	);
}

function TrafficBars({ days, label }: { days: TrafficDay[]; label: string }) {
	const { t } = useTranslation();
	const total = (day: TrafficDay) => (day.rxBytes ?? 0) + (day.txBytes ?? 0);
	if (days.every((day) => day.rxBytes === null && day.txBytes === null)) {
		return (
			<div className="flex h-[130px] w-full items-center justify-center text-xs text-muted-foreground">
				{t("chart.noData")}
			</div>
		);
	}
	const max = byteCeil(Math.max(...days.map(total)));
	return (
		<ChartContainer className="aspect-auto h-[130px] w-full">
			<BarChart
				accessibilityLayer
				aria-label={label}
				data={days}
				margin={{ top: 12, left: 0, right: 12 }}
			>
				<CartesianGrid vertical={false} />
				<XAxis
					dataKey="date"
					tickLine={false}
					axisLine={false}
					tickMargin={8}
					minTickGap={24}
					tickFormatter={shortDate}
				/>
				<YAxis
					tickLine={false}
					axisLine={false}
					width={58}
					tickMargin={4}
					domain={[0, max]}
					ticks={[0, max / 2, max]}
					// 不换行空格，避免数值与单位分成两行。
					tickFormatter={(value) => formatBytes(value).replace(" ", "\u00a0")}
				/>
				<Tooltip
					isAnimationActive={false}
					cursor={{ fill: "hsl(var(--muted-foreground))", fillOpacity: 0.12 }}
					content={({ active, payload }) =>
						active && payload?.[0] ? (
							<DayReadout day={payload[0].payload as TrafficDay} />
						) : null
					}
				/>
				{/* 描边与卡片同色，两段之间留出间隙。 */}
				<Bar
					dataKey="txBytes"
					stackId="day"
					fill={UP}
					stroke="hsl(var(--card))"
					strokeWidth={1}
					maxBarSize={24}
					isAnimationActive={false}
				/>
				<Bar
					dataKey="rxBytes"
					stackId="day"
					fill={DOWN}
					stroke="hsl(var(--card))"
					strokeWidth={1}
					maxBarSize={24}
					radius={[4, 4, 0, 0]}
					isAnimationActive={false}
				/>
			</BarChart>
		</ChartContainer>
	);
}

function DayReadout({ day }: { day: TrafficDay }) {
	const { t } = useTranslation();
	return (
		<div className="grid min-w-32 items-start gap-1.5 overflow-hidden rounded-sm border border-border/50 bg-stone-100 text-xs dark:bg-stone-900">
			<div className="mx-auto -mb-1 px-2.5 pt-1 font-medium tabular-nums">
				{day.date}
			</div>
			<div className="grid gap-1.5 border-t bg-white px-2.5 py-1.5 dark:bg-black">
				{(
					[
						["metric.up", day.txBytes, UP],
						["metric.down", day.rxBytes, DOWN],
					] as const
				).map(([key, value, color]) => (
					<div
						key={key}
						className="flex w-full items-center gap-2 leading-none"
					>
						<span
							aria-hidden="true"
							className="size-1.5 shrink-0 rounded-full"
							style={{ backgroundColor: color }}
						/>
						<span className="text-muted-foreground">{t(key)}</span>
						<span className="ml-auto pl-2 font-medium text-foreground tabular-nums">
							{formatBytes(value)}
						</span>
					</div>
				))}
			</div>
		</div>
	);
}

/** 每日流量的表格形式，供核对数值与读屏软件使用。 */
function TrafficTable({ traffic }: { traffic: Traffic }) {
	const { t } = useTranslation();
	return (
		<Dialog>
			<DialogTrigger asChild>
				<Button variant="ghost" size="sm" className="-mr-3 h-6 px-3 text-xs">
					{t("hostInfo.trafficTable")}
				</Button>
			</DialogTrigger>
			<DialogContent>
				<DialogTitle>{t("hostInfo.traffic")}</DialogTitle>
				<DialogDescription>
					{t("hostInfo.trafficNote", { zone: traffic.timeZone })}
				</DialogDescription>
				<div className="max-h-80 overflow-y-auto">
					<table className="w-full text-sm tabular-nums">
						<thead className="sticky top-0 bg-background text-left text-muted-foreground">
							<tr className="[&>th]:py-1.5 [&>th]:font-medium">
								<th>{t("hostInfo.date")}</th>
								<th className="text-right">{t("metric.up")}</th>
								<th className="text-right">{t("metric.down")}</th>
							</tr>
						</thead>
						<tbody>
							{[...traffic.days].reverse().map((day) => (
								<tr key={day.date} className="border-t">
									<td className="py-1">{day.date}</td>
									<td className="py-1 text-right">
										{formatBytes(day.txBytes)}
									</td>
									<td className="py-1 text-right">
										{formatBytes(day.rxBytes)}
									</td>
								</tr>
							))}
						</tbody>
					</table>
				</div>
			</DialogContent>
		</Dialog>
	);
}
