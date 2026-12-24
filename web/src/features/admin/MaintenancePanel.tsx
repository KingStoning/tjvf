import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Field } from "@/components/Field";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "@/components/ui/table";
import { createMaintenance, endMaintenance } from "@/lib/api";
import { formatTime } from "@/lib/format";
import type { AdminDevice, Maintenance } from "@/types/api";
import { ActionDialog, AdminSection, selectClass } from "./parts";
import { useAdminAction, useAdminDevices, useMaintenance } from "./use-admin";

/** 分钟。服务端允许 5 分钟到 7 天。 */
const DURATIONS = [30, 60, 120, 240, 480, 1440, 2880, 10080];

export function MaintenancePanel() {
	const { t } = useTranslation();
	const query = useMaintenance();
	const devices = useAdminDevices().data?.items ?? [];
	const active = devices.filter((device) => device.status === "active");
	const names = new Map(devices.map((device) => [device.id, device.name]));
	const [creating, setCreating] = useState(false);
	const [ending, setEnding] = useState<Maintenance | null>(null);

	return (
		<>
			<div className="mb-3 flex items-center justify-between gap-3">
				<p className="text-sm text-muted-foreground">
					{t("admin.maintenance.hint")}
				</p>
				<Button
					size="sm"
					disabled={active.length === 0}
					onClick={() => setCreating(true)}
				>
					{t("admin.maintenance.create")}
				</Button>
			</div>
			<AdminSection
				query={query}
				isEmpty={(data) => data.items.length === 0}
				empty={t("admin.maintenance.none")}
			>
				{(data) => (
					<Table>
						<TableHeader>
							<TableRow>
								<TableHead>{t("admin.maintenance.devices")}</TableHead>
								<TableHead>{t("admin.reason")}</TableHead>
								<TableHead>{t("admin.maintenance.period")}</TableHead>
								<TableHead className="text-right">
									{t("admin.actions")}
								</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody>
							{data.items.map((item) => (
								<TableRow key={item.id}>
									<TableCell className="min-w-44 wrap-anywhere">
										{item.nodes
											.map((id) => names.get(id) ?? id)
											.join(t("listSeparator"))}
									</TableCell>
									<TableCell className="min-w-32 wrap-anywhere">
										{item.reason}
									</TableCell>
									<TableCell className="whitespace-nowrap tabular-nums">
										{formatTime(Date.parse(item.startsAt))}
										<br />
										{formatTime(Date.parse(item.endsAt))}
									</TableCell>
									<TableCell className="text-right">
										{Date.parse(item.endsAt) > Date.now() ? (
											<Button
												variant="outline"
												size="sm"
												onClick={() => setEnding(item)}
											>
												{t("admin.maintenance.end")}
											</Button>
										) : (
											<span className="text-muted-foreground">
												{t("admin.maintenance.ended")}
											</span>
										)}
									</TableCell>
								</TableRow>
							))}
						</TableBody>
					</Table>
				)}
			</AdminSection>
			{creating && (
				<CreateForm devices={active} onClose={() => setCreating(false)} />
			)}
			{ending && <EndForm item={ending} onClose={() => setEnding(null)} />}
		</>
	);
}

function CreateForm({
	devices,
	onClose,
}: {
	devices: AdminDevice[];
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const [selected, setSelected] = useState<string[]>([]);
	const [durationMin, setDurationMin] = useState(60);
	const [reason, setReason] = useState("");
	const action = useAdminAction(() =>
		createMaintenance({
			nodeIds: selected,
			durationMin,
			reason: reason.trim(),
		}),
	);
	return (
		<ActionDialog
			title={t("admin.maintenance.create")}
			description={t("admin.maintenance.createHint")}
			submitLabel={t("admin.maintenance.start")}
			pending={action.isPending || selected.length === 0}
			error={action.error}
			onSubmit={() => action.mutate(undefined, { onSuccess: onClose })}
			onClose={onClose}
		>
			<fieldset>
				<legend className="mb-1.5 text-sm font-medium">
					{t("admin.maintenance.choose", { count: selected.length })}
				</legend>
				<div className="max-h-48 overflow-y-auto rounded-md border p-2">
					{devices.map(({ id, name }) => (
						<label
							key={id}
							className="flex items-center gap-2 rounded px-1.5 py-1 text-sm hover:bg-accent"
						>
							<input
								type="checkbox"
								className="size-4 shrink-0"
								checked={selected.includes(id)}
								onChange={(e) =>
									setSelected(
										e.target.checked
											? [...selected, id]
											: selected.filter((item) => item !== id),
									)
								}
							/>
							<span className="wrap-anywhere">{name}</span>
						</label>
					))}
				</div>
			</fieldset>
			<Field label={t("admin.maintenance.duration")}>
				<select
					value={durationMin}
					onChange={(e) => setDurationMin(Number(e.target.value))}
					className={selectClass}
				>
					{DURATIONS.map((minutes) => (
						<option key={minutes} value={minutes}>
							{minutes < 60
								? t("time.minute", { count: minutes })
								: minutes < 1440
									? t("time.hour", { count: minutes / 60 })
									: t("time.day", { count: minutes / 1440 })}
						</option>
					))}
				</select>
			</Field>
			<Field label={t("admin.reason")}>
				<Input
					required
					maxLength={200}
					value={reason}
					onChange={(e) => setReason(e.target.value)}
				/>
			</Field>
		</ActionDialog>
	);
}

function EndForm({
	item,
	onClose,
}: {
	item: Maintenance;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const action = useAdminAction(() => endMaintenance(item.id));
	return (
		<ActionDialog
			title={t("admin.maintenance.endTitle")}
			description={t("admin.maintenance.endHint")}
			submitLabel={t("admin.maintenance.end")}
			pending={action.isPending}
			error={action.error}
			onSubmit={() => action.mutate(undefined, { onSuccess: onClose })}
			onClose={onClose}
		>
			<p className="text-sm wrap-anywhere">{item.reason}</p>
		</ActionDialog>
	);
}
