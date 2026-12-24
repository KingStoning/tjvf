// 适配服务与身份服务的模拟数据。同一输入总是得到同一输出，供本地开发与视觉回归共用。

export const GROUPS = [
	{ id: "21", name: "旧固件" },
	{ id: "22", name: "新固件" },
	{ id: "23", name: "VPS" },
];

const ALL = ["cpu", "mem", "disk", "net", "uptime"];
const NO_READINGS = {
	cpuPct: null,
	memPct: null,
	diskPct: null,
	diskState: "unknown",
	diskAvailBytes: null,
	rxBps: null,
	txBps: null,
	uptimeSec: null,
};
export const LONG_NAME =
	"华东一区第三车间二号产线东侧立柱配电箱旁边的数据采集终端（备用）";

const iso = (ms) => new Date(ms).toISOString().replace(/\.\d+Z$/, "Z");

/** 每隔若干台设备出现一种特殊状态，覆盖界面需要区分的全部情况。 */
const SPECIAL = {
	3: { diskPct: 96.4, diskAvailBytes: 7_340_032 },
	5: { state: "delayed", age: 140 },
	7: { diskState: "readonly" },
	8: { state: "offline", age: 11_100 },
	10: { diskState: "missing", diskPct: null, diskAvailBytes: null },
	12: { state: "source_error", age: 900, stale: true },
	14: { diskState: "error", diskPct: null, diskAvailBytes: null },
	16: { state: "pending", age: null },
	18: {
		state: "reachable",
		capabilities: [],
		probe: "reachability",
		probeVersion: null,
		...NO_READINGS,
	},
	20: { memPct: 92.7 },
	22: { state: "offline", age: 93_600, maintenance: true },
	24: { cpuPct: null, txBps: null, rxBps: null },
};

export function makeDevice(index, now) {
	const { age = 20 + (index % 30), ...special } = SPECIAL[index] ?? {};
	const group = GROUPS[index % 10 === 9 ? 2 : index % 2];
	const device = {
		id: `dev-${String(index + 1).padStart(4, "0")}`,
		name: `${group.name === "VPS" ? "云主机" : "采集终端"} ${String(index + 1).padStart(3, "0")}`,
		state: "online",
		intervalSec: 60,
		cpuPct: ((index * 37) % 780) / 10 + 1.25,
		memPct: ((index * 53) % 700) / 10 + 12.5,
		memEstimated: group.name === "旧固件",
		diskPct: ((index * 29) % 650) / 10 + 8.75,
		diskState: "ok",
		diskMount: group.name === "VPS" ? "/" : "/data",
		diskAvailBytes: (index + 1) * 73_400_320,
		rxBps: ((index * 7919) % 90_000) * 137 + 512,
		txBps: ((index * 104_729) % 90_000) * 61 + 256,
		uptimeSec: (index + 1) * 98_765,
		groups: [group],
		capabilities: ALL,
		maintenance: false,
		stale: false,
		probe: group.name === "VPS" ? "agent" : "collector",
		// 旧采集器不报告版本，界面应显示“版本未知”。
		probeVersion: group.name === "VPS" ? "7.0.33" : index % 4 ? null : "1.2.0",
		...special,
		asOf: age === null ? null : iso(now - age * 1000),
	};
	if (device.state === "offline" || device.state === "pending") {
		Object.assign(device, NO_READINGS);
	}
	return device;
}

const HEALTHY = {
	status: "ok",
	lastSuccessAt: null,
	affected: [],
	message: "",
};

export const SCENARIOS = {
	/** 覆盖全部状态。 */
	default: (devices) => ({ devices }),
	/** 旧设备网关已填写但不能使用，其余与默认相同。 */
	"gateway-issue": (devices) => ({ devices }),
	/** 已接入堡垒机。 */
	operations: (devices) => ({ devices }),
	/** 运维服务停止，监控应照常显示。 */
	"operations-down": (devices) => ({ devices }),
	/** 全部正常。 */
	healthy: (devices, now) => ({
		devices: devices.map((device, index) => ({
			...device,
			...makeDevice(index % 2, now),
			id: device.id,
			name: device.name,
		})),
	}),
	/** 只含正常与失联两种状态，用于和原主题逐像素比较。 */
	parity: (devices, now) => ({
		devices: devices.map((device, index) =>
			device.state === "offline"
				? device
				: {
						...makeDevice(index + 100, now),
						id: device.id,
						name: device.name,
						groups: device.groups,
					},
		),
	}),
	/** 已登记，尚未收到首次上报。 */
	waiting: (devices) => ({
		devices: devices.map((device) => ({
			...device,
			...NO_READINGS,
			state: "pending",
			asOf: null,
		})),
	}),
	/** 其中一个网关故障，保留故障前的读数。 */
	degraded: (devices, now) => ({
		devices: devices.map((device, index) =>
			index % 3 === 0 && device.state === "online"
				? { ...device, state: "source_error", stale: true }
				: device,
		),
		health: {
			status: "degraded",
			lastSuccessAt: iso(now),
			affected: ["一号采集网关"],
			message: "部分采集来源异常，相关设备暂停失联判定",
		},
	}),
	/** 上游故障且没有任何可用数据。 */
	down: () => ({ failure: true, devices: [] }),
	/** 名称极长或包含标记字符，必须按纯文本显示。 */
	names: (devices) => ({
		devices: devices.map((device, index) => ({
			...device,
			name: [
				LONG_NAME,
				'<img src=x onerror="document.title=1">',
				"router-with-a-very-long-unbroken-ascii-hostname-in-building-7",
				"𠮷野家🏭 二期（测试）",
				device.name,
			][index % 5],
		})),
	}),
};

