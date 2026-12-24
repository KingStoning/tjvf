import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogTitle,
} from "@/components/ui/dialog";
import { BackendErrorState } from "@/features/servers/server-states";
import { errorText } from "@/lib/error-text";

/** 统一处理管理数据的加载、失败与空列表。 */
export function AdminSection<T>({
	query,
	isEmpty,
	empty,
	children,
}: {
	query: {
		data: T | undefined;
		error: unknown;
		refetch: () => unknown;
	};
	isEmpty: (data: T) => boolean;
	empty: string;
	children: (data: T) => ReactNode;
}) {
	const { t } = useTranslation();
	const { data, error, refetch } = query;
	if (data === undefined) {
		return error ? (
			<BackendErrorState error={error} onRetry={refetch} />
		) : (
			<p role="status" className="py-10 text-center text-sm font-semibold">
				{t("loading")}
			</p>
		);
	}
	return (
		<>
			{Boolean(error) && (
				<p role="alert" className="mb-2 text-sm text-red-600 dark:text-red-500">
					{t("admin.staleList", { reason: errorText(error, t) })}
				</p>
			)}
			{isEmpty(data) ? (
				<p className="py-10 text-center text-sm text-muted-foreground">
					{empty}
				</p>
			) : (
				<Card className="overflow-hidden">{children(data)}</Card>
			)}
		</>
	);
}

export const selectClass =
	"h-10 w-full rounded-md border border-input bg-background px-3 text-sm";

/** 管理操作的确认表单。操作失败时保留填写内容并说明原因。 */
export function ActionDialog({
	title,
	description,
	submitLabel,
	destructive = false,
	pending,
	error,
	onSubmit,
	onClose,
	children,
}: {
	title: string;
	description?: string;
	submitLabel: string;
	destructive?: boolean;
	pending: boolean;
	error: unknown;
	onSubmit: () => void;
	onClose: () => void;
	children: ReactNode;
}) {
	const { t } = useTranslation();
	return (
		<Dialog open onOpenChange={(open) => !open && onClose()}>
			<DialogContent
				{...(description ? {} : { "aria-describedby": undefined })}
			>
				<DialogTitle>{title}</DialogTitle>
				{description && <DialogDescription>{description}</DialogDescription>}
				<form
					className="flex flex-col gap-4"
					onSubmit={(event) => {
						event.preventDefault();
						onSubmit();
					}}
				>
					{children}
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
							disabled={pending}
							className={
								destructive ? "bg-red-600 text-white hover:bg-red-700" : ""
							}
						>
							{submitLabel}
						</Button>
					</div>
				</form>
			</DialogContent>
		</Dialog>
	);
}
