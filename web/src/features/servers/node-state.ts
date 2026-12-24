import {
	CheckCircleIcon,
	ClockIcon,
	EllipsisHorizontalCircleIcon,
	ExclamationTriangleIcon,
	SignalIcon,
	XCircleIcon,
} from "@heroicons/react/20/solid";
import type { TFunction } from "i18next";
import type { ComponentType, SVGProps } from "react";
import { formatDuration, formatTime, parseTime } from "@/lib/format";
import type { Node, NodeState } from "@/types/api";

interface StateMeta {
	icon: ComponentType<SVGProps<SVGSVGElement>>;
	dot: string;
	color: string;
	badge: string;
}

/** 每种状态同时有图标、文字和颜色，不单靠颜色区分。 */
export const STATE_META: Record<NodeState, StateMeta> = {
	online: {
		icon: CheckCircleIcon,
		dot: "bg-green-500",
		color: "text-green-600 dark:text-green-500",
		badge: "bg-green-800",
	},
	delayed: {
		icon: ClockIcon,
		dot: "bg-orange-400",
		color: "text-orange-600 dark:text-orange-400",
		badge: "bg-orange-700",
	},
	offline: {
		icon: XCircleIcon,
		dot: "bg-red-500",
		color: "text-red-600 dark:text-red-500",
		badge: "bg-red-600",
	},
	source_error: {
		icon: ExclamationTriangleIcon,
		dot: "bg-purple-500",
		color: "text-purple-600 dark:text-purple-400",
		badge: "bg-purple-700",
	},
	pending: {
		icon: EllipsisHorizontalCircleIcon,
		dot: "bg-stone-400",
		color: "text-stone-500 dark:text-stone-400",
		badge: "bg-stone-600",
	},
	reachable: {
		icon: SignalIcon,
		dot: "bg-blue-500",
		color: "text-blue-600 dark:text-blue-400",
		badge: "bg-blue-700",
	},
};

/** 失联与待接入的设备没有可信的当前读数。 */
export const hasReadings = (node: Node) =>
	node.state !== "offline" && node.state !== "pending";

/** 距最近上报的秒数。now 取服务端快照时间，不受浏览器时钟影响。 */
export function reportAge(node: Node, now: number) {
	const at = parseTime(node.asOf);
	return at === null ? null : Math.max(0, (now - at) / 1000);
}

/** 卡片第二行：状态加上当前最有用的一项信息。 */
export function describeNode(node: Node, now: number, t: TFunction) {
	const age = reportAge(node, now);
	const ago = age === null ? null : formatDuration(age, t);
	const detail = (() => {
		switch (node.state) {
			case "online":
				return node.uptimeSec === null
					? null
					: t("node.running", { duration: formatDuration(node.uptimeSec, t) });
			case "delayed":
			case "offline":
				return ago && t("node.reportedAgo", { duration: ago });
			case "source_error":
				return node.asOf === null
					? null
					: t("node.dataAt", {
							time: formatTime(Date.parse(node.asOf), now).slice(0, -3),
						});
			case "pending":
				return t("node.waiting");
			case "reachable":
				return t("node.pingOnly");
		}
	})();
	return [
		node.maintenance ? t("node.maintenance") : null,
		t(`state.${node.state}`),
		detail,
	]
		.filter(Boolean)
		.join(" · ");
}
