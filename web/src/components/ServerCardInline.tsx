// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { memo } from "react";
import { useTranslation } from "react-i18next";
import {
	RateReadings,
	Reading,
	StateMark,
	UsageReadings,
} from "@/features/servers/node-readings";
import { describeNode, hasReadings } from "@/features/servers/node-state";
import { formatDuration, formatTime, UNKNOWN } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Node } from "@/types/api";
import { NodeLink } from "./NodeLink";
import { Card } from "./ui/card";
import { Separator } from "./ui/separator";

function ServerCardInline({
	now,
	node,
	traffic,
}: {
	now: number;
	node: Node;
	traffic: boolean;
}) {
	const { t } = useTranslation();
	const reporting = hasReadings(node);

	return (
		<Card
			asChild
			className={cn(
				"flex min-h-[61px] w-full min-w-[900px] flex-row items-center justify-start gap-3 p-3 md:px-5",
				reporting
					? "transition-all hover:shadow-sm hover:ring-stone-300 dark:hover:ring-stone-700"
					: "transition-colors hover:bg-accent/50",
			)}
		>
			<NodeLink nodeId={node.id}>
				<section
					className="grid w-60 shrink-0 items-center gap-2"
					style={{ gridTemplateColumns: "auto auto minmax(0, 1fr)" }}
				>
					<StateMark state={node.state} />
					<div className="relative flex flex-col">
						<p
							title={node.name}
							className="truncate text-xs font-bold tracking-tight"
						>
							{node.name}
						</p>
						<p className="truncate text-[10px] text-muted-foreground">
							{describeNode(node, now, t)}
						</p>
					</div>
				</section>
				<Separator orientation="vertical" className="mx-0 h-8" />
				{reporting && (
					<section
						className={cn(
							"flex flex-1 items-center justify-between gap-3",
							node.stale && "opacity-50",
						)}
					>
						<Reading
							label={t("metric.uptime")}
							value={formatDuration(node.uptimeSec, t)}
							className="w-20"
						/>
						<UsageReadings node={node} />
						<RateReadings node={node} traffic={traffic} className="w-16" />
						<Reading
							label={t("node.lastReport")}
							value={
								node.asOf ? formatTime(Date.parse(node.asOf), now) : UNKNOWN
							}
							className="w-20"
						/>
					</section>
				)}
			</NodeLink>
		</Card>
	);
}

export default memo(ServerCardInline);
