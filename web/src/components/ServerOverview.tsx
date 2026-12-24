// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import {
	ArrowDownCircleIcon,
	ArrowUpCircleIcon,
} from "@heroicons/react/20/solid";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Card, CardContent } from "@/components/ui/card";
import type { Overview, StatusFilter } from "@/features/servers/selectors";
import { formatBitRate } from "@/lib/format";
import { clickable, cn } from "@/lib/utils";
import { NODE_STATES } from "@/types/api";
import SkeletonBar from "./loading/SkeletonBar";

type Props = {
	/** 省略时显示占位。 */
	overview?: Overview;
	status?: StatusFilter;
	onStatusChange?: (status: StatusFilter) => void;
};

export default function ServerOverview({
	overview,
	status = "all",
	onStatusChange,
}: Props) {
	const { t } = useTranslation();
	const loading = overview === undefined;
	const others = NODE_STATES.filter(
		(state) =>
			state !== "online" && state !== "offline" && overview?.counts[state],
	);

	return (
		<section
			aria-busy={loading}
			className={cn(
				"grid grid-cols-2 gap-4 lg:grid-cols-4 server-overview",
				loading && "pointer-events-none",
			)}
		>
			<CountCard
				title={t("overview.total")}
				value={overview?.total}
				dot="bg-blue-500"
				className="hover:ring-blue-500 dark:hover:ring-blue-600"
				pressed={status === "all"}
				onClick={() => onStatusChange?.("all")}
			>
				{others.length > 0 && (
					<span
						className="truncate text-[11px] text-muted-foreground"
						title={others
							.map(
								(state) => `${t(`state.${state}`)} ${overview?.counts[state]}`,
							)
							.join(t("listSeparator"))}
					>
						{others.length === 1
							? `${t(`state.${others[0]}`)} ${overview?.counts[others[0]]}`
							: t("overview.others", {
									count: others.reduce(
										(sum, state) => sum + (overview?.counts[state] ?? 0),
										0,
									),
								})}
					</span>
				)}
			</CountCard>
			<CountCard
				title={t("overview.online")}
				value={overview?.counts.online}
				dot="bg-green-500"
				className={cn(
					"ring-1 hover:ring-green-500 dark:hover:ring-green-600",
					status === "online" &&
						"border-transparent ring-2 ring-green-500 dark:ring-green-600",
				)}
				pressed={status === "online"}
				onClick={() => onStatusChange?.("online")}
			/>
			<CountCard
				title={t("overview.offline")}
				value={overview?.counts.offline}
				dot="bg-red-500"
				className={cn(
					"ring-1 hover:ring-red-500 dark:hover:ring-red-600",
					status === "offline" &&
						"border-transparent ring-2 ring-red-500 dark:ring-red-600",
				)}
				pressed={status === "offline"}
				onClick={() => onStatusChange?.("offline")}
			/>
			<Card className="group ring-1 hover:ring-purple-500 dark:hover:ring-purple-600">
				<CardContent className="relative flex h-full items-center px-6 py-3">
					{loading ? (
						<OverviewPlaceholder network />
					) : (
						<section className="flex w-full flex-col gap-1">
							<p className="text-sm font-medium md:text-base">
								{t("overview.network")}
							</p>
							<p className="text-[10px] font-medium text-nowrap text-muted-foreground sm:text-[12px]">
								{t("overview.networkHint")}
							</p>
							<section className="-mr-1 flex flex-col items-start gap-1 sm:flex-row sm:items-center">
								<p className="flex items-center text-[11px] font-semibold text-nowrap">
									<ArrowUpCircleIcon
										aria-label={t("metric.up")}
										className="mr-0.5 size-3 sm:mb-px"
									/>
									{formatBitRate(overview.upload, " ")}
								</p>
								<p className="flex items-center text-[11px] font-semibold text-nowrap">
									<ArrowDownCircleIcon
										aria-label={t("metric.down")}
										className="mr-0.5 size-3"
									/>
									{formatBitRate(overview.download, " ")}
								</p>
							</section>
						</section>
					)}
				</CardContent>
			</Card>
		</section>
	);
}

function CountCard({
	title,
	value,
	dot,
	className,
	pressed,
	onClick,
	children,
}: {
	title: string;
	value: number | undefined;
	dot: string;
	className: string;
	pressed: boolean;
	onClick: () => void;
	children?: ReactNode;
}) {
	return (
		<Card
			{...clickable("button", onClick)}
			aria-pressed={pressed}
			className={cn("group cursor-pointer transition-all", className)}
		>
			<CardContent className="relative flex h-full items-center px-6 py-3">
				{value === undefined ? (
					<OverviewPlaceholder />
				) : (
					<section className="flex min-w-0 flex-col gap-1">
						<p className="text-sm font-medium md:text-base">{title}</p>
						<div className="flex items-center gap-2">
							<span className="relative flex h-2 w-2 shrink-0">
								<span
									className={cn(
										"relative inline-flex h-2 w-2 rounded-full",
										dot,
									)}
								/>
							</span>
							<span className="text-lg font-semibold tabular-nums">
								{value}
							</span>
							{children}
						</div>
					</section>
				)}
			</CardContent>
		</Card>
	);
}

function OverviewPlaceholder({ network = false }: { network?: boolean }) {
	return (
		<div aria-hidden="true" className="flex w-full flex-col gap-1">
			<div className="flex h-5 items-center md:h-6">
				<SkeletonBar className="h-4 w-20 max-w-full" />
			</div>
			{network ? (
				<>
					<div className="flex h-[15px] items-center sm:h-[18px]">
						<SkeletonBar className="h-3 w-28 max-w-full" />
					</div>
					<div className="flex flex-col gap-1 sm:flex-row">
						{[0, 1].map((key) => (
							<div key={key} className="flex h-[16.5px] items-center">
								<SkeletonBar className="h-3 w-14" />
							</div>
						))}
					</div>
				</>
			) : (
				<div className="flex h-7 items-center">
					<SkeletonBar className="h-5 w-12" />
				</div>
			)}
		</div>
	);
}
