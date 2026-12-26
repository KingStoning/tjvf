// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { NODE_STATES, type Node, type NodeState } from "@/types/api";

export const ALL_GROUPS = "All";
/** 空串表示不按国家筛选。 */
export const ALL_COUNTRIES: string = "";
export const SORT_TYPES = [
	"default",
	"name",
	"uptime",
	"cpu",
	"mem",
	"disk",
	"up",
	"down",
] as const;

export type SortType = (typeof SORT_TYPES)[number];
export type SortOrder = "asc" | "desc";
export type StatusFilter = "all" | NodeState;

export const isSortType = (value: string): value is SortType =>
	SORT_TYPES.some((type) => type === value);
export const isSortOrder = (value: string): value is SortOrder =>
	value === "asc" || value === "desc";
export const isStatusFilter = (value: string): value is StatusFilter =>
	value === "all" || NODE_STATES.some((state) => state === value);
export const isCountryFilter = (value: string): value is string =>
	value === ALL_COUNTRIES || /^[A-Z]{2}$/.test(value);

const SORT_VALUE: Record<
	Exclude<SortType, "default" | "name">,
	(node: Node) => number | null
> = {
	uptime: (node) => node.uptimeSec,
	cpu: (node) => node.cpuPct,
	mem: (node) => node.memPct,
	disk: (node) => node.diskPct,
	up: (node) => node.txBps,
	down: (node) => node.rxBps,
};

/** 默认排列沿用原主题：有当前读数的在前，失联与待接入的在后，组内保持服务端顺序。 */
const DEFAULT_LAST = new Set<NodeState>(["offline", "pending"]);

export interface Filters {
	group: string;
	query: string;
	status: StatusFilter;
	country: string;
	sortType: SortType;
	sortOrder: SortOrder;
}

export interface CountryCount {
	code: string;
	count: number;
}

export interface Overview {
	total: number;
	counts: Record<NodeState, number>;
	/** 当前分组内出现过的国家及数量，按数量降序；没有国家的设备不计入。 */
	countries: CountryCount[];
	/** 没有任何设备提供速率时为 null，不显示零。 */
	upload: number | null;
	download: number | null;
	/** 是否有设备统计了本月流量。 */
	hasTraffic: boolean;
}

const sum = (nodes: Node[], read: (node: Node) => number | null) =>
	nodes.reduce<number | null>((total, node) => {
		const value = read(node);
		return value === null ? total : (total ?? 0) + value;
	}, null);

export function selectNodes(
	nodes: Node[],
	filters: Filters,
	collator: Intl.Collator,
): { nodes: Node[]; overview: Overview } {
	const { group, query, status, country, sortType, sortOrder } = filters;
	const inGroup =
		group === ALL_GROUPS
			? nodes
			: nodes.filter((node) => node.groups.some((g) => g.name === group));

	const counts = Object.fromEntries(
		NODE_STATES.map((state) => [state, 0]),
	) as Record<NodeState, number>;
	for (const node of inGroup) counts[node.state] += 1;
	const byCountry = new Map<string, number>();
	for (const node of inGroup) {
		if (node.country)
			byCountry.set(node.country, (byCountry.get(node.country) ?? 0) + 1);
	}
	const countries: CountryCount[] = [...byCountry.entries()]
		.map(([code, count]) => ({ code, count }))
		.sort((a, b) => b.count - a.count || a.code.localeCompare(b.code));
	// 概览描述当前分组，不受搜索与状态筛选影响。
	const overview: Overview = {
		total: inGroup.length,
		counts,
		countries,
		upload: sum(inGroup, (node) => node.txBps),
		download: sum(inGroup, (node) => node.rxBps),
		hasTraffic: inGroup.some(
			(node) => (node.monthRxBytes ?? node.monthTxBytes ?? null) !== null,
		),
	};

	const needle = query.trim().toLocaleLowerCase();
	const matched = inGroup.filter(
		(node) =>
			(status === "all" || node.state === status) &&
			(country === ALL_COUNTRIES || node.country === country) &&
			(!needle ||
				node.name.toLocaleLowerCase().includes(needle) ||
				node.id.toLocaleLowerCase().includes(needle)),
	);

	if (sortType === "default") {
		matched.sort(
			(a, b) =>
				Number(DEFAULT_LAST.has(a.state)) - Number(DEFAULT_LAST.has(b.state)),
		);
	} else {
		const direction = sortOrder === "asc" ? 1 : -1;
		matched.sort((a, b) => {
			if (sortType === "name")
				return direction * collator.compare(a.name, b.name);
			const read = SORT_VALUE[sortType];
			const [x, y] = [read(a), read(b)];
			// 未知值不参与比较，始终排在最后。
			if (x === null || y === null)
				return Number(x === null) - Number(y === null);
			return direction * (x - y);
		});
	}
	return { nodes: matched, overview };
}

export interface AttentionItem {
	node: Node;
	kind: "offline" | "disk" | "mem";
	value: number | null;
}

/** 与原主题进度条变红的界限一致。 */
export const HIGH_USAGE = 90;

/** 首页要回答的前两个问题：哪些设备失联，哪些资源接近耗尽。维护中的设备不提示。 */
export function selectAttention(nodes: Node[]): AttentionItem[] {
	const active = nodes.filter((node) => !node.maintenance);
	const high = (kind: "disk" | "mem", read: (node: Node) => number | null) =>
		active
			.filter((node) => (read(node) ?? 0) >= HIGH_USAGE)
			.map((node) => ({ node, kind, value: read(node) }))
			.sort((a, b) => (b.value ?? 0) - (a.value ?? 0));
	return [
		...active
			.filter((node) => node.state === "offline")
			.map((node) => ({ node, kind: "offline" as const, value: null })),
		...high("disk", (node) => node.diskPct),
		...high("mem", (node) => node.memPct),
	];
}