const RANGE_MS = { "1h": 3_600_000, "24h": 86_400_000, "7d": 604_800_000 };
const UNITS = { rxBps: "bit/s", txBps: "bit/s" };

function makeSeries(device, metric, from, to) {
	const intervalSec = metric === "diskPct" ? 300 : device.intervalSec;
	const step = Math.max(intervalSec * 1000, (to - from) / 480);
	const base = device[metric] ?? 40;
	// 时间范围的 55% 至 65% 没有采样。
	const [gapStart, gapEnd] = [0.55, 0.65].map((r) => from + (to - from) * r);
	const points = [];
	// 失联设备在最后一次上报之后没有采样。
	const end = Math.min(to, Date.parse(device.asOf));
	for (let time = from + step / 2; time <= end; time += step) {
		if (time > gapStart && time < gapEnd) {
			if (points.at(-1)?.[1] !== null) {
				points.push([Math.round((gapStart + gapEnd) / 2), null]);
			}
			continue;
		}
		const wave = Math.sin((time - from) / step / 6) * 0.18;
		const spike = Math.round((time - from) / step) % 37 === 0 ? 0.25 : 0;
		const value = base * (1 + wave + spike);
		points.push([
			Math.round(time / 1000) * 1000,
			metric.endsWith("Bps")
				? Math.round(value)
				: Math.round(Math.min(100, value) * 100) / 100,
		]);
	}
	return {
		metric,
		unit: UNITS[metric] ?? "%",
		intervalSec,
		downsampled: step > intervalSec * 1000,
		points,
	};
}

/** 设备能力。前几台覆盖终端的各种状态，其余没有登记。 */
function makeCapability(device, index) {
	const local = device.probe !== "reachability";
	const states = ["ready", "unverified", "unbound", "no_service"];
	const state = local ? (states[index] ?? "unknown") : "monitor_only";
	const services = { unbound: "dropbear", no_service: "none" };
	return {
		id: device.id,
		name: device.name,
		state: device.state,
		groups: device.groups,
		probe: {
			type: device.probe,
			version: device.probeVersion,
			platform: device.probe === "agent" ? "Ubuntu 24.04 LTS · x86_64" : "",
			observedAt: device.probeVersion && device.asOf,
		},
		terminal: {
			state,
			service: index < 2 ? "ssh" : (services[state] ?? "unknown"),
			access: index < 2 ? "allowed" : "no_grant",
			active: 0,
			asset:
				index < 2
					? {
							id: `asset-${index + 1}`,
							name: `asset-${index + 1}`,
							verifiedBy: index === 0 ? "admin" : "",
							verifiedAt: index === 0 ? device.asOf : null,
							method: index === 0 ? "boot_id" : "",
							issue: "",
						}
					: null,
		},
		update: local
			? { state: "needs_migration", reasons: ["no_updater"] }
			: { state: "not_applicable", reasons: [] },
	};
}

const error = (status, code, message) => ({
	status,
	body: { error: { code, message } },
});
const ok = (body, status = 200) => ({ status, body });

