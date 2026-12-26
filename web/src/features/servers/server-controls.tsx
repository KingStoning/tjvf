// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import {
	ArrowDownIcon,
	ArrowsUpDownIcon,
	ArrowUpIcon,
	ChartBarIcon,
	FunnelIcon,
	GlobeAltIcon,
	MagnifyingGlassIcon,
	MapIcon,
	ViewColumnsIcon,
	XMarkIcon,
} from "@heroicons/react/20/solid";
import { type ComponentProps, forwardRef, useState } from "react";
import { useTranslation } from "react-i18next";
import GroupSwitch from "@/components/GroupSwitch";
import { OptionMenu } from "@/components/OptionMenu";
import { countryFlag, countryName } from "@/lib/country";
import { cn } from "@/lib/utils";
import { NODE_STATES } from "@/types/api";
import { STATE_META } from "./node-state";
import {
	type Overview,
	SORT_TYPES,
	type SortType,
	type StatusFilter,
} from "./selectors";
import type { ListPreferences } from "./use-list-preferences";

/** 原主题的圆形开关按钮。 */
const RoundButton = forwardRef<
	HTMLButtonElement,
	ComponentProps<"button"> & { active: boolean; label: string }
>(({ active, label, className, ...props }, ref) => (
	<button
		type="button"
		ref={ref}
		aria-label={label}
		title={label}
		className={cn(
			"flex shrink-0 cursor-pointer flex-col items-center gap-0 rounded-[50px] bg-blue-100 p-2.5 text-blue-600 inset-shadow-2xs inset-shadow-white/20 transition-all dark:bg-blue-900 dark:text-blue-100",
			active &&
				"bg-blue-600 text-white inset-shadow-black/20 dark:bg-blue-100 dark:text-blue-600",
			className,
		)}
		{...props}
	/>
));
RoundButton.displayName = "RoundButton";

export function ServerControls({
	groupTabs,
	overview,
	preferences,
}: {
	groupTabs: string[];
	overview: Overview;
	preferences: ListPreferences;
}) {
	const { t, i18n } = useTranslation();
	const {
		query,
		setQuery,
		status,
		setStatus,
		country,
		setCountry,
		inline,
		toggleInline,
		map,
		toggleMap,
		traffic,
		toggleTraffic,
	} = preferences;
	const [searching, setSearching] = useState(query !== "");

	const statusOptions: { value: StatusFilter; label: React.ReactNode }[] = [
		{
			value: "all",
			label: <StatusOption label={t("state.all")} count={overview.total} />,
		},
		...NODE_STATES.map((state) => {
			const { icon: Icon, color } = STATE_META[state];
			return {
				value: state,
				label: (
					<StatusOption
						icon={<Icon aria-hidden="true" className={color} />}
						label={t(`state.${state}`)}
						count={overview.counts[state]}
					/>
				),
			};
		}),
	];

	const countryOptions: { value: string; label: React.ReactNode }[] = [
		{
			value: "",
			label: (
				<StatusOption label={t("filter.countryAll")} count={overview.total} />
			),
		},
		...overview.countries.map((c) => ({
			value: c.code,
			label: (
				<StatusOption
					icon={<span aria-hidden="true">{countryFlag(c.code)}</span>}
					label={countryName(c.code, i18n.language) || c.code}
					count={c.count}
				/>
			),
		})),
	];

	return (
		<>
			<div className="mt-6 flex items-center justify-between gap-2 server-overview-controls">
				<section className="flex w-full items-center gap-2 overflow-hidden">
					<RoundButton
						active={searching}
						label={t("filter.search")}
						aria-expanded={searching}
						onClick={() => {
							if (searching) setQuery("");
							setSearching(!searching);
						}}
					>
						<MagnifyingGlassIcon className="size-[13px]" />
					</RoundButton>
					<OptionMenu
						align="start"
						trigger={
							<RoundButton
								active={status !== "all"}
								label={
									status === "all"
										? t("filter.status")
										: `${t("filter.status")}：${t(`state.${status}`)}`
								}
							>
								<FunnelIcon className="size-[13px]" />
							</RoundButton>
						}
						options={statusOptions}
						value={status}
						onChange={setStatus}
					/>
					<RoundButton
						active={inline}
						label={t("filter.inline")}
						aria-pressed={inline}
						onClick={toggleInline}
					>
						<ViewColumnsIcon className="size-[13px]" />
					</RoundButton>
					<RoundButton
						active={map}
						label={t("map.toggle")}
						aria-pressed={map}
						onClick={toggleMap}
					>
						<MapIcon className="size-[13px]" />
					</RoundButton>
					{(overview.hasTraffic || traffic) && (
						<RoundButton
							active={traffic}
							label={t("hostInfo.toggleTraffic")}
							aria-pressed={traffic}
							onClick={toggleTraffic}
						>
							<ChartBarIcon className="size-[13px]" />
						</RoundButton>
					)}
					{overview.countries.length > 0 && (
						<OptionMenu
							align="start"
							trigger={
								<RoundButton
									active={country !== ""}
									label={
										country === ""
											? t("filter.country")
											: `${t("filter.country")}：${countryName(country, i18n.language) || country}`
									}
								>
									<GlobeAltIcon className="size-[13px]" />
								</RoundButton>
							}
							options={countryOptions}
							value={country}
							onChange={setCountry}
						/>
					)}
					<GroupSwitch
						tabs={groupTabs}
						currentTab={preferences.group}
						setCurrentTab={preferences.setGroup}
					/>
				</section>
				<SortControl preferences={preferences} />
			</div>
			{searching && (
				<div className="relative mt-3">
					<MagnifyingGlassIcon
						aria-hidden="true"
						className="pointer-events-none absolute top-1/2 left-3.5 size-4 -translate-y-1/2 text-muted-foreground"
					/>
					<input
						type="search"
						// biome-ignore lint/a11y/noAutofocus: 用户刚点击搜索按钮，焦点应进入输入框。
						autoFocus={query === ""}
						value={query}
						maxLength={64}
						onChange={(e) => setQuery(e.target.value)}
						aria-label={t("filter.searchLabel")}
						placeholder={t("filter.searchPlaceholder")}
						className="h-9 w-full rounded-full border bg-card pr-10 pl-10 text-sm shadow-xs outline-hidden placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-blue-500 [&::-webkit-search-cancel-button]:hidden"
					/>
					{query && (
						<button
							type="button"
							aria-label={t("filter.clear")}
							onClick={() => setQuery("")}
							className="absolute top-1/2 right-3 -translate-y-1/2 p-1 text-muted-foreground hover:text-foreground"
						>
							<XMarkIcon className="size-4" />
						</button>
					)}
				</div>
			)}
		</>
	);
}

