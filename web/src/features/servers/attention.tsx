import {
	CircleStackIcon,
	CpuChipIcon,
	ExclamationTriangleIcon,
	XCircleIcon,
} from "@heroicons/react/20/solid";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "@/components/ui/popover";
import { formatDuration } from "@/lib/format";
import { useOpenNode } from "@/lib/navigation";
import { cn } from "@/lib/utils";
import type { Node } from "@/types/api";
import { reportAge } from "./node-state";
import { type AttentionItem, selectAttention } from "./selectors";

const VISIBLE = 3;
const ICONS = {
	offline: XCircleIcon,
	disk: CircleStackIcon,
	mem: CpuChipIcon,
};

/** 需要关注的设备。宽屏直接列出前几项，其余收在弹出列表中，不改变下方布局。 */
export function Attention({ nodes, now }: { nodes: Node[]; now: number }) {
	const { t } = useTranslation();
	const items = useMemo(() => selectAttention(nodes), [nodes]);
	if (items.length === 0) return null;
	return (
		<div className="flex min-w-0 items-center justify-end gap-2">
			{items.slice(0, VISIBLE).map((item) => (
				<Item
					key={`${item.node.id}-${item.kind}`}
					item={item}
					now={now}
					className="hidden h-8 max-w-56 rounded-full border bg-white px-2.5 text-xs shadow-xs lg:flex dark:bg-black"
				/>
			))}
			<Popover>
				<PopoverTrigger asChild>
					<button
						type="button"
						className="flex h-8 shrink-0 items-center gap-1.5 rounded-full border bg-white px-3 text-xs font-medium shadow-xs dark:bg-black"
					>
						<ExclamationTriangleIcon
							aria-hidden="true"
							className="size-4 text-red-600 dark:text-red-500"
						/>
						{t("attention.count", { count: items.length })}
					</button>
				</PopoverTrigger>
				<PopoverContent
					align="end"
					aria-label={t("attention.title")}
					className="max-h-80 w-80 max-w-[calc(100vw-2rem)] overflow-y-auto p-1"
				>
					{items.map((item) => (
						<Item
							key={`${item.node.id}-${item.kind}`}
							item={item}
							now={now}
							className="flex w-full rounded-md px-2.5 py-2 text-xs"
						/>
					))}
				</PopoverContent>
			</Popover>
		</div>
	);
}

function Item({
	item,
	now,
	className,
}: {
	item: AttentionItem;
	now: number;
	className: string;
}) {
	const { t } = useTranslation();
	const open = useOpenNode();
	const Icon = ICONS[item.kind];
	const age = reportAge(item.node, now);
	const reason =
		item.kind === "offline"
			? t("attention.offline", { duration: formatDuration(age, t) })
			: t(`attention.${item.kind}`, { value: item.value?.toFixed(1) });
	return (
		<button
			type="button"
			onClick={() => open(item.node.id)}
			className={cn(
				"items-center gap-1.5 text-left hover:bg-accent",
				className,
			)}
		>
			<Icon
				aria-hidden="true"
				className="size-3.5 shrink-0 text-red-600 dark:text-red-500"
			/>
			<span className="min-w-0 flex-1 truncate font-medium">
				{item.node.name}
			</span>
			<span className="shrink-0 text-muted-foreground tabular-nums">
				{reason}
			</span>
		</button>
	);
}
