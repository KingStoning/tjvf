import {
	CheckCircleIcon,
	ExclamationCircleIcon,
} from "@heroicons/react/20/solid";
import { useTranslation } from "react-i18next";
import { NodeLink } from "@/components/NodeLink";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { BackendErrorState } from "@/features/servers/server-states";
import { useAlerts } from "@/hooks/use-monitoring";
import { formatDuration, formatTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Alert } from "@/types/api";

export const SEVERITIES = [
	"disaster",
	"high",
	"average",
	"warning",
	"info",
] as const;

export interface AlertFilters {
	nodeId?: string;
	group?: string;
	severity?: string;
}

const matches = (alert: Alert, { nodeId, group, severity }: AlertFilters) =>
	(!nodeId || alert.nodeId === nodeId) &&
	(!group || alert.groups.some((item) => item.name === group)) &&
	(!severity || alert.severity === severity);

/** 当前告警在前，近 7 天已恢复的在后。同一设备的同类事件由服务端合并。 */
export function AlertList(filters: AlertFilters) {
	const { t } = useTranslation();
	const { data, error, refetch } = useAlerts();
	if (!data) {
		return error ? (
			<BackendErrorState error={error} onRetry={refetch} />
		) : (
			<p role="status" className="py-10 text-center text-sm font-semibold">
				{t("loading")}
			</p>
		);
	}
	const alerts = data.items.filter((alert) => matches(alert, filters));
	if (alerts.length === 0) {
		return (
			<p
				role="status"
				className="flex flex-col items-center gap-2 py-10 text-sm text-muted-foreground"
			>
				<CheckCircleIcon
					aria-hidden="true"
					className="size-7 text-green-600 dark:text-green-500"
				/>
				{t("alerts.none")}
			</p>
		);
	}
	return (
		<ul className="flex flex-col gap-2">
			{alerts.map((alert) => (
				<AlertRow key={alert.id} alert={alert} showNode={!filters.nodeId} />
			))}
		</ul>
	);
}

function AlertRow({ alert, showNode }: { alert: Alert; showNode: boolean }) {
	const { t } = useTranslation();
	const active = alert.status === "active";
	const Icon = active ? ExclamationCircleIcon : CheckCircleIcon;
	const event = t(`alerts.event.${alert.event}`, {
		defaultValue: alert.summary,
	});
	return (
		<Card asChild className="flex items-center gap-3 p-3 md:px-5">
			<li>
				<Icon
					aria-hidden="true"
					className={cn(
						"size-5 shrink-0",
						active
							? "text-red-600 dark:text-red-500"
							: "text-green-600 dark:text-green-500",
					)}
				/>
				<div className="flex min-w-0 flex-1 flex-col gap-0.5">
					<p className="text-sm font-semibold wrap-anywhere">
						{event}
						{showNode && (
							<>
								{" · "}
								{alert.groups.length > 0 ? (
									<NodeLink
										nodeId={alert.nodeId}
										className="underline-offset-4 hover:underline"
									>
										{alert.nodeName}
									</NodeLink>
								) : (
									alert.nodeName
								)}
							</>
						)}
					</p>
					<p className="text-xs text-muted-foreground tabular-nums">
						{t(active ? "alerts.activeSince" : "alerts.resolvedAfter", {
							time: formatTime(Date.parse(alert.startedAt)),
							duration: formatDuration(alert.durationSec, t, 2),
						})}
						{alert.suppressed && ` · ${t("alerts.suppressed")}`}
					</p>
				</div>
				<div className="flex shrink-0 flex-col items-end gap-1 sm:flex-row sm:items-center">
					<Badge variant="outline" className="rounded-[6px] px-1.5">
						{t(`alerts.severity.${alert.severity}`)}
					</Badge>
					<Badge
						variant={active ? "default" : "secondary"}
						className={cn(
							"rounded-[6px] px-1.5",
							active && "bg-red-600 text-white hover:bg-red-600",
						)}
					>
						{t(active ? "alerts.active" : "alerts.resolved")}
					</Badge>
				</div>
			</li>
		</Card>
	);
}
