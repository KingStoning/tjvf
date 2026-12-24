import { useTranslation } from "react-i18next";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "@/components/ui/table";
import { AdminSection } from "@/features/admin/parts";
import { useOperations } from "@/hooks/use-operations";
import { UNKNOWN } from "@/lib/format";
import {
	DeviceCell,
	FeatureNotice,
	PanelHeader,
	StateBadge,
	UPDATE_TONE,
	useProbeText,
} from "./parts";

/** 每台设备的采集程序版本与升级条件。 */
export function VersionPanel() {
	const { t } = useTranslation();
	const query = useOperations();
	const probeText = useProbeText();
	return (
		<section>
			<PanelHeader
				title={t("operations.update.title")}
				hint={t("operations.update.hint")}
			/>
			{query.data && (
				<FeatureNotice
					feature={query.data.features.updates}
					off={t("operations.update.off")}
				/>
			)}
			<AdminSection
				query={query}
				isEmpty={(data) => data.items.length === 0}
				empty={t("admin.devices.none")}
			>
				{(data) => (
					<Table>
						<TableHeader>
							<TableRow>
								<TableHead>{t("admin.devices.name")}</TableHead>
								<TableHead>{t("operations.probe.label")}</TableHead>
								<TableHead>{t("operations.update.condition")}</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody>
							{data.items.map((device) => (
								<TableRow key={device.id}>
									<TableCell className="min-w-36">
										<DeviceCell device={device} />
									</TableCell>
									<TableCell className="min-w-40">
										<p>{probeText(device.probe.type, device.probe.version)}</p>
										<p className="text-xs text-muted-foreground wrap-anywhere">
											{device.probe.platform || UNKNOWN}
										</p>
									</TableCell>
									<TableCell className="min-w-44">
										<StateBadge tone={UPDATE_TONE[device.update.state]}>
											{t(`operations.update.states.${device.update.state}`)}
										</StateBadge>
										<p className="mt-1 text-xs text-muted-foreground">
											{device.update.reasons
												.map((reason) =>
													t(`operations.update.reasons.${reason}`),
												)
												.join(t("listSeparator"))}
										</p>
									</TableCell>
								</TableRow>
							))}
						</TableBody>
					</Table>
				)}
			</AdminSection>
		</section>
	);
}
