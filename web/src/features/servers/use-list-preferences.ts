import { useEffect, useRef, useState } from "react";
import { useNavigationType } from "react-router-dom";
import { useStoredState } from "@/hooks/use-stored-state";
import { takeScrollPosition } from "@/lib/navigation";
import { safeLocalStorage, safeSessionStorage } from "@/lib/storage";
import {
	ALL_COUNTRIES,
	ALL_GROUPS,
	isCountryFilter,
	isSortOrder,
	isSortType,
	isStatusFilter,
	type SortOrder,
	type SortType,
	type StatusFilter,
} from "./selectors";

const isString = (value: string): value is string => value.length <= 128;

/** 排序与视图长期保存；分组、搜索和状态筛选只在本次会话内保留。 */
export function useListPreferences() {
	const [group, setGroup] = useStoredState(
		safeSessionStorage,
		"selectedGroup",
		ALL_GROUPS,
		isString,
	);
	const [query, setQuery] = useStoredState(
		safeSessionStorage,
		"searchQuery",
		"",
		isString,
	);
	const [status, setStatus] = useStoredState<StatusFilter>(
		safeSessionStorage,
		"statusFilter",
		"all",
		isStatusFilter,
	);
	const [country, setCountry] = useStoredState<string>(
		safeSessionStorage,
		"countryFilter",
		ALL_COUNTRIES,
		isCountryFilter,
	);
	const [sortType, setSortType] = useStoredState<SortType>(
		safeLocalStorage,
		"sortType",
		"default",
		isSortType,
	);
	const [sortOrder, setSortOrder] = useStoredState<SortOrder>(
		safeLocalStorage,
		"sortOrder",
		"desc",
		isSortOrder,
	);
	// 窄屏进入时始终使用卡片，用户仍可手动切换。
	const [inline, setInline] = useState(
		() =>
			window.innerWidth >= 768 && safeLocalStorage.getItem("inline") === "1",
	);
	const toggleInline = () => {
		setInline(!inline);
		safeLocalStorage.setItem("inline", inline ? "0" : "1");
	};
	const [map, setMap] = useState(() => safeLocalStorage.getItem("map") === "1");
	const toggleMap = () => {
		setMap(!map);
		safeLocalStorage.setItem("map", map ? "0" : "1");
	};
	const [traffic, setTraffic] = useState(
		() => safeLocalStorage.getItem("monthTraffic") === "1",
	);
	const toggleTraffic = () => {
		setTraffic(!traffic);
		safeLocalStorage.setItem("monthTraffic", traffic ? "0" : "1");
	};
	return {
		group,
		setGroup,
		query,
		setQuery,
		status,
		setStatus,
		country,
		setCountry,
		sortType,
		setSortType,
		sortOrder,
		setSortOrder,
		inline,
		toggleInline,
		map,
		toggleMap,
		/** 用本月流量代替实时速率。 */
		traffic,
		toggleTraffic,
	};
}

export type ListPreferences = ReturnType<typeof useListPreferences>;

/** 从详情返回时，等列表渲染完成后恢复滚动位置。 */
export function useRestoreScroll(ready: boolean) {
	const isBack = useNavigationType() === "POP";
	const done = useRef(false);
	useEffect(() => {
		if (!ready || done.current) return;
		done.current = true;
		const top = takeScrollPosition();
		if (!isBack || top === null) return;
		requestAnimationFrame(() =>
			requestAnimationFrame(() =>
				window.scrollTo({ top, left: 0, behavior: "instant" }),
			),
		);
	}, [ready, isBack]);
}
