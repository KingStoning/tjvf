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
	update: { state: UpdateState; reasons: string[] };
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
