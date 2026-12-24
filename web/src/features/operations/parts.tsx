import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import type {
	Feature,
	OperationsDevice,
	TerminalState,
	UpdateState,
} from "@/types/operations";

const TONES = {
	good: "border-transparent bg-green-800 text-white",
	warn: "border-transparent bg-orange-700 text-white",
	bad: "border-transparent bg-red-700 text-white",
	plain: "",
};
export type Tone = keyof typeof TONES;

export const TERMINAL_TONE: Record<TerminalState, Tone> = {
	ready: "good",
	unverified: "warn",
	unbound: "warn",
	no_service: "plain",
	monitor_only: "plain",
	unknown: "plain",
};

export const UPDATE_TONE: Record<UpdateState, Tone> = {
	ready: "good",
	needs_migration: "warn",
	blocked: "bad",
	not_applicable: "plain",
	unknown: "plain",
};

/** 状态标签。始终带文字，不只靠颜色区分。 */
export function StateBadge({
	tone,
	children,
}: {
	tone: Tone;
	children: ReactNode;
}) {
	return (
		<Badge
			variant="outline"
			className={cn("rounded-[6px] px-1.5 whitespace-nowrap", TONES[tone])}
		>
			{children}
		</Badge>
	);
}

export function PanelHeader({
	title,
	hint,
	action,
}: {
	title: string;
	hint: string;
	action?: ReactNode;
}) {
	return (
		<div className="mb-3 flex items-center justify-between gap-3">
			<div>
				<h2 className="font-semibold">{title}</h2>
				<p className="text-sm text-muted-foreground">{hint}</p>
			</div>
			{action}
		</div>
	);
}

/** 功能不能使用时说明原因。设备状态仍照常显示。 */
export function FeatureNotice({
	feature,
	off,
}: {
	feature: Feature;
	off: string;
}) {
	const { t } = useTranslation();
	if (feature.status === "ok") return null;
	return (
		<p
			role="status"
			className={cn(
				"mb-3 text-sm",
				feature.status === "off"
					? "text-muted-foreground"
					: "text-red-600 dark:text-red-500",
			)}
		>
			{feature.status === "off"
				? off
				: t("operations.feature.problem", { reason: feature.message })}
		</p>
	);
}

export function DeviceCell({ device }: { device: OperationsDevice }) {
	return (
		<>
			<p className="font-medium wrap-anywhere">{device.name}</p>
			<p className="text-xs text-muted-foreground wrap-anywhere">{device.id}</p>
		</>
	);
}

/** “旧机采集器 · 1.2.0”。没有报告版本时明确写出版本未知。 */
export function useProbeText() {
	const { t } = useTranslation();
	return (type: string, version: string | null | undefined) => {
		const name = t(`operations.probe.types.${type || "unknown"}`);
		return type === "snmpv3" || type === "reachability"
			? name
			: `${name} · ${version ?? t("operations.probe.unknownVersion")}`;
	};
}
