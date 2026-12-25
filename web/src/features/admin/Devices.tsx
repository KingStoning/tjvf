import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Field } from "@/components/Field";
import { Badge } from "@/components/ui/badge";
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
import { useNodes } from "@/hooks/use-monitoring";
import { approveDevice, editDevice, revokeDevice } from "@/lib/api";
import { countryFlag } from "@/lib/country";
import { UNKNOWN } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { AdminDevice, AdminDevices } from "@/types/api";
import { ActionDialog, AdminSection, selectClass } from "./parts";
import { useAdminAction, useAdminDevices } from "./use-admin";

type Action = "approve" | "group" | "revoke";

const STATUS_ORDER = { pending: 0, active: 1, revoked: 2 };
const STATUS_STYLE = {
	pending: "border-transparent bg-orange-700 text-white",
	active: "border-transparent bg-green-800 text-white",
	revoked: "",
};

export function Devices() {
	const { t } = useTranslation();
	const query = useAdminDevices();
	// 采集器的实时来源地址来自监控项，管理接口读不到；用设备列表（/nodes）补齐，手动地址仍以管理数据为准。
	const nodes = useNodes();
	const liveIP = new Map(
		(nodes.data?.items ?? []).map((n) => [
			n.id,
			{ ip: n.ip, manual: n.ipManual, country: n.country },
		]),
	);
	const [open, setOpen] = useState<{
		action: Action;
		device: AdminDevice;
	} | null>(null);
	const close = () => setOpen(null);
	const Form = open && FORMS[open.action];

	return (
		<>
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
								<TableHead>{t("admin.devices.status")}</TableHead>
								<TableHead>{t("group.label")}</TableHead>
								<TableHead>{t("admin.devices.gateway")}</TableHead>
								<TableHead>{t("admin.devices.ip")}</TableHead>
								<TableHead>{t("admin.devices.verified")}</TableHead>
								<TableHead className="text-right">
									{t("admin.actions")}
								</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody>
							{[...data.items]
								.sort((a, b) => STATUS_ORDER[a.status] - STATUS_ORDER[b.status])
								.map((device) => (
									<DeviceRow
										key={device.id}
										device={device}
										gateway={
											data.gateways.find((item) => item.id === device.gateway)
												?.name ?? device.gateway
										}
										ip={liveIP.get(device.id)?.ip || device.ip}
										ipManual={liveIP.get(device.id)?.manual ?? device.ipManual}
										country={liveIP.get(device.id)?.country}
										onAction={(action) => setOpen({ action, device })}
									/>
								))}
						</TableBody>
					</Table>
				)}
			</AdminSection>
			{Form && query.data && (
				<Form device={open.device} options={query.data} onClose={close} />
			)}
		</>
	);
}

function DeviceRow({
	device,
	gateway,
	ip,
	ipManual,
	country,
	onAction,
}: {
	device: AdminDevice;
	gateway: string;
	ip: string | null | undefined;
	ipManual: boolean;
	country: string | null | undefined;
	onAction: (action: Action) => void;
}) {
	const { t } = useTranslation();
	const actions: Record<AdminDevice["status"], Action[]> = {
		pending: ["approve", "revoke"],
		active: ["group", "revoke"],
		revoked: ["approve"],
	};
	return (
		<TableRow>
			<TableCell className="min-w-44">
				<p className="font-medium wrap-anywhere">{device.name}</p>
				<p className="text-xs text-muted-foreground wrap-anywhere">
					{device.id}
				</p>
			</TableCell>
			<TableCell>
				<Badge
					variant="outline"
					className={cn(
						"rounded-[6px] px-1.5 whitespace-nowrap",
						STATUS_STYLE[device.status],
					)}
				>
					{t(`admin.devices.statuses.${device.status}`)}
				</Badge>
			</TableCell>
			<TableCell className="whitespace-nowrap">
				{device.groups.map((group) => group.name).join(t("listSeparator")) ||
					UNKNOWN}
			</TableCell>
			<TableCell className="whitespace-nowrap">{gateway || UNKNOWN}</TableCell>
			<TableCell className="min-w-28">
				{countryFlag(country) && (
					<span aria-hidden="true" className="mr-1">
						{countryFlag(country)}
					</span>
				)}
				<span className="tabular-nums wrap-anywhere">{ip || UNKNOWN}</span>
				{ipManual && ip && (
					<span className="text-xs text-muted-foreground">
						{" "}
						{t("detail.ipManual")}
					</span>
				)}
			</TableCell>
			<TableCell className="whitespace-nowrap">
				{t(device.verified ? "admin.devices.yes" : "admin.devices.no")}
			</TableCell>
			<TableCell>
				<div className="flex justify-end gap-2">
					{actions[device.status].map((action) => (
						<Button
							key={action}
							variant="outline"
							size="sm"
							onClick={() => onAction(action)}
						>
							{t(`admin.devices.${action}`)}
							<span className="sr-only">{device.name}</span>
						</Button>
					))}
				</div>
			</TableCell>
		</TableRow>
	);
}

