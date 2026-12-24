import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { selectClass } from "@/features/admin/parts";
import { useAdminAction } from "@/features/admin/use-admin";
import { useReleases, useTask } from "@/hooks/use-operations";
import { approveWave, cancelTask, controlTask, reportUrl } from "@/lib/api";
import { errorText } from "@/lib/error-text";
import { formatTime } from "@/lib/format";
import {
	type OperationsDevice,
	TASK_STATUSES,
	type TaskDetail,
	type TaskStatus,
} from "@/types/operations";
import { Counts } from "./parts";
import { Results } from "./Results";

/** 任务详情：覆盖全部设备的数量、逐台结果，以及审批、暂停与取消。 */
export function TaskDialog({
	taskId,
	devices,
	onClose,
}: {
	taskId: string;
	devices: OperationsDevice[];
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const [status, setStatus] = useState<TaskStatus | "">("");
	const { data, error } = useTask(taskId, status);
	return (
		<Dialog open onOpenChange={(open) => !open && onClose()}>
			<DialogContent className="max-h-[90vh] max-w-2xl overflow-y-auto">
				<DialogTitle>
					{data
						? `${t(`operations.task.kinds.${data.kind}`)} · ${data.title}`
						: t("operations.task.title")}
				</DialogTitle>
				<DialogDescription>
					{data
						? t("operations.task.meta", {
								by: data.createdBy,
								start: formatTime(Date.parse(data.startsAt)),
								end: formatTime(Date.parse(data.endsAt)),
							})
						: taskId}
				</DialogDescription>
				{data ? (
					<div className="flex flex-col gap-4 text-sm">
						{data.reason && (
							<p className="wrap-anywhere">
								{t("operations.task.why", { reason: data.reason })}
							</p>
						)}
						{data.paused && (
							<p role="status" className="text-orange-700 dark:text-orange-400">
								{t("operations.task.pausedBy", {
									by: data.paused.by,
									reason: data.paused.reason,
								})}
							</p>
						)}
						<Counts counts={data.summary} />
						<div className="flex items-center gap-2">
							<select
								aria-label={t("operations.task.filter")}
								value={status}
								onChange={(e) => setStatus(e.target.value as TaskStatus | "")}
								className={`${selectClass} max-w-48`}
							>
								<option value="">
									{t("operations.task.all", { count: data.total })}
								</option>
								{TASK_STATUSES.filter((value) => data.summary[value]).map(
									(value) => (
										<option key={value} value={value}>
											{t(`operations.task.statuses.${value}`)}
										</option>
									),
								)}
							</select>
							<Button asChild variant="outline" size="sm">
								<a href={reportUrl(taskId, status)} download>
									{t("operations.task.export")}
								</a>
							</Button>
						</div>
						<Results items={data.items} />
						<Controls task={data} devices={devices} />
					</div>
				) : (
					<p role={error ? "alert" : "status"} className="py-6 text-sm">
						{error ? errorText(error, t) : t("loading")}
					</p>
				)}
			</DialogContent>
		</Dialog>
	);
}

function Controls({
	task,
	devices,
}: {
	task: TaskDetail;
	devices: OperationsDevice[];
}) {
	const { t } = useTranslation();
	const releases = useReleases();
	const [reason, setReason] = useState("");
	const approve = useAdminAction((wave: number) =>
		approveWave(task.id, task.digest, wave),
	);
	const control = useAdminAction((action: "reject" | "pause" | "resume") =>
		controlTask(task.id, action, reason.trim()),
	);
	const cancel = useAdminAction(() => cancelTask(task.id));
	if (!task.active) return null;

	const inTask = new Set(task.items.map((item) => item.device_id));
	const approver = devices
		.filter((device) => inTask.has(device.id))
		.every((device) => device.update.approve === "allowed");
	const waiting = task.items
		.filter((item) => item.status === "awaiting_approval")
		.map((item) => item.wave);
	const wave = Math.min(...waiting);
	const self = task.mine && !releases.data?.selfApproval;
	const upgrade = task.kind === "upgrade";
	const unsent = Boolean(
		(task.summary.pending_check ?? 0) +
			(task.summary.awaiting_approval ?? 0) +
			(task.summary.approved ?? 0),
	);
	const actions: ("reject" | "pause" | "resume")[] = [];
	if (upgrade && unsent && approver) actions.push("reject");
	if (upgrade && unsent && !task.paused && (approver || task.mine)) {
		actions.push("pause");
	}
	if (upgrade && task.paused && approver) actions.push("resume");
	const error = approve.error ?? control.error ?? cancel.error;

	return (
		<section className="flex flex-col gap-3 border-t pt-4">
			{waiting.length > 0 && (
				<div className="flex flex-wrap items-center justify-between gap-2">
					<p className="text-muted-foreground">
						{t(
							!approver
								? "operations.task.needApprover"
								: self
									? "operations.task.notSelf"
									: "operations.task.approveHint",
							{
								count: waiting.filter((value) => value === wave).length,
								wave,
							},
						)}
					</p>
					{approver && !self && (
						<Button
							size="sm"
							disabled={approve.isPending}
							onClick={() => approve.mutate(wave)}
						>
							{t("operations.task.approve", { count: wave })}
						</Button>
					)}
				</div>
			)}
			{actions.length > 0 && (
				<div className="flex flex-wrap items-center gap-2">
					<Input
						aria-label={t("admin.reason")}
						placeholder={t("operations.task.reasonHint")}
						maxLength={200}
						value={reason}
						onChange={(e) => setReason(e.target.value)}
						className="min-w-40 flex-1"
					/>
					{actions.map((action) => (
						<Button
							key={action}
							variant="outline"
							size="sm"
							disabled={control.isPending || reason.trim() === ""}
							onClick={() =>
								control.mutate(action, { onSuccess: () => setReason("") })
							}
						>
							{t(`operations.task.actions.${action}`)}
						</Button>
					))}
				</div>
			)}
			{(task.mine || approver) && (
				<div className="flex flex-wrap items-center justify-between gap-2">
					<p className="text-xs text-muted-foreground">
						{t(
							releases.data?.service?.cancelRunning
								? "operations.task.cancelAny"
								: "operations.task.cancelQueued",
						)}
					</p>
					<Button
						variant="outline"
						size="sm"
						disabled={cancel.isPending}
						onClick={() => cancel.mutate(undefined)}
					>
						{t("operations.task.cancel")}
					</Button>
				</div>
			)}
			{cancel.data && cancel.data.refused.length > 0 && (
				<ul role="status" className="text-xs">
					{cancel.data.refused.map((item) => (
						<li key={item.device_id}>
							{item.device_id}：{item.message}
						</li>
					))}
				</ul>
			)}
			{Boolean(error) && (
				<p role="alert" className="text-red-600 dark:text-red-500">
					{errorText(error, t)}
				</p>
			)}
		</section>
	);
}
