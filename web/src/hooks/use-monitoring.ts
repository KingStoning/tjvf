import {
	keepPreviousData,
	type UseQueryResult,
	useQuery,
} from "@tanstack/react-query";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
	fetchAlerts,
	fetchHistory,
	fetchNode,
	fetchNodes,
	fetchTraffic,
	type NodeSnapshot,
} from "@/lib/api";
import type {
	HistoryMetric,
	HistoryRange,
	Node,
	NodeDetail,
	SourceHealth,
} from "@/types/api";

/** 可见页面每 15 秒刷新。标签页转入后台后暂停，切回时立即刷新。 */
export const REFRESH_MS = 15_000;
/** 连续刷新失败超过这个时间，旧的设备状态不再可信。 */
export const EXPIRE_MS = 45_000;

const polling = {
	refetchInterval: REFRESH_MS,
	refetchIntervalInBackground: false,
	refetchOnWindowFocus: "always",
} as const;

/** 服务长时间不可达时，把旧状态标为采集异常。从未上报过的设备不变。 */
export function expireNode<T extends Node>(node: T): T {
	return node.state === "pending"
		? node
		: { ...node, state: "source_error", stale: true };
}

function useFreshness(query: UseQueryResult<unknown>) {
	const { t } = useTranslation();
	const { isError, errorUpdatedAt, dataUpdatedAt } = query;
	const message = t("source.unreachable");
	return useMemo(
		() => ({
			expired: isError && errorUpdatedAt - dataUpdatedAt > EXPIRE_MS,
			// 浏览器与服务之间的故障优先于服务自报的状态。
			override: isError
				? ({
						status: "down",
						lastSuccessAt: null,
						affected: [],
						message,
					} satisfies SourceHealth)
				: null,
		}),
		[isError, errorUpdatedAt, dataUpdatedAt, message],
	);
}

export function useNodes() {
	const query = useQuery({
		queryKey: ["nodes"],
		queryFn: ({ signal }) => fetchNodes(signal),
		...polling,
	});
	const { expired, override } = useFreshness(query);
	const data = useMemo<NodeSnapshot | undefined>(() => {
		if (!query.data) return undefined;
		return {
			...query.data,
			items: expired ? query.data.items.map(expireNode) : query.data.items,
			sourceHealth: override ?? query.data.sourceHealth,
		};
	}, [query.data, expired, override]);
	return { ...pick(query), data };
}

export function useNode(nodeId: string) {
	const query = useQuery({
		queryKey: ["node", nodeId],
		queryFn: ({ signal }) => fetchNode(nodeId, signal),
		...polling,
	});
	const { expired, override } = useFreshness(query);
	const data = useMemo<NodeDetail | undefined>(() => {
		if (!query.data) return undefined;
		const node = expired ? expireNode(query.data) : query.data;
		return { ...node, sourceHealth: override ?? node.sourceHealth };
	}, [query.data, expired, override]);
	return { ...pick(query), data };
}

const pick = (query: UseQueryResult<unknown>) => ({
	error: query.error,
	isPending: query.isPending,
	isFetching: query.isFetching,
	refetch: query.refetch,
});

export function useAlerts() {
	return useQuery({
		queryKey: ["alerts"],
		queryFn: ({ signal }) => fetchAlerts(signal),
		...polling,
	});
}

const HISTORY_REFRESH: Record<HistoryRange, number> = {
	"1h": 60_000,
	"24h": 300_000,
	"7d": 900_000,
	"30d": 1_800_000,
};

export function useHistory(
	nodeId: string,
	range: HistoryRange,
	metrics: HistoryMetric[],
) {
	return useQuery({
		queryKey: ["history", nodeId, range, metrics.join(",")],
		queryFn: ({ signal }) => fetchHistory(nodeId, range, metrics, signal),
		enabled: metrics.length > 0,
		staleTime: 30_000,
		refetchInterval: HISTORY_REFRESH[range],
		// 切换时间范围时保留上一张图，避免闪烁。
		placeholderData: keepPreviousData,
	});
}

/** 流量由服务端按小时统计，不需要频繁刷新。 */
export function useTraffic(nodeId: string, enabled = true) {
	return useQuery({
		enabled,
		queryKey: ["traffic", nodeId],
		queryFn: ({ signal }) => fetchTraffic(nodeId, signal),
		staleTime: 60_000,
		refetchInterval: 300_000,
	});
}
