import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { Field } from "@/components/Field";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "@/components/ui/table";
import {
	createAssistKey,
	createInstall,
	revokeAssistKey,
	revokeInstall,
} from "@/lib/api";
import { formatTime, UNKNOWN } from "@/lib/format";
import type {
	AssistInstall,
	AssistKey,
	AssistOverview,
	AssistScope,
	Group,
} from "@/types/api";
import { ActionDialog, AdminSection, selectClass } from "./parts";
import { useAdminAction, useAssist } from "./use-admin";

const SCOPES: AssistScope[] = [
	"read",
	"install",
	"organize",
	"diagnose",
	"upgrade",
	"audit",
];
/** 诊断、升级与审计须主动勾选。 */
const DEFAULT_SCOPES = SCOPES.slice(0, 3);
const KEY_DAYS = [7, 30, 90, 365];
/** 分钟。服务端允许 5 分钟到 24 小时。 */
const INSTALL_MINUTES = [60, 240, 1440];

type Enabled = Extract<AssistOverview, { enabled: true }>;
type Secret = { title: string; hint: string; text: string };
type Open =
	| { form: "key" | "install" }
	| { form: "revokeKey"; item: AssistKey }
	| { form: "revokeInstall"; item: AssistInstall }
	| null;

export function AssistPanel() {
	const { t } = useTranslation();
	const query = useAssist();
	const [open, setOpen] = useState<Open>(null);
	const [secret, setSecret] = useState<Secret | null>(null);
	const close = () => setOpen(null);
	const data = query.data?.enabled ? query.data : null;

	if (query.data?.enabled === false) {
		return (
			<p className="py-10 text-center text-sm text-muted-foreground">
				{t("admin.assist.disabled")}
			</p>
		);
	}
	const show = (value: Secret) => {
		close();
		setSecret(value);
	};
	return (
		<div className="flex flex-col gap-6">
			<Section
				title={t("admin.assist.keys")}
				hint={t("admin.assist.keysHint")}
				action={
					<Button
						size="sm"
						disabled={!data}
						onClick={() => setOpen({ form: "key" })}
					>
						{t("admin.assist.createKey")}
					</Button>
				}
			>
				<AdminSection
					query={{ ...query, data: data ?? undefined }}
					isEmpty={(value) => value.keys.length === 0}
					empty={t("admin.assist.noKeys")}
				>
					{(value) => (
						<KeyTable
							data={value}
							onRevoke={(item) => setOpen({ form: "revokeKey", item })}
						/>
					)}
				</AdminSection>
			</Section>
			{data && (
				<Section
					title={t("admin.assist.installs")}
					hint={t("admin.assist.installsHint")}
					action={
						<Button
							size="sm"
							disabled={!data.agent && !data.collector}
							onClick={() => setOpen({ form: "install" })}
						>
							{t("admin.assist.createInstall")}
						</Button>
					}
				>
					{data.collectorIssue && (
						<p
							role="alert"
							className="mb-3 text-sm text-red-600 dark:text-red-500"
						>
							{t("admin.assist.collectorIssue", {
								reason: data.collectorIssue,
							})}
						</p>
					)}
					<AdminSection
						query={{ ...query, data, error: null }}
						isEmpty={(value) => value.installs.length === 0}
						empty={t(
							data.agent || data.collector
								? "admin.assist.noInstalls"
								: "admin.assist.notConfigured",
						)}
					>
						{(value) => (
							<InstallTable
								data={value}
								onRevoke={(item) => setOpen({ form: "revokeInstall", item })}
							/>
						)}
					</AdminSection>
				</Section>
			)}
			{data && open?.form === "key" && (
				<KeyForm data={data} onClose={close} onCreated={show} />
			)}
			{data && open?.form === "install" && (
				<InstallForm data={data} onClose={close} onCreated={show} />
			)}
			{open?.form === "revokeKey" && (
				<RevokeForm
					title={t("admin.assist.revokeKeyTitle", { name: open.item.name })}
					hint={t("admin.assist.revokeKeyHint")}
					action={() => revokeAssistKey(open.item.id)}
					onClose={close}
				/>
			)}
			{open?.form === "revokeInstall" && (
				<RevokeForm
					title={t("admin.assist.revokeInstallTitle")}
					hint={t("admin.assist.revokeInstallHint")}
					action={() => revokeInstall(open.item.id)}
					onClose={close}
				/>
			)}
			{secret && <SecretDialog {...secret} onClose={() => setSecret(null)} />}
		</div>
	);
}

function Section({
	title,
	hint,
	action,
	children,
}: {
	title: string;
	hint: string;
	action: ReactNode;
	children: ReactNode;
}) {
	return (
		<section>
			<div className="mb-3 flex items-center justify-between gap-3">
				<div>
					<h2 className="font-semibold">{title}</h2>
					<p className="text-sm text-muted-foreground">{hint}</p>
				</div>
				{action}
			</div>
			{children}
		</section>
	);
}

