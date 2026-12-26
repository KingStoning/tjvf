// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useTranslation } from "react-i18next";
import ServerCard from "@/components/ServerCard";
import ServerCardInline from "@/components/ServerCardInline";
import { Button } from "@/components/ui/button";
import {
	useTerminalNodes,
	WithTerminal,
} from "@/features/operations/TerminalEntry";
import type { Node } from "@/types/api";
import { EmptyState } from "./server-states";

export function ServerList({
	nodes,
	inline,
	traffic,
	now,
	onClearFilters,
}: {
	nodes: Node[];
	inline: boolean;
	/** 用本月流量代替实时速率。 */
	traffic: boolean;
	now: number;
	onClearFilters: () => void;
}) {
	const { t } = useTranslation();
	const terminals = useTerminalNodes();
	if (nodes.length === 0) {
		return (
			<EmptyState
				kind="noMatch"
				action={
					<Button
						variant="outline"
						size="sm"
						className="mt-2"
						onClick={onClearFilters}
					>
						{t("empty.noMatch.clear")}
					</Button>
				}
			/>
		);
	}
	return (
		<>
			{nodes.every((node) => node.state === "pending") && (
				<EmptyState kind="waiting" className="min-h-0" />
			)}
			{inline ? (
				<section className="scrollbar-hidden mt-6 flex flex-col gap-2 overflow-x-scroll p-px server-inline-list">
					{nodes.map((node) => (
						<WithTerminal
							key={node.id}
							node={node}
							available={terminals.has(node.id)}
						>
							<ServerCardInline now={now} node={node} traffic={traffic} />
						</WithTerminal>
					))}
				</section>
			) : (
				<section className="mt-6 grid grid-cols-1 gap-2 md:grid-cols-2 server-card-list">
					{nodes.map((node) => (
						<WithTerminal
							key={node.id}
							node={node}
							available={terminals.has(node.id)}
						>
							<ServerCard now={now} node={node} traffic={traffic} />
						</WithTerminal>
					))}
				</section>
			)}
		</>
	);
}
