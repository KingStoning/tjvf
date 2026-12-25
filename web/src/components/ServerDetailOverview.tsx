// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { ArrowLeftCircleIcon } from "@heroicons/react/24/solid";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router-dom";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { useProbeText } from "@/features/operations/parts";
import { TerminalEntry } from "@/features/operations/TerminalEntry";
import { useDiskReading } from "@/features/servers/node-readings";
import {
	hasReadings,
	reportAge,
	STATE_META,
} from "@/features/servers/node-state";
import { countryFlag, countryName } from "@/lib/country";
import { formatBytes, formatDuration, formatTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { NodeDetail } from "@/types/api";

function Info({ label, children }: { label: string; children: ReactNode }) {
	return (
		<Card className="rounded-[10px] bg-transparent border-none shadow-none ring-0">
			<CardContent className="px-1.5 py-1">
				<section className="flex flex-col items-start gap-0.5">
					<p className="text-xs text-muted-foreground">{label}</p>
					<div className="text-xs">{children}</div>
				</section>
			</CardContent>
		</Card>
	);
}

/** 从站内进入时回到原页面并恢复筛选与滚动位置，否则回首页。 */
export function useBack() {
	const navigate = useNavigate();
	const { state } = useLocation();
	const fromApp = Boolean((state as { fromApp?: boolean } | null)?.fromApp);
	return () => (fromApp ? navigate(-1) : navigate("/"));
}

export default function ServerDetailOverview({ node }: { node: NodeDetail }) {
	const { t, i18n } = useTranslation();
	const back = useBack();
	const disk = useDiskReading(node);
	const { icon: StateIcon, badge } = STATE_META[node.state];
	const now = Date.parse(node.sourceHealth.lastSuccessAt ?? "") || Date.now();
	const age = reportAge(node, now);
	const reporting = hasReadings(node);
	const probeText = useProbeText();

	return (
		<div>
			<div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
				{/* 与原主题一致，点击名称也可返回；点击按钮的事件由外层处理。 */}
				<div
					onClick={back}
					className="flex min-w-0 cursor-pointer items-center gap-1 text-xl leading-none font-semibold tracking-tight server-name"
				>
					<button
						type="button"
						aria-label={t("detail.back")}
						title={t("detail.back")}
						className="-ml-0.5 shrink-0 rounded-full"
					>
						<ArrowLeftCircleIcon aria-hidden="true" className="size-6" />
					</button>
					<h1 className="leading-tight wrap-anywhere">{node.name}</h1>
				</div>
				<TerminalEntry node={node} />
			</div>
			<section className="mt-3 flex flex-wrap gap-2">
				<Info label={t("detail.state")}>
					<div className="-mt-[0.3px] flex items-center gap-1">
						<Badge
							className={cn(
								"w-fit gap-0.5 rounded-[6px] px-1 py-0 text-[9px] text-white dark:text-white",
								badge,
							)}
						>
							<StateIcon aria-hidden="true" className="size-2.5" />
							{t(`state.${node.state}`)}
						</Badge>
						{node.maintenance && (
							<Badge
								variant="outline"
								className="w-fit rounded-[6px] px-1 py-0 text-[9px]"
							>
								{t("node.maintenance")}
							</Badge>
						)}
					</div>
				</Info>
				{node.uptimeSec !== null && (
					<Info label={t("metric.uptime")}>
						{formatDuration(node.uptimeSec, t, 2)}
					</Info>
				)}
				{node.groups.length > 0 && (
					<Info label={t("group.label")}>
						{node.groups.map((group) => group.name).join(t("listSeparator"))}
					</Info>
				)}
				<Info label={t("detail.interval")}>
					{t("sampling.seconds", { count: node.intervalSec })}
				</Info>
				{node.probe && (
					<Info label={t("operations.probe.label")}>
						{probeText(node.probe, node.probeVersion)}
					</Info>
				)}
				{node.ip && (
					<Info label={t("detail.ip")}>
						<span className="tabular-nums wrap-anywhere">{node.ip}</span>
						{node.ipManual && (
							<span className="text-muted-foreground">
								{" "}
								{t("detail.ipManual")}
							</span>
						)}
					</Info>
				)}
				{node.country && (
					<Info label={t("detail.country")}>
						<span className="wrap-anywhere">
							{countryFlag(node.country)}{" "}
							{countryName(node.country, i18n.language)}
						</span>
					</Info>
				)}
				{node.capabilities.includes("disk") && reporting && (
					<Info label={t("detail.dataDisk")}>
						{[
							node.diskMount,
							node.diskState === "ok" || node.diskState === "unknown"
								? null
								: (disk.tag ?? disk.value),
							node.diskAvailBytes === null
								? null
								: t("disk.available", {
										size: formatBytes(node.diskAvailBytes),
									}),
						]
							.filter(Boolean)
							.join(" · ") || t("disk.unknown")}
					</Info>
				)}
			</section>
			<section className="mt-1 flex flex-wrap gap-2">
				<Info label={t("node.lastReport")}>
					{node.asOf === null
						? t("node.never")
						: `${formatTime(Date.parse(node.asOf))}${
								age === null
									? ""
									: ` · ${t("node.ago", { duration: formatDuration(age, t) })}`
							}`}
				</Info>
				<Info label={t("detail.meaning")}>
					{t(`stateHint.${node.state}`, {
						late: node.intervalSec * 2,
						lost: node.intervalSec * 3,
					})}
				</Info>
			</section>
		</div>
	);
}
