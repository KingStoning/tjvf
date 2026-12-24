import { useState } from "react";
import { useTranslation } from "react-i18next";
import TabSwitch from "@/components/TabSwitch";
import { AssistPanel } from "@/features/admin/AssistPanel";
import { AuditPanel } from "@/features/admin/AuditPanel";
import { Devices } from "@/features/admin/Devices";
import { MaintenancePanel } from "@/features/admin/MaintenancePanel";

const PANELS = {
	devices: Devices,
	assist: AssistPanel,
	maintenance: MaintenancePanel,
	audit: AuditPanel,
};
type Tab = keyof typeof PANELS;
const TABS = Object.keys(PANELS) as Tab[];

export default function Admin() {
	const { t } = useTranslation();
	const [tab, setTab] = useState<Tab>("devices");
	const Panel = PANELS[tab];
	return (
		<div className="mx-auto flex w-full max-w-5xl flex-col gap-4">
			<h1 className="text-xl font-semibold">{t("admin.title")}</h1>
			<div className="flex">
				<TabSwitch
					label={t("admin.title")}
					tabs={TABS}
					currentTab={tab}
					setCurrentTab={setTab}
					renderTab={(value) => t(`admin.tabs.${value}`)}
				/>
			</div>
			<div>
				<Panel />
			</div>
		</div>
	);
}
