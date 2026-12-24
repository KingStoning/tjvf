import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Field } from "@/components/Field";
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
import { useReleases } from "@/hooks/use-operations";
import { previewUpgrade, requestUpgrade } from "@/lib/api";
import { errorText } from "@/lib/error-text";
import { formatTime } from "@/lib/format";
import type { OperationsDevice } from "@/types/operations";
import { Counts } from "./parts";
import { Results } from "./Results";

const HOURS = [1, 2, 4, 8, 24];
const BATCHES = [1, 5, 10, 20];

/** 先逐台预检，再提交申请。提交的内容必须与看到的预检一致。 */
export function UpgradeDialog({
	devices,
	onClose,
	onCreated,
}: {
	devices: OperationsDevice[];
	onClose: () => void;
	onCreated: (taskId: string) => void;
}) {
	const { t } = useTranslation();
	const releases = useReleases();
	const [releaseId, setReleaseId] = useState("");
	const [start, setStart] = useState("");
	const [hours, setHours] = useState(2);
	const [batchSize, setBatchSize] = useState(5);
	const [reason, setReason] = useState("");
	const plan = () => {
		const from = start ? new Date(start) : new Date();
		return {
			releaseId,
			deviceIds: devices.map((d) => d.id),
			startsAt: from.toISOString(),
			endsAt: new Date(from.getTime() + hours * 3_600_000).toISOString(),
			batchSize,
		};
	};
	const preview = useMutation({ mutationFn: () => previewUpgrade(plan()) });
	const submit = useAdminAction(() => {
		const seen = preview.data;
		if (!seen) throw new Error("no preview");
		return requestUpgrade({
			...plan(),
			startsAt: seen.startsAt,
			endsAt: seen.endsAt,
			batchSize: seen.batchSize,
			digest: seen.digest,
			reason: reason.trim(),
		});
	});
	/** 任何一项改动后，之前的预检都不再有效。 */
	const change =
		<T,>(set: (value: T) => void) =>
		(value: T) => {
			set(value);
			preview.reset();
			submit.reset();
		};
	const seen = preview.data;
	const ready = seen?.summary.awaiting_approval ?? 0;
	const error = submit.error ?? preview.error;

	return (
		<Dialog open onOpenChange={(open) => !open && onClose()}>
			<DialogContent className="max-h-[90vh] max-w-2xl overflow-y-auto">
				<DialogTitle>
					{t("operations.upgrade.title", { count: devices.length })}
				</DialogTitle>
				<DialogDescription>
					{t("operations.upgrade.description")}
				</DialogDescription>
				<form
					className="flex flex-col gap-4"
					onSubmit={(event) => {
						event.preventDefault();
						if (seen) {
							submit.mutate(undefined, {
								onSuccess: (task) => onCreated(task.id),
							});
						} else {
							preview.mutate();
						}
					}}
				>
					<Field label={t("operations.upgrade.release")}>
						<select
							required
							value={releaseId}
							onChange={(e) => change(setReleaseId)(e.target.value)}
							className={selectClass}
						>
							<option value="" disabled>
								{t("operations.upgrade.choose")}
							</option>
							{releases.data?.items.map((item) => (
								<option key={item.id} value={item.id}>
									{item.component} {item.version}（{item.note || item.id}）
								</option>
							))}
						</select>
					</Field>
					<div className="grid gap-4 sm:grid-cols-3">
						<Field
							label={t("operations.upgrade.start")}
							hint={t("operations.upgrade.startHint")}
						>
							<Input
								type="datetime-local"
								value={start}
								onChange={(e) => change(setStart)(e.target.value)}
							/>
						</Field>
						<Field label={t("operations.upgrade.window")}>
							<select
								value={hours}
								onChange={(e) => change(setHours)(Number(e.target.value))}
								className={selectClass}
							>
								{HOURS.map((value) => (
									<option key={value} value={value}>
										{t("admin.assist.hours", { count: value })}
									</option>
								))}
							</select>
						</Field>
						<Field
							label={t("operations.upgrade.batch")}
							hint={t("operations.upgrade.batchHint")}
						>
							<select
								value={batchSize}
								onChange={(e) => change(setBatchSize)(Number(e.target.value))}
								className={selectClass}
							>
								{BATCHES.map((value) => (
									<option key={value} value={value}>
										{t("operations.task.total", { count: value })}
									</option>
								))}
							</select>
						</Field>
					</div>
					{seen && (
						<section className="flex flex-col gap-3 border-t pt-4">
							<p className="text-sm">
								{t("operations.upgrade.previewed", {
									count: seen.count,
									ready,
									start: formatTime(Date.parse(seen.startsAt)),
									end: formatTime(Date.parse(seen.endsAt)),
								})}
							</p>
							<Counts counts={seen.summary} />
							<Results items={seen.items} />
							<Field label={t("admin.reason")}>
								<Input
									required
									maxLength={200}
									value={reason}
									onChange={(e) => setReason(e.target.value)}
								/>
							</Field>
						</section>
					)}
					{Boolean(error) && (
						<p role="alert" className="text-sm text-red-600 dark:text-red-500">
							{errorText(error, t)}
						</p>
					)}
					<div className="flex justify-end gap-2">
						<Button type="button" variant="outline" onClick={onClose}>
							{t("cancel")}
						</Button>
						<Button
							type="submit"
							disabled={
								preview.isPending ||
								submit.isPending ||
								(seen !== undefined && ready === 0)
							}
						>
							{t(
								seen
									? "operations.upgrade.submit"
									: "operations.upgrade.preflight",
								{ count: ready },
							)}
						</Button>
					</div>
				</form>
			</DialogContent>
		</Dialog>
	);
}
