/** 适配服务与身份服务的数据契约，与 docs/openapi.yaml 保持一致。 */

export const NODE_STATES = [
	"online",
	"delayed",
	"offline",
	"source_error",
	"pending",
	"reachable",
] as const;

export type NodeState = (typeof NODE_STATES)[number];
export type DiskState = "ok" | "readonly" | "missing" | "error" | "unknown";
export type Role = "admin" | "viewer";

export interface Group {
	id: string;
	name: string;
}

export interface SourceHealth {
	status: "ok" | "degraded" | "down";
	lastSuccessAt: string | null;
	affected: string[];
	message: string;
}

/** 数值为 null 表示未知或未采集，界面显示 —，不得当作零。 */
export interface Node {
	id: string;
	name: string;
	state: NodeState;
	intervalSec: number;
	asOf: string | null;
	cpuPct: number | null;
	memPct: number | null;
	memEstimated: boolean;
	diskPct: number | null;
	diskState: DiskState;
	diskMount: string;
	diskAvailBytes: number | null;
	rxBps: number | null;
	txBps: number | null;
	uptimeSec: number | null;
	groups: Group[];
	capabilities: string[];
	maintenance: boolean;
	stale: boolean;
	/** 采集程序的类型与版本。1.2.0 以前的服务没有这两个字段；版本为 null 表示未知。 */
	probe?: string;
	probeVersion?: string | null;
	/** 设备地址，为 null 表示未知。ipManual 为真表示由管理员手动填写。 */
	ip?: string | null;
	ipManual?: boolean;
	country?: string;
	/** 系统信息与补充指标。旧版服务没有这些字段；为 null 表示采集程序没有提供。 */
	load1?: number | null;
	load5?: number | null;
	load15?: number | null;
	swapPct?: number | null;
	processCount?: number | null;
	tcpConns?: number | null;
	udpConns?: number | null;
	tempC?: number | null;
	cpuCores?: number | null;
	memTotalBytes?: number | null;
	diskTotalBytes?: number | null;
	/** 本月流量，定期统计。为 null 表示尚未统计或没有数据。 */
	monthRxBytes?: number | null;
	monthTxBytes?: number | null;
}

export interface NodeDetail extends Node {
	verified: boolean;
	sourceHealth: SourceHealth;
}

export interface NodePage {
	items: Node[];
	nextCursor: string | null;
	asOf: string;
	sourceHealth: SourceHealth;
}

export const HISTORY_RANGES = ["1h", "24h", "7d", "30d"] as const;
export type HistoryRange = (typeof HISTORY_RANGES)[number];
export type HistoryMetric =
	| "cpuPct"
	| "memPct"
	| "diskPct"
	| "rxBps"
	| "txBps"
	| "load1"
	| "load5"
	| "load15"
	| "swapPct"
	| "processCount"
	| "tcpConns"
	| "udpConns"
	| "tempC";
/** [Unix 毫秒, 数值]。null 表示曲线在此断开。 */
export type HistoryPoint = [number, number | null];

export interface HistorySeries {
	metric: HistoryMetric;
	unit: string;
	intervalSec: number;
	downsampled: boolean;
	points: HistoryPoint[];
}

export interface History {
	id: string;
	range: HistoryRange;
	from: string;
	to: string;
	asOf: string;
	series: HistorySeries[];
}

/** 流量统计。date 与 from 按 timeZone 的日期划分，字节数为 null 表示没有数据。 */
export interface TrafficDay {
	date: string;
	rxBytes: number | null;
	txBytes: number | null;
}

export interface Traffic {
	id: string;
	timeZone: string;
	asOf: string;
	month: { from: string; rxBytes: number | null; txBytes: number | null };
	days: TrafficDay[];
}

export interface Alert {
	id: string;
	nodeId: string;
	nodeName: string;
	groups: Group[];
	event: string;
	severity: string;
	status: "active" | "resolved";
	startedAt: string;
	resolvedAt: string | null;
	durationSec: number;
	suppressed: boolean;
	summary: string;
}

export interface AlertPage {
	items: Alert[];
	asOf: string;
	sourceHealth: SourceHealth;
}

export interface Site {
	name: string;
	description: string;
}

export interface Session {
	user: { id: string; username: string; role: Role };
	groups: Group[];
	csrfToken: string;
	site: Site;
}

export interface AdminDevice {
	id: string;
	name: string;
	status: "pending" | "active" | "revoked";
	groups: Group[];
	source: string;
	gateway: string;
	verified: boolean;
	ip: string;
	ipManual: boolean;
}

export interface AdminDevices {
	items: AdminDevice[];
	gateways: Group[];
	groups: Group[];
}

export interface Maintenance {
	id: string;
	reason: string;
	startsAt: string;
	endsAt: string;
	nodes: string[];
}

export interface AuditRecord {
	time: string;
	auditId: string;
	event: string;
	actor: string;
	target: string;
	ticket: string;
	/** requested 表示只记录了操作意图，结果未能写入。 */
	result: "requested" | "success" | "denied" | "failed";
	detail: string;
}

/** AI 接入密钥的权限：查看、安装与审核、改名与分组。 */
export type AssistScope =
	| "read"
	| "install"
	| "organize"
	| "diagnose"
	| "upgrade"
	| "audit";

export interface AssistKey {
	id: string;
	name: string;
	scopes: AssistScope[];
	groups: string[];
	createdBy: string;
	createdAt: string;
	expiresAt: string;
	lastUsedAt: string | null;
	revokedAt: string | null;
}

export interface AssistInstallRequest {
	kind: "agent" | "collector";
	name: string;
	groupId: string;
	uses: number;
	minutes: number;
	mount: string;
	interface: string;
	arch: string;
}

export interface AssistInstall {
	id: string;
	kind: "agent" | "collector";
	name: string;
	groupName: string;
	createdBy: string;
	maxUses: number;
	uses: { nodeId: string; name: string; at: string }[];
	createdAt: string;
	expiresAt: string;
	revokedAt: string | null;
}

export type AssistOverview =
	| { enabled: false }
	| {
			enabled: true;
			keys: AssistKey[];
			installs: AssistInstall[];
			groups: Group[];
			/** 是否已配置对应的一键安装方式。 */
			agent: boolean;
			collector: boolean;
			/** 已填写旧设备网关地址但不能使用时的原因，否则为空。 */
			collectorIssue: string;
			architectures: string[];
			mcpUrl: string;
	  };