interface FormProps {
	device: AdminDevice;
	options: AdminDevices;
	onClose: () => void;
}

const FORMS: Record<Action, (props: FormProps) => ReactNode> = {
	approve: ApproveForm,
	group: GroupForm,
	revoke: RevokeForm,
};

function GroupSelect({
	value,
	onChange,
	options,
}: {
	value: string;
	onChange: (value: string) => void;
	options: AdminDevices;
}) {
	const { t } = useTranslation();
	return (
		<Field label={t("group.label")}>
			<select
				required
				value={value}
				onChange={(e) => onChange(e.target.value)}
				className={selectClass}
			>
				<option value="" disabled>
					{t("admin.devices.chooseGroup")}
				</option>
				{options.groups.map((group) => (
					<option key={group.id} value={group.id}>
						{group.name}
					</option>
				))}
			</select>
		</Field>
	);
}

function ApproveForm({ device, options, onClose }: FormProps) {
	const { t } = useTranslation();
	const [name, setName] = useState(device.name);
	const [groupId, setGroupId] = useState(device.groups[0]?.id ?? "");
	const [gateway, setGateway] = useState(device.gateway);
	const [verified, setVerified] = useState(device.verified);
	const action = useAdminAction(() =>
		approveDevice(device.id, { name: name.trim(), groupId, gateway, verified }),
	);
	return (
		<ActionDialog
			title={t("admin.devices.approveTitle", { id: device.id })}
			description={t("admin.devices.approveHint")}
			submitLabel={t("admin.devices.approve")}
			pending={action.isPending}
			error={action.error}
			onSubmit={() => action.mutate(undefined, { onSuccess: onClose })}
			onClose={onClose}
		>
			<Field label={t("admin.devices.alias")}>
				<Input
					required
					maxLength={64}
					value={name}
					onChange={(e) => setName(e.target.value)}
				/>
			</Field>
			<GroupSelect value={groupId} onChange={setGroupId} options={options} />
			<Field
				label={t("admin.devices.gateway")}
				hint={t("admin.devices.gatewayHint")}
			>
				<select
					value={gateway}
					onChange={(e) => setGateway(e.target.value)}
					className={selectClass}
				>
					<option value="">{t("admin.devices.direct")}</option>
					{options.gateways.map((item) => (
						<option key={item.id} value={item.id}>
							{item.name}
						</option>
					))}
				</select>
			</Field>
			<label className="flex items-start gap-2 text-sm">
				<input
					type="checkbox"
					checked={verified}
					onChange={(e) => setVerified(e.target.checked)}
					className="mt-0.5 size-4"
				/>
				<span>
					{t("admin.devices.verifiedLabel")}
					<span className="block text-xs text-muted-foreground">
						{t("admin.devices.verifiedHint")}
					</span>
				</span>
			</label>
		</ActionDialog>
	);
}

function GroupForm({ device, options, onClose }: FormProps) {
	const { t } = useTranslation();
	const [name, setName] = useState(device.name);
	const [groupId, setGroupId] = useState(device.groups[0]?.id ?? "");
	const initialIP = device.ipManual ? device.ip : "";
	const [ip, setIp] = useState(initialIP);
	const action = useAdminAction(() =>
		editDevice(device.id, {
			name: name.trim(),
			groupId,
			...(ip.trim() !== initialIP ? { ip: ip.trim() } : {}),
		}),
	);
	return (
		<ActionDialog
			title={t("admin.devices.groupTitle", { name: device.name })}
			description={t("admin.devices.groupHint")}
			submitLabel={t("admin.save")}
			pending={action.isPending}
			error={action.error}
			onSubmit={() => action.mutate(undefined, { onSuccess: onClose })}
			onClose={onClose}
		>
			<Field label={t("admin.devices.alias")}>
				<Input
					required
					maxLength={64}
					value={name}
					onChange={(e) => setName(e.target.value)}
				/>
			</Field>
			<GroupSelect value={groupId} onChange={setGroupId} options={options} />
			<Field label={t("admin.devices.ip")} hint={t("admin.devices.ipHint")}>
				<Input
					value={ip}
					maxLength={200}
					placeholder={device.ip || t("admin.devices.ipAuto")}
					onChange={(e) => setIp(e.target.value)}
				/>
			</Field>
		</ActionDialog>
	);
}

function RevokeForm({ device, onClose }: FormProps) {
	const { t } = useTranslation();
	const [reason, setReason] = useState("");
	const action = useAdminAction(() => revokeDevice(device.id, reason.trim()));
	return (
		<ActionDialog
			title={t("admin.devices.revokeTitle", { name: device.name })}
			description={t("admin.devices.revokeHint")}
			submitLabel={t("admin.devices.revoke")}
			destructive
			pending={action.isPending}
			error={action.error}
			onSubmit={() => action.mutate(undefined, { onSuccess: onClose })}
			onClose={onClose}
		>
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