type Status = "active" | "revoked" | "expired" | "used";

function statusOf(
	item: { revokedAt: string | null; expiresAt: string },
	used = false,
): Status {
	if (item.revokedAt) return "revoked";
	if (used) return "used";
	return Date.parse(item.expiresAt) <= Date.now() ? "expired" : "active";
}

function StatusBadge({ status }: { status: Status }) {
	const { t } = useTranslation();
	return (
		<Badge
			variant="outline"
			className={
				status === "active"
					? "rounded-[6px] border-transparent bg-green-800 px-1.5 whitespace-nowrap text-white"
					: "rounded-[6px] px-1.5 whitespace-nowrap"
			}
		>
			{t(`admin.assist.statuses.${status}`)}
		</Badge>
	);
}

function KeyTable({
	data,
	onRevoke,
}: {
	data: Enabled;
	onRevoke: (item: AssistKey) => void;
}) {
	const { t } = useTranslation();
	const groups = new Map(data.groups.map((group) => [group.id, group.name]));
	return (
		<Table>
			<TableHeader>
				<TableRow>
					<TableHead>{t("admin.assist.name")}</TableHead>
					<TableHead>{t("admin.assist.status")}</TableHead>
					<TableHead>{t("admin.assist.scopes")}</TableHead>
					<TableHead className="whitespace-nowrap">
						{t("group.label")}
					</TableHead>
					<TableHead>{t("admin.assist.expiresAt")}</TableHead>
					<TableHead>{t("admin.assist.lastUsed")}</TableHead>
					<TableHead className="text-right">{t("admin.actions")}</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				{data.keys.map((item) => (
					<TableRow key={item.id}>
						<TableCell className="min-w-28 font-medium wrap-anywhere">
							{item.name}
						</TableCell>
						<TableCell>
							<StatusBadge status={statusOf(item)} />
						</TableCell>
						<TableCell className="min-w-28">
							{item.scopes
								.map((scope) => t(`admin.assist.scope.${scope}`))
								.join(t("listSeparator"))}
						</TableCell>
						<TableCell className="whitespace-nowrap">
							{item.groups
								.map((id) => groups.get(id) ?? id)
								.join(t("listSeparator"))}
						</TableCell>
						<TableCell className="whitespace-nowrap tabular-nums">
							{formatTime(Date.parse(item.expiresAt))}
						</TableCell>
						<TableCell className="whitespace-nowrap tabular-nums">
							{item.lastUsedAt
								? formatTime(Date.parse(item.lastUsedAt))
								: UNKNOWN}
						</TableCell>
						<TableCell className="text-right">
							{statusOf(item) === "active" && (
								<Button
									variant="outline"
									size="sm"
									onClick={() => onRevoke(item)}
								>
									{t("admin.assist.revoke")}
									<span className="sr-only">{item.name}</span>
								</Button>
							)}
						</TableCell>
					</TableRow>
				))}
			</TableBody>
		</Table>
	);
}

function InstallTable({
	data,
	onRevoke,
}: {
	data: Enabled;
	onRevoke: (item: AssistInstall) => void;
}) {
	const { t } = useTranslation();
	return (
		<Table>
			<TableHeader>
				<TableRow>
					<TableHead>{t("admin.assist.kind")}</TableHead>
					<TableHead>{t("admin.assist.status")}</TableHead>
					<TableHead className="whitespace-nowrap">
						{t("group.label")}
					</TableHead>
					<TableHead>{t("admin.assist.installed")}</TableHead>
					<TableHead>{t("admin.assist.createdBy")}</TableHead>
					<TableHead>{t("admin.assist.expiresAt")}</TableHead>
					<TableHead className="text-right">{t("admin.actions")}</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				{data.installs.map((item) => {
					const status = statusOf(item, item.uses.length >= item.maxUses);
					return (
						<TableRow key={item.id}>
							<TableCell className="whitespace-nowrap">
								{t(`admin.assist.kinds.${item.kind}`)}
							</TableCell>
							<TableCell>
								<StatusBadge status={status} />
							</TableCell>
							<TableCell className="whitespace-nowrap">
								{item.groupName}
							</TableCell>
							<TableCell className="min-w-32">
								<p className="tabular-nums">
									{item.uses.length} / {item.maxUses}
								</p>
								<p className="text-xs text-muted-foreground wrap-anywhere">
									{item.uses.map((use) => use.name).join(t("listSeparator"))}
								</p>
							</TableCell>
							<TableCell className="wrap-anywhere">{item.createdBy}</TableCell>
							<TableCell className="whitespace-nowrap tabular-nums">
								{formatTime(Date.parse(item.expiresAt))}
							</TableCell>
							<TableCell className="text-right">
								{status === "active" && (
									<Button
										variant="outline"
										size="sm"
										onClick={() => onRevoke(item)}
									>
										{t("admin.assist.revoke")}
										<span className="sr-only">
											{t("admin.assist.installOf", { group: item.groupName })}
										</span>
									</Button>
								)}
							</TableCell>
						</TableRow>
					);
				})}
			</TableBody>
		</Table>
	);
}

