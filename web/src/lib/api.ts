import { isUnauthorizedError, requestJson } from "@/lib/http";
import type {
	AdminDevices,
	AlertPage,
	AssistInstallRequest,
	AssistOverview,
	AssistScope,
	AuditRecord,
	History,
	HistoryMetric,
	HistoryRange,
	Maintenance,
	Node,
	NodeDetail,
	NodePage,
	Session,
	Site,
	SourceHealth,
	Traffic,
} from "@/types/api";
import type {
	BastionAsset,
	OperationsOverview,
	ReleaseCatalogue,
	TaskDetail,
	TaskPage,
	TaskStatus,
	TerminalDetail,
	TerminalService,
	UpgradePlan,
	UpgradePreview,
} from "@/types/operations";

const BASE = "/api/v1";
const PAGE_SIZE = 100;
const MAX_PAGES = 50;

/** 会话的 CSRF 令牌只保存在内存中，随会话更新。 */
let csrfToken = "";

function get<T>(path: string, signal?: AbortSignal) {
	return requestJson<T>(BASE + path, { signal, cache: "no-store" });
}

function post<T>(path: string, body: unknown = {}) {
	return requestJson<T>(BASE + path, {
		method: "POST",
		headers: { "Content-Type": "application/json", "X-CSRF-Token": csrfToken },
		body: JSON.stringify(body),
	});
}

function remember(session: Session) {
	csrfToken = session.csrfToken;
	return session;
}

const id = encodeURIComponent;

export const fetchSite = (signal?: AbortSignal) => get<Site>("/site", signal);

/** 未登录时返回 null，其他失败照常抛出。 */
export async function fetchSession(
	signal?: AbortSignal,
): Promise<Session | null> {
	try {
		return remember(await get<Session>("/session", signal));
	} catch (error) {
		if (!isUnauthorizedError(error)) throw error;
		csrfToken = "";
		return null;
	}
}

export const login = async (username: string, password: string) =>
	remember(await post<Session>("/auth/login", { username, password }));

export const logout = () => post("/auth/logout");

export interface NodeSnapshot {
	items: Node[];
	asOf: string;
	sourceHealth: SourceHealth;
}

/** 读取全部可见设备。翻页期间快照可能更新，按 ID 去重并以后读到的为准。 */
export async function fetchNodes(signal?: AbortSignal): Promise<NodeSnapshot> {
	const items = new Map<string, Node>();
	let cursor: string | null = null;
	for (let page = 0; ; page++) {
		const query: string = cursor ? `&cursor=${id(cursor)}` : "";
		const result: NodePage = await get<NodePage>(
			`/nodes?limit=${PAGE_SIZE}${query}`,
			signal,
		);
		for (const node of result.items) items.set(node.id, node);
		cursor = result.nextCursor;
		if (!cursor || page + 1 >= MAX_PAGES) {
			return {
				items: [...items.values()],
				asOf: result.asOf,
				sourceHealth: result.sourceHealth,
			};
		}
	}
}

export const fetchNode = (nodeId: string, signal?: AbortSignal) =>
	get<NodeDetail>(`/nodes/${id(nodeId)}`, signal);

export const fetchHistory = (
	nodeId: string,
	range: HistoryRange,
	metrics: HistoryMetric[],
	signal?: AbortSignal,
) =>
	get<History>(
		`/nodes/${id(nodeId)}/history?range=${range}&metrics=${metrics.join(",")}`,
		signal,
	);

export const fetchTraffic = (nodeId: string, signal?: AbortSignal) =>
	get<Traffic>(`/nodes/${id(nodeId)}/traffic`, signal);

export const fetchAlerts = (signal?: AbortSignal) =>
	get<AlertPage>("/alerts", signal);

export const fetchOpsAvailable = (nodeId: string, signal?: AbortSignal) =>
	get<{ available: boolean }>(`/ops/nodes/${id(nodeId)}`, signal);

export const openOpsSession = (nodeId: string, ticket: string) =>
	post<{ url: string; auditId: string }>(`/ops/nodes/${id(nodeId)}/sessions`, {
		ticket,
	});

export const fetchAdminDevices = (signal?: AbortSignal) =>
	get<AdminDevices>("/admin/devices", signal);

export const approveDevice = (
	nodeId: string,
	body: { name: string; groupId: string; gateway: string; verified: boolean },
) => post(`/admin/devices/${id(nodeId)}/approve`, body);

