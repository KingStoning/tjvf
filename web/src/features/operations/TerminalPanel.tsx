import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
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
import type { OperationsDevice } from "@/types/operations";
import {
	DeviceCell,
	FeatureNotice,
	PanelHeader,
	StateBadge,
	TERMINAL_TONE,
	useDeviceFilter,
} from "./parts";
import { TerminalDialog } from "./TerminalDialog";
import { RegisterForm, VerifyForm } from "./TerminalForms";

type Action = "register" | "verify" | "open";

/** 每台设备的终端条件。设备有没有服务与账号有没有权限分两列显示。 */
export function TerminalPanel() {
	const { t } = useTranslation();
	const query = useOperations();
	const [open, setOpen] = useState<{
		action: Action;
		device: OperationsDevice;
	} | null>(null);
	const { shown, input } = useDeviceFilter(query.data?.items ?? []);
	const close = () => setOpen(null);
	const enabled = query.data?.features.terminal.status === "ok";
	return (
		<section>
			<PanelHeader
				title={t("operations.terminal.title")}
				hint={t("operations.terminal.hint")}
			/>
			{query.data && (
				<FeatureNotice
					feature={query.data.features.terminal}
					off={t("operations.terminal.off")}
				/>
			)}
			{input}
			<AdminSection
				query={query}
				isEmpty={(data) => data.items.length === 0}
				empty={t("admin.devices.none")}
			>
				{() => (
					<Table>
						<TableHeader>
							<TableRow>
								<TableHead>{t("admin.devices.name")}</TableHead>
								<TableHead>{t("operations.terminal.service")}</TableHead>
								<TableHead>{t("operations.terminal.access")}</TableHead>
								<TableHead className="text-right">
									{t("admin.actions")}
								</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody>
							{shown.map((device) => (
								<DeviceRow
									key={device.id}
									device={device}
									enabled={enabled}
									onAction={(action) => setOpen({ action, device })}
								/>
							))}
						</TableBody>
					</Table>
				)}
			</AdminSection>
			{open?.action === "register" && (
				<RegisterForm device={open.device} enabled={enabled} onClose={close} />
			)}
			{open?.action === "verify" && (
				<VerifyForm device={open.device} onClose={close} />
			)}
			{open?.action === "open" && (
				<TerminalDialog
					nodeId={open.device.id}
					name={open.device.name}
					onClose={close}
				/>
			)}
		</section>
	);
}

function DeviceRow({
	device,
	enabled,
	onAction,
}: {
	device: OperationsDevice;
	enabled: boolean;
	onAction: (action: Action) => void;
}) {
	const { t } = useTranslation();
	const { state, access, asset, active } = device.terminal;
	const actions: Action[] = ["register"];
	if (enabled && state === "unverified") actions.unshift("verify");
	if (enabled && state === "ready") actions.unshift("open");
	return (
		<TableRow>
			<TableCell className="min-w-36">
				<DeviceCell device={device} />
			</TableCell>
			<TableCell className="min-w-44">
				<StateBadge tone={TERMINAL_TONE[state]}>
					{t(`operations.terminal.states.${state}`)}
				</StateBadge>
				<p className="mt-1 text-xs text-muted-foreground wrap-anywhere">
					{asset?.issue
						? t(`operations.terminal.issues.${asset.issue}`)
						: t(`operations.terminal.stateHints.${state}`)}
				</p>
				{asset && (
					<p className="text-xs text-muted-foreground wrap-anywhere">
						{t("operations.terminal.boundTo", { name: asset.name })}
						{asset.method &&
							` · ${t(`operations.terminal.methods.${asset.method}`)}`}
					</p>
				)}
			</TableCell>
			<TableCell className="whitespace-nowrap">
				{t(`operations.terminal.accesses.${access}`)}
				{active > 0 && (
					<p className="text-xs text-muted-foreground">
						{t("operations.terminal.live", { count: active })}
					</p>
				)}
			</TableCell>
			<TableCell>
				<div className="flex justify-end gap-2">
					{actions.map((action) => (
						<Button
							key={action}
							variant="outline"
							size="sm"
							onClick={() => onAction(action)}
						>
							{t(`operations.terminal.actions.${action}`)}
							<span className="sr-only">{device.name}</span>
						</Button>
					))}
				</div>
			</TableCell>
		</TableRow>
	);
}
