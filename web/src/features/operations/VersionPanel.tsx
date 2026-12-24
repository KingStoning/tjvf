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
import { useOperations, useReleases, useTasks } from "@/hooks/use-operations";
import { readinessUrl } from "@/lib/api";
import { formatTime, UNKNOWN } from "@/lib/format";
import type { OperationsDevice, Release } from "@/types/operations";
import {
	Counts,
	DeviceCell,
	FeatureNotice,
	PanelHeader,
	StateBadge,
	UPDATE_TONE,
	useDeviceFilter,
	useProbeText,
} from "./parts";
import { TaskDialog } from "./TaskDialog";
import { UpgradeDialog } from "./UpgradeDialog";

/** 版本中心：已批准的版本、每台设备的升级条件，以及任务进度。 */
export function VersionPanel() {
	const { t } = useTranslation();
	const query = useOperations();
	const [selected, setSelected] = useState<string[]>([]);
	const [requesting, setRequesting] = useState(false);
	const [task, setTask] = useState("");
	const enabled = query.data?.features.updates.status === "ok";
	const devices = query.data?.items ?? [];
	const { shown, input } = useDeviceFilter(devices);
	const mayRequest = devices.some((d) => d.update.request === "allowed");

	return (
		<div className="flex flex-col gap-8">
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
				<Releases />
			</section>
			<Tasks onOpen={setTask} />
			<section>
				<PanelHeader
					title={t("operations.update.devices")}
					hint={t(
						enabled && !mayRequest
							? "operations.update.noRequestGrant"
							: "operations.update.devicesHint",
					)}
					action={
						enabled &&
						mayRequest && (
							<Button
								size="sm"
								disabled={selected.length === 0}
								onClick={() => setRequesting(true)}
							>
								{t("operations.update.request", { count: selected.length })}
							</Button>
						)
					}
				/>
				<Migration devices={devices} />
				{input}
				<AdminSection
					query={query}
					isEmpty={(data) => data.items.length === 0}
					empty={t("admin.devices.none")}
				>
					{() => (
						<DeviceTable
							devices={shown}
							selectable={enabled && mayRequest}
							selected={selected}
							onSelect={setSelected}
							onTask={setTask}
						/>
					)}
				</AdminSection>
			</section>
			{requesting && (
				<UpgradeDialog
					devices={devices.filter((d) => selected.includes(d.id))}
					onClose={() => setRequesting(false)}
					onCreated={(id) => {
						setRequesting(false);
						setSelected([]);
						setTask(id);
					}}
				/>
			)}
			{task && (
				<TaskDialog
					taskId={task}
					devices={devices}
					onClose={() => setTask("")}
				/>
			)}
		</div>
	);
}

/** 没有更新组件的旧设备无法从面板升级，这里说明怎样完成首次接入。 */
function Migration({ devices }: { devices: OperationsDevice[] }) {
	const { t } = useTranslation();
	const count = devices.filter(
		({ update }) => update.state === "needs_migration",
	).length;
	if (count === 0) return null;
	const steps = t("operations.migration.steps", {
		returnObjects: true,
	}) as string[];
	return (
		<details className="mb-3 rounded-md border p-3 text-sm">
			<summary className="cursor-pointer font-medium">
				{t("operations.migration.title", { count })}
			</summary>
			<ol className="mt-3 flex list-decimal flex-col gap-1 pl-5">
				{steps.map((step) => (
					<li key={step}>{step}</li>
				))}
			</ol>
			<Button asChild variant="outline" size="sm" className="mt-3">
				<a href={readinessUrl} download>
					{t("operations.migration.export")}
				</a>
			</Button>
		</details>
	);
}

function Releases() {
	const { t } = useTranslation();
	const query = useReleases();
	return (
		<AdminSection
			query={query}
			isEmpty={(data) => data.items.length === 0}
			empty={t("operations.release.none")}
		>
			{(data) => (
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead>{t("operations.release.version")}</TableHead>
							<TableHead>{t("operations.release.state")}</TableHead>
							<TableHead>{t("operations.release.verified")}</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{data.items.map((item) => (
							<ReleaseRow key={item.id} item={item} />
						))}
					</TableBody>
				</Table>
			)}
		</AdminSection>
	);
}

function ReleaseRow({ item }: { item: Release }) {
	const { t } = useTranslation();
	return (
		<TableRow>
			<TableCell className="min-w-36">
				<p className="font-medium">
					{item.component} {item.version}
				</p>
				<p className="text-xs text-muted-foreground wrap-anywhere">
					{item.note || item.id}
				</p>
			</TableCell>
			<TableCell className="min-w-32">
				<StateBadge tone={item.issue ? "bad" : "good"}>
					{t(
						item.issue
							? "operations.release.unusable"
							: "operations.release.usable",
					)}
				</StateBadge>
				{item.issue && (
					<p className="mt-1 text-xs text-muted-foreground">
						{t(`operations.release.issues.${item.issue}`)}
					</p>
				)}
			</TableCell>
			<TableCell className="min-w-44 text-xs">
				{item.verified.length === 0
					? t("operations.release.notVerified")
					: item.verified.map((evidence) => (
							<p key={evidence.profile} className="wrap-anywhere">
								{t(`operations.release.levels.${evidence.level}`)} ·{" "}
								{evidence.profile}
							</p>
						))}
			</TableCell>
		</TableRow>
	);
}

