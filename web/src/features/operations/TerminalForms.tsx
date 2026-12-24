import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Field } from "@/components/Field";
import { Input } from "@/components/ui/input";
import { ActionDialog, selectClass } from "@/features/admin/parts";
import { useAdminAction } from "@/features/admin/use-admin";
import { useTerminal } from "@/hooks/use-operations";
import {
	registerTerminal,
	searchBastionAssets,
	verifyTerminal,
} from "@/lib/api";
import { errorText } from "@/lib/error-text";
import type { OperationsDevice, TerminalService } from "@/types/operations";

const SERVICES: TerminalService[] = ["unknown", "ssh", "dropbear", "none"];
/** 任何账号都能读取，不需要 root。 */
const BOOT_COMMAND = "cat /proc/sys/kernel/random/boot_id";

interface Props {
	device: OperationsDevice;
	onClose: () => void;
}

/** 登记设备有没有 SSH 服务，并从堡垒机中选择对应的资产。不按名称或 IP 自动匹配。 */
export function RegisterForm({
	device,
	enabled,
	onClose,
}: Props & { enabled: boolean }) {
	const { t } = useTranslation();
	const [service, setService] = useState(device.terminal.service);
	const [asset, setAsset] = useState(device.terminal.asset?.id ?? "");
	const action = useAdminAction(() =>
		registerTerminal(device.id, {
			service,
			assetId: hasShell ? asset : "",
		}),
	);
	const hasShell = service === "ssh" || service === "dropbear";
	return (
		<ActionDialog
			title={t("operations.terminal.registerTitle", { name: device.name })}
			description={t("operations.terminal.registerHint")}
			submitLabel={t("admin.save")}
			pending={action.isPending}
			error={action.error}
			onSubmit={() => action.mutate(undefined, { onSuccess: onClose })}
			onClose={onClose}
		>
			<Field label={t("operations.terminal.service")}>
				<select
					value={service}
					onChange={(e) => setService(e.target.value as TerminalService)}
					className={selectClass}
				>
					{SERVICES.map((value) => (
						<option key={value} value={value}>
							{t(`operations.terminal.services.${value}`)}
						</option>
					))}
				</select>
			</Field>
			{hasShell &&
				(enabled ? (
					<AssetPicker
						current={device.terminal.asset}
						value={asset}
						onChange={setAsset}
					/>
				) : (
					<p className="text-sm text-muted-foreground">
						{t("operations.terminal.assetLater")}
					</p>
				))}
		</ActionDialog>
	);
}

function AssetPicker({
	current,
	value,
	onChange,
}: {
	current: OperationsDevice["terminal"]["asset"];
	value: string;
	onChange: (id: string) => void;
}) {
	const { t } = useTranslation();
	const [query, setQuery] = useState("");
	const { data, error } = useQuery({
		queryKey: ["operations", "assets", query.trim()],
		queryFn: ({ signal }) => searchBastionAssets(query.trim(), signal),
		staleTime: 30_000,
	});
	const items = data?.items ?? [];
	const options =
		current && !items.some((item) => item.id === current.id)
			? [
					{ id: current.id, name: current.name, platform: "", ssh: true },
					...items,
				]
			: items;
	return (
		<>
			<Field label={t("operations.terminal.assetSearch")}>
				<Input
					value={query}
					onChange={(e) => setQuery(e.target.value)}
					maxLength={64}
					autoComplete="off"
				/>
			</Field>
			<Field
				label={t("operations.terminal.asset")}
				hint={t("operations.terminal.assetHint")}
			>
				<select
					value={value}
					onChange={(e) => onChange(e.target.value)}
					className={selectClass}
				>
					<option value="">{t("operations.terminal.noAsset")}</option>
					{options.map((item) => (
						<option key={item.id} value={item.id} disabled={!item.ssh}>
							{item.platform ? `${item.name}（${item.platform}）` : item.name}
						</option>
					))}
				</select>
			</Field>
			{Boolean(error) && (
				<p role="alert" className="text-sm text-red-600 dark:text-red-500">
					{errorText(error, t)}
				</p>
			)}
		</>
	);
}

/** 确认资产就是这台设备：经堡垒机登录后读出开机标识，与设备上报的比对。 */
export function VerifyForm({ device, onClose }: Props) {
	const { t } = useTranslation();
	const { data } = useTerminal(device.id);
	const [manual, setManual] = useState(false);
	const [text, setText] = useState("");
	const byNote = manual || data?.bootId === false;
	const action = useAdminAction(() =>
		verifyTerminal(
			device.id,
			byNote ? { note: text.trim() } : { bootId: text.trim() },
		),
	);
	return (
		<ActionDialog
			title={t("operations.terminal.verifyTitle", { name: device.name })}
			description={t("operations.terminal.verifyHint", {
				asset: device.terminal.asset?.name ?? "",
			})}
			submitLabel={t("operations.terminal.actions.verify")}
			pending={action.isPending || !data}
			error={action.error}
			onSubmit={() => action.mutate(undefined, { onSuccess: onClose })}
			onClose={onClose}
		>
			{byNote ? (
				<Field
					label={t("operations.terminal.note")}
					hint={t(
						data?.bootId === false
							? "operations.terminal.noteHintNoBoot"
							: "operations.terminal.noteHint",
					)}
				>
					<Input
						required
						minLength={4}
						maxLength={200}
						value={text}
						onChange={(e) => setText(e.target.value)}
					/>
				</Field>
			) : (
				<>
					<ol className="list-decimal space-y-1 pl-5 text-sm">
						<li>
							{t("operations.terminal.verifyStep1")}{" "}
							{data?.bastion && (
								<a
									href={data.bastion}
									target="_blank"
									rel="noopener noreferrer"
									className="underline"
								>
									{t("operations.terminal.toBastion")}
								</a>
							)}
						</li>
						<li>
							{t("operations.terminal.verifyStep2")}
							<code className="mt-1 block rounded bg-muted px-2 py-1 text-xs break-all select-all">
								{BOOT_COMMAND}
							</code>
						</li>
					</ol>
					<Field label={t("operations.terminal.verifyStep3")}>
						<Input
							required
							maxLength={64}
							autoComplete="off"
							value={text}
							onChange={(e) => setText(e.target.value)}
						/>
					</Field>
				</>
			)}
			{data?.bootId && (
				<label className="flex items-center gap-2 text-sm">
					<input
						type="checkbox"
						checked={manual}
						onChange={(e) => {
							setManual(e.target.checked);
							setText("");
						}}
						className="size-4"
					/>
					{t("operations.terminal.manual")}
				</label>
			)}
		</ActionDialog>
	);
}
