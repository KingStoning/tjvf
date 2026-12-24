import { useTranslation } from "react-i18next";
import { UNKNOWN } from "@/lib/format";
import type { TaskResult } from "@/types/operations";
import { StateBadge, TASK_TONE } from "./parts";

/** 逐台结果。版本依次为升级前、目标与实际，没有确认的显示 —。 */
export function Results({ items }: { items: TaskResult[] }) {
	const { t } = useTranslation();
	const wording = (code: string, message: string) =>
		t(`reasonCode.${code}`, { defaultValue: message });
	return (
		<ul className="flex max-h-80 flex-col divide-y overflow-y-auto rounded-md border text-sm">
			{items.map((item) => (
				<li key={item.device_id} className="flex flex-col gap-1 p-3">
					<div className="flex items-start justify-between gap-2">
						<div>
							<p className="font-medium wrap-anywhere">{item.device_name}</p>
							<p className="text-xs text-muted-foreground wrap-anywhere">
								{item.device_id}
								{item.wave > 0 &&
									` · ${t("operations.task.wave", { count: item.wave })}`}
							</p>
						</div>
						<StateBadge tone={TASK_TONE[item.status]}>
							{t(`operations.task.statuses.${item.status}`)}
						</StateBadge>
					</div>
					{item.target_version && (
						<p className="text-xs text-muted-foreground tabular-nums">
							{t("operations.task.versions", {
								previous: item.previous_version ?? UNKNOWN,
								target: item.target_version,
								observed: item.observed_version ?? UNKNOWN,
							})}
							{item.duration_ms !== null &&
								` · ${t("operations.task.seconds", {
									count: Math.round(item.duration_ms / 1000),
								})}`}
						</p>
					)}
					{(item.reasons.length > 0
						? item.reasons
						: item.error_code
							? [{ code: item.error_code, message: item.error_message ?? "" }]
							: []
					).map((reason) => (
						<p key={reason.code} className="text-xs wrap-anywhere">
							{wording(reason.code, reason.message)}
						</p>
					))}
					{item.result && (
						<dl className="grid grid-cols-[auto_1fr] gap-x-3 text-xs">
							{Object.entries(item.result).map(([name, value]) => (
								<div key={name} className="contents">
									<dt className="text-muted-foreground">{name}</dt>
									<dd className="tabular-nums wrap-anywhere">
										{value === null ? UNKNOWN : String(value)}
									</dd>
								</div>
							))}
						</dl>
					)}
					{(item.stdout || item.stderr) && (
						<pre className="max-h-40 overflow-auto rounded bg-muted p-2 text-xs whitespace-pre-wrap">
							{[item.stdout, item.stderr].filter(Boolean).join("\n")}
						</pre>
					)}
				</li>
			))}
		</ul>
	);
}
