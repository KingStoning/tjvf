import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import ServerUsageBar from "@/components/ServerUsageBar";
import { formatBitRate, formatBytes, formatPercent } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Node } from "@/types/api";
import { STATE_META } from "./node-state";

/** 状态点与图标。图标占用原主题的国旗位置，面板不采集地理位置。 */
export function StateMark({ state }: { state: Node["state"] }) {
	const { dot, color, icon: Icon } = STATE_META[state];
	return (
		<>
			<span
				aria-hidden="true"
				className={cn("h-2 w-2 shrink-0 self-center rounded-full", dot)}
			/>
			<div className="flex h-[18px] min-w-[17px] items-center justify-center">
				<Icon aria-hidden="true" className={cn("size-3.5", color)} />
			</div>
		</>
	);
}

export function Reading({
	label,
	tag,
	tagClassName,
	value,
	bar = null,
	className = "w-14",
}: {
	label: string;
	tag?: string;
	tagClassName?: string;
	value: ReactNode;
	bar?: number | null;
	className?: string;
}) {
	return (
		<div className={cn("flex flex-col", className)}>
			<p className="whitespace-nowrap text-xs text-muted-foreground">
				{label}
				{tag && (
					<span className={cn("ml-0.5 text-[9px]", tagClassName)}>{tag}</span>
				)}
			</p>
			<div className="flex items-center whitespace-nowrap text-xs font-semibold">
				{value}
			</div>
			{bar !== null && <ServerUsageBar value={bar} />}
		</div>
	);
}

/** 只读磁盘仍有容量数据；未挂载或读取失败时没有可信容量。 */
export function useDiskReading(node: Node) {
	const { t } = useTranslation();
	const { diskState, diskPct } = node;
	if (diskState === "missing" || diskState === "error") {
		return { value: t(`disk.${diskState}`), bar: null, tag: undefined };
	}
	return {
		value: formatPercent(diskPct),
		bar: diskPct,
		tag: diskState === "readonly" ? t("disk.readonly") : undefined,
	};
}

export function UsageReadings({ node }: { node: Node }) {
	const { t } = useTranslation();
	const disk = useDiskReading(node);
	return (
		<>
			<Reading
				label={t("metric.cpu")}
				value={formatPercent(node.cpuPct)}
				bar={node.cpuPct}
			/>
			<Reading
				label={t("metric.mem")}
				tag={
					node.memEstimated && node.memPct !== null
						? t("metric.estimated")
						: undefined
				}
				value={formatPercent(node.memPct)}
				bar={node.memPct}
			/>
			<Reading
				label={t("metric.disk")}
				tag={disk.tag}
				tagClassName="font-semibold text-orange-600 dark:text-orange-400"
				value={disk.value}
				bar={disk.bar}
			/>
		</>
	);
}

/** 上行与下行的实时速率。traffic 为真时在同样的位置显示本月流量。 */
export function RateReadings({
	node,
	traffic,
	className,
}: {
	node: Node;
	traffic: boolean;
	className?: string;
}) {
	const { t } = useTranslation();
	return (
		<>
			<Reading
				label={t(traffic ? "hostInfo.monthUp" : "metric.up")}
				value={
					traffic
						? formatBytes(node.monthTxBytes ?? null)
						: formatBitRate(node.txBps)
				}
				className={className}
			/>
			<Reading
				label={t(traffic ? "hostInfo.monthDown" : "metric.down")}
				value={
					traffic
						? formatBytes(node.monthRxBytes ?? null)
						: formatBitRate(node.rxBps)
				}
				className={className}
			/>
		</>
	);
}