function StatusOption({
	icon,
	label,
	count,
}: {
	icon?: React.ReactNode;
	label: string;
	count: number;
}) {
	return (
		<span className="flex w-full items-center gap-2">
			{icon ?? <span className="size-4" />}
			<span className="flex-1">{label}</span>
			<span className="ml-3 text-muted-foreground tabular-nums">{count}</span>
		</span>
	);
}

function SortControl({ preferences }: { preferences: ListPreferences }) {
	const { t } = useTranslation();
	const { sortType, setSortType, sortOrder, setSortOrder } = preferences;
	const active = sortType !== "default";
	const Icon = !active
		? ArrowsUpDownIcon
		: sortOrder === "asc"
			? ArrowUpIcon
			: ArrowDownIcon;
	return (
		<div
			className={cn(
				"flex h-8 shrink-0 items-center rounded-full border border-stone-200 bg-white text-sm text-stone-600 shadow-xs transition-all dark:border-stone-800 dark:bg-stone-800 dark:text-stone-300 dark:shadow-none",
				active && "text-blue-600 dark:text-blue-400",
			)}
		>
			<button
				type="button"
				aria-label={t(sortOrder === "asc" ? "sort.toDesc" : "sort.toAsc")}
				onClick={() => setSortOrder(sortOrder === "asc" ? "desc" : "asc")}
				disabled={!active}
				className="flex h-full cursor-pointer items-center gap-1.5 px-3 disabled:cursor-not-allowed disabled:opacity-40"
			>
				<Icon className="size-3.5 shrink-0 text-stone-900 dark:text-stone-100" />
				<span className="font-medium text-stone-900 dark:text-stone-100">
					{t("sort.label")}
				</span>
			</button>
			<span className="mb-0.5 text-stone-300 dark:text-stone-600">|</span>
			<span className="relative mr-3.25 ml-2 inline-flex items-center">
				<span
					className="pointer-events-none text-sm font-medium whitespace-nowrap opacity-0 select-none"
					aria-hidden="true"
				>
					{t(`sort.types.${sortType}`)}
				</span>
				<select
					aria-label={t("sort.metric")}
					value={sortType}
					onChange={(e) => {
						const next = e.target.value as SortType;
						setSortType(next);
						// 名称从前往后，数值从高到低，先看到最需要关注的设备。
						setSortOrder(next === "name" ? "asc" : "desc");
					}}
					className="absolute inset-0 cursor-pointer appearance-none bg-transparent text-sm font-medium outline-hidden focus-visible:rounded-sm focus-visible:ring-2 focus-visible:ring-blue-500"
				>
					{SORT_TYPES.map((type) => (
						<option key={type} value={type}>
							{t(`sort.types.${type}`)}
						</option>
					))}
				</select>
			</span>
		</div>
	);
}
