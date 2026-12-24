// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import {
	ClockIcon,
	ExclamationTriangleIcon,
	MagnifyingGlassIcon,
	ServerStackIcon,
} from "@heroicons/react/20/solid";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { errorText } from "@/lib/error-text";

const STATES = {
	unauthorized: ServerStackIcon,
	noMatch: MagnifyingGlassIcon,
	waiting: ClockIcon,
	upstream: ExclamationTriangleIcon,
};

/** 四种情况分别说明：无授权设备、无搜索结果、首次等待、上游故障。 */
export function EmptyState({
	kind,
	detail,
	action,
	className = "min-h-52",
}: {
	kind: keyof typeof STATES;
	detail?: string;
	action?: ReactNode;
	className?: string;
}) {
	const { t } = useTranslation();
	const Icon = STATES[kind];
	return (
		<div
			className={`server-empty-state mt-6 flex flex-col items-center justify-center gap-2 px-4 text-center ${className}`}
			role="status"
		>
			<Icon
				aria-hidden="true"
				className="size-7 text-stone-400 dark:text-stone-500"
			/>
			<p className="text-sm font-semibold">{t(`empty.${kind}.title`)}</p>
			<p className="max-w-md text-sm text-muted-foreground">
				{t(`empty.${kind}.description`)}
			</p>
			{detail && (
				<p className="mt-1 max-w-full rounded-md bg-stone-100 px-2 py-1 text-xs break-words text-stone-600 dark:bg-stone-800 dark:text-stone-300">
					{detail}
				</p>
			)}
			{action}
		</div>
	);
}

export function BackendErrorState({
	error,
	onRetry,
}: {
	error: unknown;
	onRetry: () => void;
}) {
	const { t } = useTranslation();
	return (
		<EmptyState
			kind="upstream"
			detail={errorText(error, t)}
			className="min-h-96"
			action={
				<Button
					variant="outline"
					size="sm"
					className="mt-2"
					onClick={() => onRetry()}
				>
					{t("error.retry")}
				</Button>
			}
		/>
	);
}
