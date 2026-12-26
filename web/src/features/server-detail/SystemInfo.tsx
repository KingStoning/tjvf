import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useTraffic } from "@/hooks/use-monitoring";
import { formatBytes, formatPercent, UNKNOWN } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { NodeDetail } from "@/types/api";
import { Info } from "./Info";

export const formatLoad = (value: number) => value.toFixed(2);
export const formatTemp = (value: number) => `${value.toFixed(1)}°C`;
export const formatCount = (value: number) => value.toLocaleString("en-US");

type Reading = number | null | undefined;
const known = (value: Reading): value is number =>
	value !== null && value !== undefined;
const show = (value: Reading, format: (value: number) => string) =>
	known(value) ? format(value) : UNKNOWN;

/** 系统规格与补充读数。设备没有提供的项目不占位置；同一项中缺少的部分显示 —。 */
export function SystemInfo({ node }: { node: NodeDetail }) {
	const { t } = useTranslation();
	// 与下方的流量图使用同一份统计，避免两处数字不一致。
	const { data } = useTraffic(node.id, node.capabilities.includes("net"));
	const { rxBytes, txBytes } = data?.month ?? {
		rxBytes: node.monthRxBytes,
		txBytes: node.monthTxBytes,
	};
	const items: [key: string, values: Reading[], content: ReactNode][] = [
		[
			"cores",
			[node.cpuCores],
			t("hostInfo.coreCount", { count: node.cpuCores ?? 0 }),
		],
		["memTotal", [node.memTotalBytes], show(node.memTotalBytes, formatBytes)],
		[
			"diskTotal",
			[node.diskTotalBytes],
			show(node.diskTotalBytes, formatBytes),
		],
		[
			"load",
			[node.load1, node.load5, node.load15],
			[node.load1, node.load5, node.load15]
				.map((value) => show(value, formatLoad))
				.join(" / "),
		],
		["swap", [node.swapPct], show(node.swapPct, formatPercent)],
		["processes", [node.processCount], show(node.processCount, formatCount)],
		[
			"connections",
			[node.tcpConns, node.udpConns],
			`TCP ${show(node.tcpConns, formatCount)} · UDP ${show(node.udpConns, formatCount)}`,
		],
		["temp", [node.tempC], show(node.tempC, formatTemp)],
		[
			"monthTraffic",
			[rxBytes, txBytes],
			`↑ ${show(txBytes, formatBytes)} · ↓ ${show(rxBytes, formatBytes)}`,
		],
	];
	const shown = items.filter(([, values]) => values.some(known));
	if (shown.length === 0) return null;
	return (
		<section
			aria-label={t("hostInfo.title")}
			className={cn(
				"mt-1 flex flex-wrap gap-2 tabular-nums",
				node.stale && "opacity-50",
			)}
		>
			{shown.map(([key, , content]) => (
				<Info key={key} label={t(`hostInfo.${key}`)}>
					{content}
				</Info>
			))}
		</section>
	);
}