export const editDevice = (
	nodeId: string,
	body: { name: string; groupId: string; ip?: string },
) => post(`/admin/devices/${id(nodeId)}/group`, body);

export const revokeDevice = (nodeId: string, reason: string) =>
	post(`/admin/devices/${id(nodeId)}/revoke`, { reason });

export const fetchMaintenance = (signal?: AbortSignal) =>
	get<{ items: Maintenance[] }>("/admin/maintenance", signal);

export const createMaintenance = (body: {
	nodeIds: string[];
	durationMin: number;
	reason: string;
}) => post("/admin/maintenance", body);

export const endMaintenance = (maintenanceId: string) =>
	post(`/admin/maintenance/${id(maintenanceId)}/end`);

export const fetchAssist = (signal?: AbortSignal) =>
	get<AssistOverview>("/admin/assist", signal);

export const createAssistKey = (body: {
	name: string;
	scopes: AssistScope[];
	groupIds: string[];
	days: number;
}) => post<{ key: string; mcpUrl: string }>("/admin/assist/keys", body);

export const revokeAssistKey = (keyId: string) =>
	post(`/admin/assist/keys/${id(keyId)}/revoke`);

export const createInstall = (body: AssistInstallRequest) =>
	post<{ id: string; command: string; expiresAt: string; uses: number }>(
		"/admin/assist/installs",
		body,
	);

export const revokeInstall = (installId: string) =>
	post(`/admin/assist/installs/${id(installId)}/revoke`);

export const fetchOperations = (signal?: AbortSignal) =>
	get<OperationsOverview>("/operations/devices", signal);

export const fetchReleases = (signal?: AbortSignal) =>
	get<ReleaseCatalogue>("/operations/releases", signal);

export const fetchTasks = (offset: number, signal?: AbortSignal) =>
	get<TaskPage>(`/operations/tasks?offset=${offset}`, signal);

export const fetchTask = (
	taskId: string,
	status: TaskStatus | "",
	signal?: AbortSignal,
) =>
	get<TaskDetail>(`/operations/tasks/${id(taskId)}?status=${status}`, signal);

/** 导出的报告由浏览器直接下载，沿用登录会话。 */
export const reportUrl = (taskId: string, status: TaskStatus | "") =>
	`${BASE}/operations/tasks/${id(taskId)}/report?status=${status}`;

/** 全部设备的升级条件，作为首次迁移的清单。 */
export const readinessUrl = `${BASE}/operations/readiness/report`;

export const previewUpgrade = (plan: UpgradePlan) =>
	post<UpgradePreview>("/operations/preflight", plan);

export const requestUpgrade = (
	plan: UpgradePlan & { digest: string; reason: string },
) => post<TaskDetail>("/operations/upgrades", plan);

export const approveWave = (taskId: string, digest: string, wave: number) =>
	post(`/operations/tasks/${id(taskId)}/approve`, { digest, wave });

export const controlTask = (
	taskId: string,
	action: "reject" | "pause" | "resume",
	reason: string,
) => post(`/operations/tasks/${id(taskId)}/${action}`, { reason });

export const cancelTask = (taskId: string) =>
	post<{ canceled: number; refused: { device_id: string; message: string }[] }>(
		`/operations/tasks/${id(taskId)}/cancel`,
	);

export const fetchTerminal = (nodeId: string, signal?: AbortSignal) =>
	get<TerminalDetail>(`/operations/devices/${id(nodeId)}`, signal);

export const searchBastionAssets = (query: string, signal?: AbortSignal) =>
	get<{ items: BastionAsset[] }>(`/operations/assets?q=${id(query)}`, signal);

export const registerTerminal = (
	nodeId: string,
	body: { service: TerminalService; assetId: string },
) => post(`/operations/devices/${id(nodeId)}/terminal`, body);

export const verifyTerminal = (
	nodeId: string,
	body: { bootId: string } | { note: string },
) => post(`/operations/devices/${id(nodeId)}/terminal/verify`, body);

export const openTerminal = (nodeId: string, ticket: string) =>
	post<{ url: string; sessionId: string }>(
		`/operations/devices/${id(nodeId)}/sessions`,
		{ ticket },
	);

export const endTerminal = (sessionId: string) =>
	post(`/operations/sessions/${id(sessionId)}/end`);

export const fetchAudit = (signal?: AbortSignal) =>
	get<{ items: AuditRecord[] }>("/admin/audit", signal);
