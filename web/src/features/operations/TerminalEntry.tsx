import { CommandLineIcon } from "@heroicons/react/20/solid";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { OpsEntry } from "@/features/ops/OpsEntry";
import { useOperations } from "@/hooks/use-operations";
import type { Node } from "@/types/api";
import { TerminalDialog } from "./TerminalDialog";

/** 详情页的终端入口。管理员始终可以查看条件；普通用户没有入口，服务端同样拒绝。 */
export function TerminalEntry({ node }: { node: Node }) {
	const { t } = useTranslation();
	const { data } = useOperations();
	const [open, setOpen] = useState(false);
	// 没有启用新的终端功能时，沿用原有的运维入口。
	const legacy = !data || data.features.terminal.status === "off";
	return (
		<div className="flex gap-2">
			{legacy && <OpsEntry node={node} />}
			{data && (
				<Button
					variant="outline"
					size="sm"
					className="rounded-full"
					onClick={() => setOpen(true)}
				>
					<CommandLineIcon aria-hidden="true" />
					{t("operations.terminal.title")}
				</Button>
			)}
			{open && (
				<TerminalDialog
					nodeId={node.id}
					name={node.name}
					onClose={() => setOpen(false)}
				/>
			)}
		</div>
	);
}

/** 当前账号可以直接打开终端的设备。 */
export function useTerminalNodes(): Set<string> {
	const { data } = useOperations();
	return new Set(
		data?.features.terminal.status === "ok"
			? data.items
					.filter(
						({ terminal }) =>
							terminal.state === "ready" && terminal.access === "allowed",
					)
					.map(({ id }) => id)
			: [],
	);
}

/** 列表中的快捷入口。卡片本身是链接，按钮放在链接之外，避免互相嵌套。 */
export function WithTerminal({
	node,
	available,
	children,
}: {
	node: Node;
	available: boolean;
	children: ReactNode;
}) {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	if (!available) return children;
	return (
		<div className="relative [&>a]:h-full [&>a]:pr-10">
			{children}
			<button
				type="button"
				title={t("operations.terminal.title")}
				aria-label={t("operations.terminal.of", { name: node.name })}
				onClick={() => setOpen(true)}
				className="absolute top-2 right-2 rounded-md p-1 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
			>
				<CommandLineIcon aria-hidden="true" className="size-4" />
			</button>
			{open && (
				<TerminalDialog
					nodeId={node.id}
					name={node.name}
					onClose={() => setOpen(false)}
				/>
			)}
		</div>
	);
}
