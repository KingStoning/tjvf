import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import GroupSwitch from "@/components/GroupSwitch";
import { AlertList, SEVERITIES } from "@/features/alerts/AlertList";
import { ALL_GROUPS } from "@/features/servers/selectors";
import { useRestoreScroll } from "@/features/servers/use-list-preferences";
import { useAlerts } from "@/hooks/use-monitoring";
import { useSession } from "@/hooks/use-session";

export default function Alerts() {
	const { t } = useTranslation();
	const { data: session } = useSession();
	const { data } = useAlerts();
	const [group, setGroup] = useState(ALL_GROUPS);
	const [severity, setSeverity] = useState("");
	const tabs = useMemo(
		() => [ALL_GROUPS, ...(session?.groups ?? []).map((item) => item.name)],
		[session?.groups],
	);
	useRestoreScroll(data !== undefined);

	return (
		<div className="mx-auto flex w-full max-w-5xl flex-col gap-4">
			<h1 className="text-xl font-semibold">{t("alerts.title")}</h1>
			<div className="flex items-center justify-between gap-2">
				<GroupSwitch tabs={tabs} currentTab={group} setCurrentTab={setGroup} />
				<select
					aria-label={t("alerts.severityLabel")}
					value={severity}
					onChange={(e) => setSeverity(e.target.value)}
					className="h-8 shrink-0 rounded-full border bg-card px-3 text-sm font-medium shadow-xs"
				>
					<option value="">{t("alerts.allSeverities")}</option>
					{SEVERITIES.map((value) => (
						<option key={value} value={value}>
							{t(`alerts.severity.${value}`)}
						</option>
					))}
				</select>
			</div>
			<AlertList
				group={group === ALL_GROUPS ? undefined : group}
				severity={severity || undefined}
			/>
		</div>
	);
}
