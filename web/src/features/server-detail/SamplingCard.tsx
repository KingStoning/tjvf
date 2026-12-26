import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogTitle,
	DialogTrigger,
} from "@/components/ui/dialog";
import { formatDuration, formatTime, UNKNOWN } from "@/lib/format";
import type { ChartLine } from "./HistoryChart";
import { lastSample } from "./series";

export interface SampledMetric extends ChartLine {
	format: (value: number) => string;
}

/** 每项指标的采样周期、最近采样时间与缺口。 */
export function SamplingCard({
	metrics,
	now,
	hourly = false,
	title,
}: {
	metrics: SampledMetric[];
	now: number;
	/** 曲线是每小时的平均值，不是原始采样。 */
	hourly?: boolean;
	title?: string;
}) {
	const { t } = useTranslation();
	return (
		<Card>
			<CardContent className="px-6 py-3">
				<section className="flex flex-col gap-1">
					<div className="flex items-center justify-between">
						<p className="font-medium">{title ?? t("sampling.title")}</p>
						<SampleTable metrics={metrics} hourly={hourly} />
					</div>
					<table className="w-full text-xs">
						<thead className="text-muted-foreground">
							<tr className="[&>th]:py-1 [&>th]:text-left [&>th]:font-normal">
								<th>{t("sampling.metric")}</th>
								<th>{t("sampling.interval")}</th>
								<th>{t("sampling.latest")}</th>
								<th>{t("sampling.gaps")}</th>
							</tr>
						</thead>
						<tbody className="tabular-nums">
							{metrics.map(({ curve, label }) => {
								const last = lastSample(curve);
								const lost = curve.gaps.reduce(
									(sum, [start, end]) => sum + end - start,
									0,
								);
								return (
									<tr key={curve.metric} className="[&>td]:py-0.5">
										<td>{label}</td>
										<td>
											{t("sampling.seconds", { count: curve.intervalSec })}
										</td>
										<td>{last ? formatTime(last[0], now) : UNKNOWN}</td>
										<td>
											{curve.gaps.length === 0
												? t("sampling.noGap")
												: t("sampling.gapSummary", {
														count: curve.gaps.length,
														duration: formatDuration(lost / 1000, t),
													})}
										</td>
									</tr>
								);
							})}
						</tbody>
					</table>
				</section>
			</CardContent>
		</Card>
	);
}

/** 曲线的表格形式，供核对数值与读屏软件使用。 */
function SampleTable({
	metrics,
	hourly,
}: {
	metrics: SampledMetric[];
	hourly: boolean;
}) {
	const { t } = useTranslation();
	const [selected, setSelected] = useState(0);
	const metric = metrics[selected] ?? metrics[0];
	if (!metric) return null;
	const { segments, downsampled } = metric.curve;
	return (
		<Dialog>
			<DialogTrigger asChild>
				<Button variant="ghost" size="sm" className="-mr-3 h-6 px-3 text-xs">
					{t("sampling.table")}
				</Button>
			</DialogTrigger>
			<DialogContent>
				<DialogTitle>{t("sampling.table")}</DialogTitle>
				<DialogDescription>
					{t(
						hourly
							? "hostInfo.hourly"
							: downsampled
								? "sampling.reduced"
								: "sampling.raw",
					)}
				</DialogDescription>
				<select
					aria-label={t("sampling.metric")}
					value={selected}
					onChange={(e) => setSelected(Number(e.target.value))}
					className="h-9 rounded-md border bg-background px-3 text-sm"
				>
					{metrics.map(({ curve, label }, index) => (
						<option key={curve.metric} value={index}>
							{label}
						</option>
					))}
				</select>
				<div className="max-h-80 overflow-y-auto">
					<table className="w-full text-sm tabular-nums">
						<thead className="sticky top-0 bg-background text-left text-muted-foreground">
							<tr className="[&>th]:py-1.5 [&>th]:font-medium">
								<th>{t("sampling.time")}</th>
								<th className="text-right">{metric.label}</th>
							</tr>
						</thead>
						<tbody>
							{[...segments].reverse().flatMap((segment, index) => [
								...(index > 0
									? [
											<tr key={`gap-${segment[0][0]}`}>
												<td
													colSpan={2}
													className="py-1 text-center text-xs text-muted-foreground"
												>
													{t("chart.gap")}
												</td>
											</tr>,
										]
									: []),
								...[...segment].reverse().map(([time, value]) => (
									<tr key={time} className="border-t">
										<td className="py-1">{formatTime(time)}</td>
										<td className="py-1 text-right">{metric.format(value)}</td>
									</tr>
								)),
							])}
						</tbody>
					</table>
				</div>
			</DialogContent>
		</Dialog>
	);
}