function DeviceTable({
	devices,
	selectable,
	selected,
	onSelect,
	onTask,
}: {
	devices: OperationsDevice[];
	selectable: boolean;
	selected: string[];
	onSelect: (ids: string[]) => void;
	onTask: (id: string) => void;
}) {
	const { t } = useTranslation();
	const probeText = useProbeText();
	const ready = devices
		.filter(
			({ update }) => update.state === "ready" && update.request === "allowed",
		)
		.map((device) => device.id);
	const others = selected.filter((id) => !ready.includes(id));
	return (
		<Table>
			<TableHeader>
				<TableRow>
					<TableHead>
						{selectable && (
							<input
								type="checkbox"
								aria-label={t("operations.update.selectReady")}
								title={t("operations.update.selectReady")}
								disabled={ready.length === 0}
								checked={
									ready.length > 0 && ready.every((id) => selected.includes(id))
								}
								onChange={(e) =>
									onSelect(e.target.checked ? [...others, ...ready] : others)
								}
								className="mr-2 size-4 align-text-bottom"
							/>
						)}
						{t("admin.devices.name")}
					</TableHead>
					<TableHead>{t("operations.probe.label")}</TableHead>
					<TableHead>{t("operations.update.condition")}</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				{devices.map((device) => (
					<TableRow key={device.id}>
						<TableCell className="min-w-40">
							<div className="flex items-start gap-2">
								{selectable && (
									<input
										type="checkbox"
										aria-label={t("operations.update.select", {
											name: device.name,
										})}
										// 不满足条件的设备也可以选择，预检会逐台说明原因。
										disabled={
											device.update.request !== "allowed" ||
											device.update.state === "not_applicable"
										}
										checked={selected.includes(device.id)}
										onChange={(e) =>
											onSelect(
												e.target.checked
													? [...selected, device.id]
													: selected.filter((id) => id !== device.id),
											)
										}
										className="mt-1 size-4 shrink-0"
									/>
								)}
								<div>
									<DeviceCell device={device} />
								</div>
							</div>
						</TableCell>
						<TableCell className="min-w-40">
							<p>
								{probeText(
									device.probe.type,
									device.probe.version ?? device.update.version,
								)}
							</p>
							<p className="text-xs text-muted-foreground wrap-anywhere">
								{device.probe.platform || UNKNOWN}
							</p>
						</TableCell>
						<TableCell className="min-w-44">
							<StateBadge tone={UPDATE_TONE[device.update.state]}>
								{t(`operations.update.states.${device.update.state}`)}
							</StateBadge>
							{device.update.task && (
								<Button
									variant="link"
									size="sm"
									className="h-auto px-2 py-0 text-xs"
									onClick={() => onTask(device.update.task)}
								>
									{t("operations.update.inProgress")}
								</Button>
							)}
							{device.update.reasons.map((reason) => (
								<p
									key={reason.code}
									className="mt-1 text-xs text-muted-foreground"
								>
									{t(`reasonCode.${reason.code}`, {
										defaultValue: reason.message,
									})}
								</p>
							))}
						</TableCell>
					</TableRow>
				))}
			</TableBody>
		</Table>
	);
}

function Tasks({ onOpen }: { onOpen: (id: string) => void }) {
	const { t } = useTranslation();
	const [offset, setOffset] = useState(0);
	const query = useTasks(offset);
	const next = query.data?.nextOffset ?? null;
	return (
		<section>
			<PanelHeader
				title={t("operations.task.title")}
				hint={t("operations.task.hint")}
			/>
			<AdminSection
				query={query}
				isEmpty={(data) => data.items.length === 0}
				empty={t("operations.task.none")}
			>
				{(data) => (
					<Table>
						<TableHeader>
							<TableRow>
								<TableHead>{t("operations.task.content")}</TableHead>
								<TableHead>{t("operations.task.result")}</TableHead>
								<TableHead>{t("operations.task.createdBy")}</TableHead>
								<TableHead className="text-right">
									{t("admin.actions")}
								</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody>
							{data.items.map((item) => (
								<TableRow key={item.id}>
									<TableCell className="min-w-40">
										<p className="font-medium wrap-anywhere">
											{t(`operations.task.kinds.${item.kind}`)} · {item.title}
										</p>
										<p className="text-xs text-muted-foreground">
											{t("operations.task.total", { count: item.total })}
											{item.paused && ` · ${t("operations.task.paused")}`}
										</p>
									</TableCell>
									<TableCell className="min-w-44">
										<Counts counts={item.summary} />
									</TableCell>
									<TableCell className="min-w-28">
										<p className="wrap-anywhere">{item.createdBy}</p>
										<p className="text-xs text-muted-foreground tabular-nums">
											{formatTime(Date.parse(item.createdAt))}
										</p>
									</TableCell>
									<TableCell className="text-right">
										<Button
											variant="outline"
											size="sm"
											onClick={() => onOpen(item.id)}
										>
											{t("operations.task.view")}
											<span className="sr-only">{item.title}</span>
										</Button>
									</TableCell>
								</TableRow>
							))}
						</TableBody>
					</Table>
				)}
			</AdminSection>
			{(offset > 0 || next !== null) && (
				<div className="mt-3 flex justify-end gap-2">
					<Button
						variant="outline"
						size="sm"
						disabled={offset === 0}
						onClick={() => setOffset(Math.max(0, offset - 20))}
					>
						{t("operations.task.newer")}
					</Button>
					<Button
						variant="outline"
						size="sm"
						disabled={next === null}
						onClick={() => next !== null && setOffset(next)}
					>
						{t("operations.task.older")}
					</Button>
				</div>
			)}
		</section>
	);
}
