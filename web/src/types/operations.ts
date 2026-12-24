/** 运维服务的数据契约，与 docs/openapi.yaml 保持一致。 */
import type { Group, NodeState } from "./api";

export type ProbeType =
	| "collector"
	| "agent"
	| "agent2"
	| "snmpv3"
	| "reachability";

/** 设备本身有没有终端服务，与当前账号的权限无关。unknown 表示没有登记，不推断。 */
export type TerminalState =
	| "ready"
	| "unverified"
	| "unbound"
	| "no_service"
	| "monitor_only"
	| "unknown";

export type UpdateState =
	| "ready"
	| "needs_migration"
	| "blocked"
	| "not_applicable"
	| "unknown";

export interface Feature {
	status: "ok" | "off" | "invalid" | "unavailable";
	message: string;
}

export interface Features {
	terminal: Feature;
	updates: Feature;
}

export interface OperationsDevice {
	id: string;
	name: string;
	state: NodeState;
	groups: Group[];
	probe: {
		type: string;
		version: string | null;
		platform: string;
		observedAt: string | null;
	};
	terminal: {
		state: TerminalState;
		service: "ssh" | "dropbear" | "none" | "unknown";
		access: "allowed" | "no_grant" | "grant_expired";
		/** 正在进行的会话数。 */
		active: number;
		asset: {
			id: string;
			name: string;
			verifiedBy: string;
			verifiedAt: string | null;
			method: string;
			issue: string;
		} | null;
	};
	update: {
		state: UpdateState;
		reasons: Reason[];
		/** 更新服务确认的版本。 */
		version: string | null;
		/** 进行中的升级任务，没有时为空。 */
		task: string;
		request: GrantState;
		approve: GrantState;
	};
}

export type GrantState = "allowed" | "no_grant" | "grant_expired";

export interface Reason {
	code: string;
	message: string;
}

export const TASK_STATUSES = [
	"pending_check",
	"needs_migration",
	"blocked",
	"awaiting_approval",
	"approved",
	"accepted",
	"running",
	"verifying",
	"succeeded",
	"failed",
	"canceled",
	"rolled_back",
] as const;
export type TaskStatus = (typeof TASK_STATUSES)[number];

/** 单台设备的结果。字段名称是对外约定，与 MCP 和导出报告一致。 */
export interface TaskResult {
	task_id: string;
	device_id: string;
	device_name: string;
	operation: string;
	status: TaskStatus;
	previous_version: string | null;
	target_version: string | null;
	observed_version: string | null;
	started_at: string | null;
	finished_at: string | null;
	duration_ms: number | null;
	error_code: string | null;
	error_message: string | null;
	audit_id: string | null;
	stdout: string | null;
	stderr: string | null;
	exit_code: number | null;
	wave: number;
	reasons: Reason[];
	result: Record<string, unknown> | null;
	rolled_back_at: string | null;
}

export type TaskCounts = Partial<Record<TaskStatus, number>>;

export interface TaskSummary {
	id: string;
	kind: "upgrade" | "diagnostic";
	operation: string;
	title: string;
	reason: string;
	component: string | null;
	targetVersion: string | null;
	createdBy: string;
	createdAt: string;
	startsAt: string;
	endsAt: string;
	digest: string;
	paused: { by: string; reason: string; at: string } | null;
	approvals: { wave: number; by: string; at: string }[];
	waves: number;
	/** 覆盖全部设备的数量。受理不等于成功。 */
	total: number;
	summary: TaskCounts;
	active: boolean;
	mine: boolean;
}

export interface TaskDetail extends TaskSummary {
	items: TaskResult[];
	matched: number;
	nextOffset: number | null;
}

export interface TaskPage {
	items: TaskSummary[];
	matched: number;
	nextOffset: number | null;
}

export interface Release {
	id: string;
	component: string;
	version: string;
	sha256: string;
	note: string;
	verified: { level: string; source: string; profile: string }[];
	/** 不能使用的原因，可以使用时为空。 */
	issue: string;
}

export interface ReleaseCatalogue {
	items: Release[];
	selfApproval: boolean;
	service: {
		name: string;
		cancelQueued: boolean;
		cancelRunning: boolean;
	} | null;
}

export interface UpgradePlan {
	releaseId: string;
	deviceIds: string[];
	startsAt?: string;
	endsAt?: string;
	batchSize: number;
}

export interface UpgradePreview {
	startsAt: string;
	endsAt: string;
	batchSize: number;
	digest: string;
	count: number;
	summary: TaskCounts;
	items: TaskResult[];
}

export type TerminalService = OperationsDevice["terminal"]["service"];

/** 打开终端前逐项核对的条件。ok 为 null 表示前面的条件不满足，无法判断。 */
export type TerminalCheck =
	| "feature"
	| "bastion"
	| "bound"
	| "verified"
	| "grant"
	| "user"
	| "mfa"
	| "permission"
	| "account";

export interface TerminalSession {
	id: string;
	user: string;
	state: "requested" | "connected" | "ended";
	ticket: string;
	reason: string;
	requestedAt: string;
	connectedAt: string | null;
	endedAt: string | null;
	count: number;
	unconfirmed: boolean;
	mine: boolean;
}

export interface TerminalDetail {
	device: OperationsDevice;
	features: Features;
	checks: { code: TerminalCheck; ok: boolean | null }[];
	sessions: TerminalSession[];
	/** 设备是否上报了开机标识，可用来自动确认资产身份。 */
	bootId: boolean;
	bastion: string;
}

export interface BastionAsset {
	id: string;
	name: string;
	platform: string;
	ssh: boolean;
}

export interface OperationsOverview {
	items: OperationsDevice[];
	features: Features;
	asOf: string;
}