interface FormProps {
	data: Enabled;
	onClose: () => void;
	onCreated: (secret: Secret) => void;
}

function CheckList<T extends string>({
	label,
	items,
	value,
	onChange,
}: {
	label: string;
	items: { id: T; name: string; hint?: string }[];
	value: T[];
	onChange: (value: T[]) => void;
}) {
	return (
		<fieldset className="flex flex-col gap-2 text-sm">
			<legend className="mb-1.5 font-medium">{label}</legend>
			{items.map((item) => (
				<label key={item.id} className="flex items-start gap-2">
					<input
						type="checkbox"
						checked={value.includes(item.id)}
						onChange={(e) =>
							onChange(
								e.target.checked
									? [...value, item.id]
									: value.filter((id) => id !== item.id),
							)
						}
						className="mt-0.5 size-4"
					/>
					<span>
						{item.name}
						{item.hint && (
							<span className="block text-xs text-muted-foreground">
								{item.hint}
							</span>
						)}
					</span>
				</label>
			))}
		</fieldset>
	);
}

function KeyForm({ data, onClose, onCreated }: FormProps) {
	const { t } = useTranslation();
	const [name, setName] = useState("");
	const [scopes, setScopes] = useState<AssistScope[]>(DEFAULT_SCOPES);
	const [groupIds, setGroupIds] = useState<string[]>([]);
	const [days, setDays] = useState(30);
	const action = useAdminAction(() =>
		createAssistKey({ name: name.trim(), scopes, groupIds, days }),
	);
	return (
		<ActionDialog
			title={t("admin.assist.createKey")}
			description={t("admin.assist.createKeyHint")}
			submitLabel={t("admin.assist.create")}
			pending={action.isPending || scopes.length === 0 || groupIds.length === 0}
			error={action.error}
			onSubmit={() =>
				action.mutate(undefined, {
					onSuccess: ({ key, mcpUrl }) =>
						onCreated({
							title: t("admin.assist.keyReady"),
							hint: t("admin.assist.keyReadyHint"),
							text: `claude mcp add --transport http litemon ${mcpUrl} --header "Authorization: Bearer ${key}"`,
						}),
				})
			}
			onClose={onClose}
		>
			<Field
				label={t("admin.assist.name")}
				hint={t("admin.assist.keyNameHint")}
			>
				<Input
					required
					maxLength={32}
					value={name}
					onChange={(e) => setName(e.target.value)}
				/>
			</Field>
			<CheckList
				label={t("admin.assist.scopes")}
				items={SCOPES.map((id) => ({
					id,
					name: t(`admin.assist.scope.${id}`),
					hint: t(`admin.assist.scopeHint.${id}`),
				}))}
				value={scopes}
				onChange={setScopes}
			/>
			<CheckList
				label={t("admin.assist.groups")}
				items={data.groups}
				value={groupIds}
				onChange={setGroupIds}
			/>
			<Field label={t("admin.assist.validity")}>
				<select
					value={days}
					onChange={(e) => setDays(Number(e.target.value))}
					className={selectClass}
				>
					{KEY_DAYS.map((value) => (
						<option key={value} value={value}>
							{t("admin.assist.days", { count: value })}
						</option>
					))}
				</select>
			</Field>
		</ActionDialog>
	);
}