/** 返回处理函数：handle(method, url, body) → { status, body }。 */
export function createMockApi({
	count = 36,
	scenario = "default",
	now = () => Date.now(),
	signedIn = null,
} = {}) {
	let user = signedIn;
	const audit = [];
	const maintenance = [];
	const assist = { keys: [], installs: [] };
	const terminals = new Map();
	const sessions = [];
	const revoked = new Set();
	const overrides = new Map();
	const record = (event, target, detail = "", ticket = "") => {
		const auditId = `mock-${String(audit.length + 1).padStart(6, "0")}`;
		audit.unshift({
			time: iso(now()),
			auditId,
			event,
			actor: user?.username ?? "",
			target,
			ticket,
			result: "success",
			detail,
		});
		return ok({ ok: true, auditId });
	};

	const snapshot = () => {
		const at = Math.floor(now() / 1000) * 1000;
		const devices = Array.from({ length: count }, (_, i) => makeDevice(i, at));
		const result = SCENARIOS[scenario](devices, at);
		return {
			at,
			failure: result.failure ?? false,
			health: result.health ?? { ...HEALTHY, lastSuccessAt: iso(at) },
			devices: result.devices
				.filter((device) => !revoked.has(device.id))
				.map((device) => ({ ...device, ...overrides.get(device.id) })),
		};
	};
	const session = () => ({
		user: { id: "1", username: user.username, role: user.role },
		groups: GROUPS,
		csrfToken: "mock-csrf",
		site: { name: "", description: "" },
	});

	function handle(method, url, body = {}) {
		const { pathname, searchParams } = new URL(url, "http://mock");
		const path = pathname.replace("/api/v1", "");
		const route = `${method} ${path}`;
		if (route === "GET /site") return ok({ name: "", description: "" });
		if (route === "POST /auth/login") {
			if (body.password === "wrong") {
				return error(
					401,
					"invalid_credentials",
					"用户名或密码错误，或账号暂时锁定",
				);
			}
			user = {
				username: body.username,
				role: body.username === "admin" ? "admin" : "viewer",
			};
			record("login", "");
			return ok(session());
		}
		if (!user) return error(401, "unauthenticated", "请先登录");
		if (route === "GET /session") return ok(session());
		if (route === "POST /auth/logout") {
			user = null;
			return ok({ ok: true });
		}

		const state = snapshot();
		if (path.startsWith("/admin/")) return admin(route, path, body, state);
		if (path.startsWith("/operations/")) {
			return operations(route, path, body, state);
		}
		if (path.startsWith("/ops/nodes/")) {
			const id = path.split("/")[3];
			const available = user.role === "admin" && id === "dev-0001";
			if (method === "GET") return ok({ available });
			if (!available)
				return error(403, "ops_denied", "当前没有该设备的运维授权");
			const { auditId } = record("ops.open", id, "", body.ticket).body;
			return ok(
				{ url: `https://bastion.example.com/?asset=${id}`, auditId },
				201,
			);
		}
		if (state.failure) {
			return error(503, "source_unavailable", "监控中心暂时不可用");
		}
		if (path === "/nodes") {
			const start = Number(searchParams.get("cursor") ?? 0);
			const limit = Math.min(100, Number(searchParams.get("limit") ?? 50));
			const next = start + limit;
			return ok({
				items: state.devices.slice(start, next),
				nextCursor: next < state.devices.length ? String(next) : null,
				asOf: iso(state.at),
				sourceHealth: state.health,
			});
		}
		if (path === "/alerts") return ok(alerts(state));
		const [, , id, history] = path.split("/");
		const device = state.devices.find((item) => item.id === id);
		if (!device) return error(404, "not_found", "资源不存在");
		if (history !== "history") {
			return ok({ ...device, verified: true, sourceHealth: state.health });
		}
		const range = searchParams.get("range");
		const from = state.at - RANGE_MS[range];
		const has = (metric) =>
			device.capabilities.includes(
				{ cpuPct: "cpu", memPct: "mem", diskPct: "disk" }[metric] ?? "net",
			);
		return ok({
			id,
			range,
			from: iso(from),
			to: iso(state.at),
			asOf: iso(state.at),
			series:
				device.state === "pending"
					? []
					: searchParams
							.get("metrics")
							.split(",")
							.filter(has)
							.map((metric) => makeSeries(device, metric, from, state.at)),
		});
	}

	function alerts(state) {
		const items = state.devices.flatMap((device, index) => {
			const base = {
				id: `ev-${index}`,
				nodeId: device.id,
				nodeName: device.name,
				groups: device.groups,
				severity: "high",
				status: "active",
				resolvedAt: null,
				suppressed: device.maintenance,
			};
			const active = (event, summary, seconds) => ({
				...base,
				event,
				summary,
				startedAt: iso(state.at - seconds * 1000),
				durationSec: seconds,
			});
			if (device.state === "offline") {
				const seconds = (state.at - Date.parse(device.asOf)) / 1000 - 180;
				return [active("device_lost", "设备失联", seconds)];
			}
			if (device.diskPct >= 95) {
				return [active("disk_full", "数据盘空间不足", 5400)];
			}
			return index === 1
				? [
						{
							...active("device_lost", "设备失联", 90_000),
							status: "resolved",
							resolvedAt: iso(state.at - 86_400_000),
							durationSec: 3600,
						},
					]
				: [];
		});
		items.sort((a, b) => a.status.localeCompare(b.status));
		return { items, asOf: iso(state.at), sourceHealth: state.health };
	}

	function assistRoute(route, kind, id, action, body) {
		if (route === "GET /admin/assist") {
			return ok({
				enabled: true,
				...assist,
				groups: GROUPS,
				agent: true,
				collector: scenario !== "gateway-issue",
				collectorIssue:
					scenario === "gateway-issue"
						? "LOCAL_GATEWAY_ADDR 是域名或公网地址。旧设备上报的内容有签名但不加密，确认可以经公网传输后设置 LOCAL_GATEWAY_PUBLIC=yes"
						: "",
				architectures: ["armv5te-soft", "armv7a-hard", "aarch64", "x86_64"],
				mcpUrl: "https://monitor.example.com/mcp",
			});
		}
		const target = kind === "keys" ? "key" : "install";
		if (action === "revoke") {
			const item = assist[kind].find((entry) => entry.id === id);
			if (!item) return error(404, "rejected", "内容不存在或已撤销");
			item.revokedAt = iso(now());
			return record(`assist.${target}.revoke`, id);
		}
		const item = {
			id: `${target}-${assist[kind].length + 1}`,
			createdBy: user.username,
			createdAt: iso(now()),
			revokedAt: null,
		};
		record(`assist.${target}.create`, "", body.name);
		if (kind === "keys") {
			assist.keys.unshift({
				...item,
				name: body.name,
				scopes: body.scopes,
				groups: body.groupIds,
				expiresAt: iso(now() + body.days * 86_400_000),
				lastUsedAt: null,
			});
			return ok(
				{ key: "lmk_example", mcpUrl: "https://monitor.example.com/mcp" },
				201,
			);
		}
		const expiresAt = iso(now() + body.minutes * 60_000);
		assist.installs.unshift({
			...item,
			kind: body.kind,
			name: body.name,
			groupName: GROUPS.find((group) => group.id === body.groupId).name,
			maxUses: body.uses,
			uses: [],
			expiresAt,
		});
		const pack =
			body.kind === "collector"
				? ` --pack litemon-pack --arch ${body.arch}`
				: "";
		return ok(
			{
				id: item.id,
				command: `curl -fsSL https://monitor.example.com/install.sh | LITEMON_CODE=lmi_example sh -s -- --server https://monitor.example.com${pack}`,
				expiresAt,
				uses: body.uses,
			},
			201,
		);
	}

	function capability(device, index) {
		const item = makeCapability(device, index);
		Object.assign(item.terminal, terminals.get(device.id));
		item.terminal.active = sessions.filter(
			(s) => s.nodeId === device.id && s.state === "connected",
		).length;
		return item;
	}

	function terminal(method, id, action, body, state, features) {
		const index = state.devices.findIndex((device) => device.id === id);
		if (index < 0) return error(404, "not_found", "资源不存在");
		const device = capability(state.devices[index], index);
		const { state: service, access, asset } = device.terminal;
		if (method === "GET") {
			const on = features.terminal.status === "ok";
			const granted = access === "allowed";
			const checks = {
				feature: on,
				bastion: on || null,
				bound: asset !== null,
				verified: asset ? service === "ready" : null,
				grant: granted,
				user: granted || null,
				mfa: granted || null,
				permission: (granted && asset !== null) || null,
				account: (granted && asset !== null) || null,
			};
			return ok({
				device,
				features,
				checks: Object.entries(checks).map(([code, value]) => ({
					code,
					ok: value,
				})),
				sessions: sessions.filter((s) => s.nodeId === id),
				bootId: true,
				bastion: "https://bastion.example.com",
			});
		}
		if (action === "sessions") {
			if (service !== "ready" || access !== "allowed") {
				return error(403, "terminal_denied", "当前账号没有有效的终端授权");
			}
			const { auditId } = record("terminal.open", id, "", body.ticket).body;
			sessions.unshift({
				id: auditId,
				nodeId: id,
				user: user.username,
				state: "connected",
				ticket: body.ticket,
				reason: "",
				requestedAt: iso(now()),
				connectedAt: iso(now()),
				endedAt: null,
				count: 1,
				unconfirmed: false,
				mine: true,
			});
			return ok(
				{
					url: `https://bastion.example.com/luna/connect?login_to=${asset.id}`,
					sessionId: auditId,
				},
				201,
			);
		}
		if (action === "verify") {
			if (body.bootId && !body.bootId.startsWith("0123")) {
				return error(
					409,
					"rejected",
					"开机标识不一致：这项资产不是这台设备，或设备刚刚重启。确认是同一台时，请等待一个采样周期后重试",
				);
			}
			terminals.set(id, {
				state: "ready",
				asset: {
					...asset,
					verifiedAt: iso(now()),
					method: body.bootId ? "boot_id" : "manual",
				},
			});
			return record("terminal.verify", id, body.note);
		}
		const bound = body.assetId
			? { id: body.assetId, name: body.assetId, method: "", issue: "" }
			: null;
		terminals.set(id, {
			service: body.service,
			asset: bound,
			state: bound
				? "unverified"
				: ({ none: "no_service", unknown: "unknown" }[body.service] ??
					"unbound"),
		});
		return record("terminal.register", id, body.service);
	}

	function operations(route, path, body, state) {
		if (user.role !== "admin") return error(404, "not_found", "资源不存在");
		if (scenario === "operations-down") {
			return error(
				503,
				"operations_unavailable",
				"运维服务暂时不可用，监控不受影响",
			);
		}
		const status = scenario === "operations" ? "ok" : "off";
		const features = {
			terminal: { status, message: "" },
			updates: { status: "off", message: "" },
		};
		const [, , resource, id, , action] = path.split("/");
		if (route === "GET /operations/devices") {
			return ok({
				items: state.devices.map(capability),
				features,
				asOf: iso(state.at),
			});
		}
		if (route === "GET /operations/assets") {
			return ok({
				items: ["asset-8", "asset-9"].map((name) => ({
					id: name,
					name,
					platform: "Linux",
					ssh: true,
				})),
			});
		}
		if (resource === "devices") {
			const last = action ?? path.split("/")[4];
			return terminal(route.split(" ")[0], id, last, body, state, features);
		}
		if (resource === "sessions") {
			const session = sessions.find((s) => s.id === id);
			if (!session) return error(404, "not_found", "资源不存在");
			Object.assign(session, {
				state: "ended",
				reason: "ended_in_panel",
				endedAt: iso(now()),
			});
			return record("terminal.close", session.nodeId);
		}
		return error(404, "not_found", "资源不存在");
	}

	function admin(route, path, body, state) {
		if (user.role !== "admin") return error(404, "not_found", "资源不存在");
		const [, , resource, id, action] = path.split("/");
		if (route === "GET /admin/devices") {
			return ok({
				items: [
					...state.devices.map((device) => ({
						id: device.id,
						name: device.name,
						status: "active",
						groups: device.groups,
						source: "collector",
						gateway: "gw-01",
						verified: device.id !== "dev-0002",
					})),
					...[...revoked].map((nodeId) => ({
						id: nodeId,
						name: nodeId,
						status: "revoked",
						groups: [],
						source: "collector",
						gateway: "gw-01",
						verified: false,
					})),
					{
						id: "vps-new-01",
						name: "vps-new-01",
						status: "pending",
						groups: [],
						source: "agent",
						gateway: "",
						verified: false,
					},
				],
				gateways: [{ id: "gw-01", name: "一号采集网关" }],
				groups: GROUPS,
			});
		}
		if (route === "GET /admin/maintenance") return ok({ items: maintenance });
		if (route === "GET /admin/audit") return ok({ items: audit });
		if (resource === "assist") {
			return assistRoute(route, id, action, path.split("/")[5], body);
		}
		if (resource === "maintenance") {
			if (action === "end") {
				const item = maintenance.find((m) => m.id === id);
				if (!item) return error(404, "rejected", "维护期不存在");
				item.endsAt = iso(now());
				return record("maintenance.end", id);
			}
			maintenance.unshift({
				id: String(maintenance.length + 1),
				reason: body.reason,
				startsAt: iso(now()),
				endsAt: iso(now() + body.durationMin * 60_000),
				nodes: body.nodeIds,
			});
			return record("maintenance.create", body.nodeIds.join(","), body.reason);
		}
		if (action === "revoke") {
			revoked.add(id);
			return record("device.revoke", id, body.reason);
		}
		if (action === "group" || action === "approve") {
			revoked.delete(id);
			overrides.set(id, {
				groups: GROUPS.filter((group) => group.id === body.groupId),
				...(body.name && { name: body.name }),
			});
			return record(`device.${action}`, id, body.name ?? body.groupId);
		}
		return error(404, "not_found", "资源不存在");
	}

	return handle;
}
