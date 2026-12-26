// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { memo } from "react";
import { useTranslation } from "react-i18next";
import {
	RateReadings,
	StateMark,
	UsageReadings,
} from "@/features/servers/node-readings";
import { describeNode, hasReadings } from "@/features/servers/node-state";
import { countryFlag } from "@/lib/country";
import { cn } from "@/lib/utils";
import type { Node } from "@/types/api";
import { NodeLink } from "./NodeLink";
import { Card } from "./ui/card";

/** 沿用原主题卡片的结构与尺寸。原计费信息的位置改为状态说明。 */
function ServerCard({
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
	const description = describeNode(node, now, t);
	const flag = countryFlag(node.country);

	return (
		<Card
			asChild
			className={cn(
				"flex flex-col items-center justify-start p-3 md:px-5 lg:flex-row",
				reporting
					? "gap-3 transition-all hover:shadow-sm hover:ring-stone-300 dark:hover:ring-stone-700"
					: "min-h-[93px] gap-3 transition-colors hover:bg-accent/50 sm:gap-0 lg:min-h-[61px]",
			)}
		>
			<NodeLink nodeId={node.id}>
				<section
					className="grid max-w-full items-center gap-2 lg:w-40"
					style={{ gridTemplateColumns: "auto auto minmax(0, 1fr)" }}
				>
					<StateMark state={node.state} />
					<div className="relative flex flex-col">
						<p
							title={node.name}
							className="line-clamp-2 break-normal text-xs font-bold tracking-tight wrap-anywhere"
						>
							{flag && (
								<span aria-hidden="true" className="mr-1">
									{flag}
								</span>
							)}
							{node.name}
						</p>
						<p className="hidden text-[10px] text-muted-foreground lg:block">
							{description}
						</p>
					</div>
				</section>
				<p
					className={cn(
						"text-[10px] text-muted-foreground lg:hidden",
						reporting && "-mt-2",
					)}
				>
					{description}
				</p>
				{reporting && (
					<div
						className={cn(
							"flex flex-col items-center gap-2 lg:items-start",
							node.stale && "opacity-50",
						)}
					>
						<section className="grid grid-cols-5 items-center gap-3">
							<UsageReadings node={node} />
							<RateReadings node={node} traffic={traffic} />
						</section>
					</div>
				)}
			</NodeLink>
		</Card>
	);
}

export default memo(ServerCard);
