// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { lazy, Suspense, useMemo } from "react";
import { useTranslation } from "react-i18next";
import HomeSkeleton from "@/components/loading/HomeSkeleton";
import ServerOverview from "@/components/ServerOverview";
import {
	ALL_COUNTRIES,
	ALL_GROUPS,
	selectNodes,
} from "@/features/servers/selectors";
import { ServerControls } from "@/features/servers/server-controls";
import { ServerList } from "@/features/servers/server-list";
import {
	BackendErrorState,
	EmptyState,
} from "@/features/servers/server-states";
import {
	useListPreferences,
	useRestoreScroll,
} from "@/features/servers/use-list-preferences";
import { useNodes } from "@/hooks/use-monitoring";
import { useSession } from "@/hooks/use-session";

const WorldMap = lazy(() => import("@/components/WorldMap"));

export default function Servers() {
	const { i18n } = useTranslation();
	const { data: session } = useSession();
	const { data, error, refetch } = useNodes();
	const stored = useListPreferences();
	useRestoreScroll(data !== undefined);

	const groupTabs = useMemo(
		() => [ALL_GROUPS, ...(session?.groups ?? []).map((group) => group.name)],
		[session?.groups],
	);
	// 分组权限可能已变化，保存的分组不存在时回到全部。
	const preferences = {
		...stored,
		group: groupTabs.includes(stored.group) ? stored.group : ALL_GROUPS,
	};
	const { group, query, status, sortType, sortOrder } = preferences;

	const collator = useMemo(
		() => new Intl.Collator(i18n.language, { numeric: true }),
		[i18n.language],
	);
	const items = data?.items;
	// 设备更换 IP 后国家可能变化。保存的国家已没有设备时回到全部，避免列表变空。
	const country = items?.some((node) => node.country === stored.country)
		? stored.country
		: ALL_COUNTRIES;
	const selected = useMemo(
		() =>
			items &&
			selectNodes(
				items,
				{ group, query, status, country, sortType, sortOrder },
				collator,
			),
		[items, group, query, status, country, sortType, sortOrder, collator],
	);

	if (!data || !selected) {
		return error ? (
			<BackendErrorState error={error} onRetry={refetch} />
		) : (
			<HomeSkeleton />
		);
	}

	return (
		<div className="mx-auto w-full max-w-5xl px-0">
			<ServerOverview
				overview={selected.overview}
				status={status}
				onStatusChange={preferences.setStatus}
			/>
			{data.items.length === 0 ? (
				<EmptyState kind="unauthorized" />
			) : (
				<>
					<ServerControls
						groupTabs={groupTabs}
						overview={selected.overview}
						preferences={{ ...preferences, country }}
					/>
					{preferences.map && (
						<Suspense fallback={null}>
							<WorldMap
								countries={selected.overview.countries}
								selected={country}
								onSelect={preferences.setCountry}
							/>
						</Suspense>
					)}
					<ServerList
						nodes={selected.nodes}
						inline={preferences.inline}
						traffic={preferences.traffic}
						now={Date.parse(data.asOf)}
						onClearFilters={() => {
							preferences.setGroup(ALL_GROUPS);
							preferences.setQuery("");
							preferences.setStatus("all");
							preferences.setCountry("");
						}}
					/>
				</>
			)}
		</div>
	);
}