function InstallForm({ data, onClose, onCreated }: FormProps) {
	const { t } = useTranslation();
	const kinds = (["agent", "collector"] as const).filter((kind) => data[kind]);
	const [kind, setKind] = useState(kinds[0]);
	const [groupId, setGroupId] = useState("");
	const [name, setName] = useState("");
	const [uses, setUses] = useState("1");
	const [minutes, setMinutes] = useState(INSTALL_MINUTES[0]);
	const [arch, setArch] = useState("");
	const [mount, setMount] = useState("");
	const [networkInterface, setNetworkInterface] = useState("");
	const collector = kind === "collector";
	const action = useAdminAction(() =>
		createInstall({
			kind,
			name: name.trim(),
			groupId,
			uses: collector ? 1 : Number(uses),
			minutes,
			mount: mount.trim(),
			interface: networkInterface.trim(),
			arch: collector ? arch : "",
		}),
	);
	return (
		<ActionDialog
			title={t("admin.assist.createInstall")}
			description={t("admin.assist.createInstallHint")}
			submitLabel={t("admin.assist.create")}
			pending={action.isPending}
			error={action.error}
			onSubmit={() =>
				action.mutate(undefined, {
					onSuccess: ({ command, expiresAt }) =>
						onCreated({
							title: t("admin.assist.installReady"),
							hint: t(
								collector
									? "admin.assist.installReadyCollector"
									: "admin.assist.installReadyAgent",
								{ time: formatTime(Date.parse(expiresAt)) },
							),
							text: command,
						}),
				})
			}
			onClose={onClose}
		>
			<Field label={t("admin.assist.kind")}>
				<select
					value={kind}
					onChange={(e) => setKind(e.target.value as typeof kind)}
					className={selectClass}
				>
					{kinds.map((value) => (
						<option key={value} value={value}>
							{t(`admin.assist.kindOption.${value}`)}
						</option>
					))}
				</select>
			</Field>
			<GroupField groups={data.groups} value={groupId} onChange={setGroupId} />
			<Field
				label={t("admin.assist.deviceName")}
				hint={t("admin.assist.deviceNameHint")}
			>
				<Input
					maxLength={48}
					value={name}
					onChange={(e) => setName(e.target.value)}
				/>
			</Field>
			{collector ? (
				<Field label={t("admin.assist.arch")} hint={t("admin.assist.archHint")}>
					<select
						required
						value={arch}
						onChange={(e) => setArch(e.target.value)}
						className={selectClass}
					>
						<option value="" disabled>
							{t("admin.assist.chooseArch")}
						</option>
						{data.architectures.map((value) => (
							<option key={value} value={value}>
								{value}
							</option>
						))}
					</select>
				</Field>
			) : (
				<Field label={t("admin.assist.uses")}>
					<Input
						required
						type="number"
						min={1}
						max={100}
						value={uses}
						onChange={(e) => setUses(e.target.value)}
					/>
				</Field>
			)}
			<div className="grid gap-4 sm:grid-cols-2">
				<Field
					label={t("admin.assist.mount")}
					hint={t("admin.assist.mountHint")}
				>
					<Input
						maxLength={128}
						value={mount}
						onChange={(e) => setMount(e.target.value)}
					/>
				</Field>
				<Field
					label={t("admin.assist.interface")}
					hint={t("admin.assist.interfaceHint")}
				>
					<Input
						maxLength={15}
						value={networkInterface}
						onChange={(e) => setNetworkInterface(e.target.value)}
					/>
				</Field>
			</div>
			<Field label={t("admin.assist.validity")}>
				<select
					value={minutes}
					onChange={(e) => setMinutes(Number(e.target.value))}
					className={selectClass}
				>
					{INSTALL_MINUTES.map((value) => (
						<option key={value} value={value}>
							{t("admin.assist.hours", { count: value / 60 })}
						</option>
					))}
				</select>
			</Field>
		</ActionDialog>
	);
}

function GroupField({
	groups,
	value,
	onChange,
}: {
	groups: Group[];
	value: string;
	onChange: (value: string) => void;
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
				{groups.map((group) => (
					<option key={group.id} value={group.id}>
						{group.name}
					</option>
				))}
			</select>
		</Field>
	);
}

function RevokeForm({
	title,
	hint,
	action,
	onClose,
}: {
	title: string;
	hint: string;
	action: () => Promise<unknown>;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const mutation = useAdminAction(action);
	return (
		<ActionDialog
			title={title}
			submitLabel={t("admin.assist.revoke")}
			destructive
			pending={mutation.isPending}
			error={mutation.error}
			onSubmit={() => mutation.mutate(undefined, { onSuccess: onClose })}
			onClose={onClose}
		>
			<p className="text-sm text-muted-foreground">{hint}</p>
		</ActionDialog>
	);
}

/** 只显示一次的内容。关闭后无法再次查看。 */
function SecretDialog({
	title,
	hint,
	text,
	onClose,
}: Secret & { onClose: () => void }) {
	const { t } = useTranslation();
	const copy = async () => {
		try {
			await navigator.clipboard.writeText(text);
			toast.success(t("admin.assist.copied"));
		} catch {
			toast.error(t("admin.assist.copyFailed"));
		}
	};
	return (
		<Dialog open onOpenChange={(open) => !open && onClose()}>
			<DialogContent onInteractOutside={(event) => event.preventDefault()}>
				<DialogTitle>{title}</DialogTitle>
				<DialogDescription>{hint}</DialogDescription>
				<pre className="rounded-md border bg-muted p-3 text-xs whitespace-pre-wrap break-all select-all">
					{text}
				</pre>
				<div className="flex justify-end gap-2">
					<Button variant="outline" onClick={onClose}>
						{t("admin.assist.done")}
					</Button>
					<Button onClick={copy}>{t("admin.assist.copy")}</Button>
				</div>
			</DialogContent>
		</Dialog>
	);
}
