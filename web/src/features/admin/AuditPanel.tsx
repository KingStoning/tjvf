import { useTranslation } from "react-i18next";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "@/components/ui/table";
import { formatTime, UNKNOWN } from "@/lib/format";
import { cn } from "@/lib/utils";
import { AdminSection } from "./parts";
import { useAudit } from "./use-admin";

export function AuditPanel() {
	const { t } = useTranslation();
	const query = useAudit();
	return (
		<AdminSection
			query={query}
			isEmpty={(data) => data.items.length === 0}
			empty={t("admin.audit.none")}
		>
			{(data) => (
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead>{t("admin.audit.time")}</TableHead>
							<TableHead>{t("admin.audit.actor")}</TableHead>
							<TableHead>{t("admin.audit.event")}</TableHead>
							<TableHead>{t("admin.audit.target")}</TableHead>
							<TableHead>{t("admin.audit.result")}</TableHead>
							<TableHead>{t("admin.audit.detail")}</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{data.items.map((record) => (
							<TableRow
								key={`${record.auditId}${record.event}${record.target}`}
							>
								<TableCell className="whitespace-nowrap tabular-nums">
									{formatTime(Date.parse(record.time))}
								</TableCell>
								<TableCell className="wrap-anywhere">{record.actor}</TableCell>
								<TableCell className="whitespace-nowrap">
									{t(`admin.audit.events.${record.event}`, {
										defaultValue: record.event,
									})}
								</TableCell>
								<TableCell className="min-w-24 wrap-anywhere">
									{record.target || UNKNOWN}
								</TableCell>
								<TableCell
									className={cn("whitespace-nowrap", {
										"text-red-600 dark:text-red-500": [
											"failed",
											"denied",
										].includes(record.result),
									})}
								>
									{t(`admin.audit.results.${record.result}`)}
								</TableCell>
								<TableCell className="min-w-32 text-xs">
									<p className="wrap-anywhere">
										{[
											record.ticket &&
												t("admin.audit.ticket", { ticket: record.ticket }),
											record.detail,
										]
											.filter(Boolean)
											.join(" · ") || UNKNOWN}
									</p>
									<p className="text-muted-foreground">{record.auditId}</p>
								</TableCell>
							</TableRow>
						))}
					</TableBody>
				</Table>
			)}
		</AdminSection>
	);
}
