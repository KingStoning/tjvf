// 视觉回归。
//   node tests/visual/run.mjs            与原主题对照，并与已提交的基准比较
//   node tests/visual/run.mjs --update   人工审阅后更新基准与对照图
// 事先执行 tests/visual/build-upstream.sh 和 web/ 的 pnpm build。
//
// 条件：同一浏览器、同一字体、DPR 1、固定时间、同一组模拟数据、关闭动画。
// 对照只屏蔽 MASKS 中登记的区域。像素差指任一颜色通道相差超过 26（约 10%）。
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createMockApi } from "../fixtures/api.mjs";
import { chromium } from "../lib/playwright.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const UPDATE = process.argv.includes("--update");
const NOW = Date.parse("2026-01-15T05:35:26Z");
const VIEWPORTS = [
	[390, 844],
	[768, 1024],
	[1440, 900],
];
const THEMES = ["light", "dark"];
const MAX_DIFF = 1; // 百分比
const MAX_OFFSET = 2; // 像素
const COUNT = 36;

/** 对照时屏蔽的内容与原因：[原主题选择器, 本项目选择器, 原因]。相对组件查找，^ 开头的在整页查找。 */
const MASKS = {
	count: [
		["section > p:first-child", "section > p:first-child", "“服务器”改称“设备”"],
		["^.server-overview img", "^.server-overview img", "插画移除（窄屏时从网络卡片向上伸入“在线”卡片）"],
	],
	network: [
		["section, img", "section", "累计流量改为当前速率合计，单位改为比特每秒，插画移除"],
	],
	controls: [
		["section > button svg, section > section button svg", "section > button svg", "地图、服务按钮改为搜索、状态筛选"],
		[".rounded-3xl.cursor-pointer:not(.text-black)", "section [role=group] button[aria-pressed=false]", "未选中的分组文字加深，提高可读性"],
	],
	card: [
		["section:first-of-type > *:not(:first-child)", "section:first-of-type > *:not(:first-child)", "国旗改为状态图标，计费信息改为状态说明"],
		["section + div:not(:has(section))", "section + p", "计费信息改为状态说明（窄屏）"],
		["section.grid-cols-5 > div:nth-child(n+3) > p", "section.grid-cols-5 > div:nth-child(n+3) > p", "“存储、上传、下载”改称“磁盘、上行、下行”"],
		["section.grid-cols-5 > div:nth-child(n+4)", "section.grid-cols-5 > div:nth-child(n+4)", "字节每秒改为比特每秒"],
	],
};
const COMPONENTS = [
	["概览：总数", ".server-overview > :nth-child(1)", "count"],
	["概览：在线", ".server-overview > :nth-child(2)", "count"],
	["概览：失联", ".server-overview > :nth-child(3)", "count"],
	["概览：网络", ".server-overview > :nth-child(4)", "network"],
	["筛选与排序", ".server-overview-controls", "controls"],
	["正常卡片 1", ".server-card-list > :nth-child(1)", "card"],
	["正常卡片 2", ".server-card-list > :nth-child(2)", "card"],
	["正常卡片 3", ".server-card-list > :nth-child(3)", "card"],
	["正常卡片 4", ".server-card-list > :nth-child(4)", "card"],
	["失联卡片", ".server-card-list > :last-child", "card"],
];
/** 只比较位置：内容按计划改动，单独审阅。 */
const BOUNDARIES = [
	["顶栏", ".header-top"],
	["概览标题", ".header-timer"],
	["概览卡片区", ".server-overview"],
	["筛选区", ".server-overview-controls"],
	["设备列表", ".server-card-list"],
];

const TYPES = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".json": "application/json", ".svg": "image/svg+xml", ".png": "image/png", ".webp": "image/webp", ".woff2": "font/woff2" };
function serve(root) {
	if (!fs.existsSync(path.join(root, "index.html"))) throw new Error(`缺少构建产物 ${root}`);
	const server = http.createServer((req, res) => {
		let file = path.join(root, path.normalize(new URL(req.url, "http://x").pathname));
		if (!fs.existsSync(file) || fs.statSync(file).isDirectory()) file = path.join(root, "index.html");
		res.writeHead(200, { "content-type": TYPES[path.extname(file)] ?? "application/octet-stream" });
		fs.createReadStream(file).pipe(res);
	});
	return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve({ url: `http://127.0.0.1:${server.address().port}`, close: () => server.close() })));
}

/** 把同一组设备转换为原主题的数据格式。 */
function toNezha(items, groups) {
	const unit = 1e6;
	const servers = items.map((d, i) => ({
		id: i + 1,
		name: d.name,
		public_note: JSON.stringify({ billingDataMod: { startDate: "", endDate: "", autoRenewal: "", cycle: "", amount: "0" } }),
		last_active: d.state === "online" ? new Date(NOW).toISOString() : new Date(NOW - 1e7).toISOString(),
		country_code: "cn",
		host: { platform: "linux", platform_version: "", cpu: [], gpu: [], mem_total: unit, disk_total: unit, swap_total: 0, arch: "", boot_time: 0, version: "" },
		state: { cpu: d.cpuPct ?? 0, mem_used: ((d.memPct ?? 0) / 100) * unit, disk_used: ((d.diskPct ?? 0) / 100) * unit, swap_used: 0, net_in_transfer: 0, net_out_transfer: 0, net_in_speed: (d.rxBps ?? 0) / 8, net_out_speed: (d.txBps ?? 0) / 8, uptime: d.uptimeSec ?? 0, load_1: 0, load_5: 0, load_15: 0, tcp_conn_count: 0, udp_conn_count: 0, process_count: 0, temperatures: [], gpu: [] },
	}));
	return {
		"/api/v1/setting": { config: { debug: false, language: "zh-CN", site_name: "设备监控", custom_code: "" }, version: "" },
		"/api/v1/server-group": groups.map((g, i) => ({ group: { id: i + 1, name: g.name, created_at: "", updated_at: "" }, servers: items.flatMap((d, n) => (d.groups[0].name === g.name ? [n + 1] : [])) })),
		"/api/v1/service": { services: { 1: { service_name: "", current_up: 0, current_down: 0, total_up: 0, total_down: 0, delay: [], up: [], down: [] } }, cycle_transfer_stats: {} },
		"/api/v1/profile": { id: 1, username: "admin", password: "", created_at: "", updated_at: "" },
		ws: { now: NOW, online: 1, servers },
	};
}

const mock = (scenario) => createMockApi({ count: COUNT, scenario, now: () => NOW, signedIn: { username: "admin", role: "admin" } });

async function open(browser, [width, height], theme, base, route, target) {
	const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, colorScheme: theme, locale: "zh-CN", timezoneId: "Asia/Shanghai", reducedMotion: "reduce" });
	await context.clock.setFixedTime(NOW);
	await context.addInitScript(() => localStorage.setItem("language", "zh-CN"));
	const page = await context.newPage();
	await route(page);
	await page.goto(base + target);
	await page.addStyleTag({ content: "*,*::before,*::after{animation:none!important;transition:none!important;caret-color:transparent!important}" });
	await page.waitForSelector(target === "/" ? ".server-card-list > *" : ".recharts-surface path.recharts-curve");
	await page.evaluate(() => document.fonts.ready);
	await page.waitForLoadState("networkidle");
	await page.waitForTimeout(200);
	return page;
}
const routeOurs = (scenario) => (page) => {
	const handle = mock(scenario);
	return page.route("**/api/v1/**", (route) => {
		const { status, body } = handle(route.request().method(), route.request().url(), {});
		return route.fulfill({ status, json: body });
	});
};
const routeUpstream = async (page) => {
	const handle = mock("parity");
	const data = toNezha(handle("GET", "/api/v1/nodes").body.items, handle("GET", "/api/v1/session").body.groups);
	await page.route("**/api/v1/**", (route) => route.fulfill({ json: { success: true, data: data[new URL(route.request().url()).pathname] ?? [] } }));
	await page.routeWebSocket("**/api/v1/ws/server", (ws) => ws.send(JSON.stringify(data.ws)));
};

const box = (page, selector) => page.locator(selector).first().evaluate((el) => {
	const { x, y, width, height } = el.getBoundingClientRect();
	return { x: x + scrollX, y: y + scrollY, width, height };
});
const within = (page, selector, inner) => page.locator(selector).first().evaluate((el, query) => {
	const base = el.getBoundingClientRect();
	const found = query.startsWith("^") ? document.querySelectorAll(query.slice(1)) : el.querySelectorAll(query);
	return [...found].map((child) => {
		const r = child.getBoundingClientRect();
		return [r.x - base.x, r.y - base.y, r.width, r.height];
	}).filter((r) => r[2] && r[3]);
}, inner);

/** 在浏览器中比较两张图，返回差异百分比与标出差异的图。 */
async function compare(page, left, right, masks = []) {
	return page.evaluate(async ([a, b, rects]) => {
		const load = async (data) => createImageBitmap(await (await fetch(`data:image/png;base64,${data}`)).blob());
		const [ia, ib] = [await load(a), await load(b)];
		const [w, h] = [Math.max(ia.width, ib.width), Math.max(ia.height, ib.height)];
		const pixels = (image) => {
			const canvas = new OffscreenCanvas(w, h);
			const ctx = canvas.getContext("2d");
			ctx.drawImage(image, 0, 0);
			ctx.fillStyle = "#f0f";
			for (const [x, y, rw, rh] of rects) ctx.fillRect(Math.floor(x), Math.floor(y), Math.ceil(rw) + 1, Math.ceil(rh) + 1);
			return ctx.getImageData(0, 0, w, h);
		};
		const [pa, pb] = [pixels(ia), pixels(ib)];
		const out = new ImageData(w, h);
		let diff = 0;
		let masked = 0;
		for (let i = 0; i < pa.data.length; i += 4) {
			const same = [0, 1, 2, 3].every((c) => Math.abs(pa.data[i + c] - pb.data[i + c]) <= 26);
			const hidden = pa.data[i] === 255 && pa.data[i + 1] === 0 && pa.data[i + 2] === 255;
			const gray = 255 - (255 - (pb.data[i] + pb.data[i + 1] + pb.data[i + 2]) / 3) * 0.25;
			if (hidden) masked++;
			if (!same) diff++;
			out.data.set(!same ? [230, 0, 0, 255] : hidden ? [200, 200, 235, 255] : [gray, gray, gray, 255], i);
		}
		const canvas = new OffscreenCanvas(w, h);
		canvas.getContext("2d").putImageData(out, 0, 0);
		const bytes = new Uint8Array(await (await canvas.convertToBlob()).arrayBuffer());
		return { percent: (diff / (w * h)) * 100, masked: (masked / (w * h)) * 100, image: btoa(bytes.reduce((s, x) => s + String.fromCharCode(x), "")) };
	}, [left.toString("base64"), right.toString("base64"), masks]);
}

/** 原主题、本项目、差异三张并排。 */
async function sideBySide(browser, images, file) {
	const page = await browser.newPage();
	await page.setContent(`<body style="margin:0;display:inline-flex;gap:8px;background:#888">${images.map((d) => `<img src="data:image/png;base64,${d}">`).join("")}</body>`);
	await page.waitForFunction(() => [...document.images].every((i) => i.complete));
	await page.locator("body").screenshot({ path: file });
	await page.close();
}

const browser = await chromium.launch();
const upstream = await serve(path.join(HERE, ".cache/upstream/dist"));
const ours = await serve(path.join(HERE, "../../web/dist"));
const out = path.join(HERE, "out");
fs.rmSync(out, { recursive: true, force: true });
for (const dir of [out, path.join(HERE, "baseline"), path.join(HERE, "parity")]) fs.mkdirSync(dir, { recursive: true });
const failures = [];
const report = { browser: browser.version(), time: new Date(NOW).toISOString(), devices: COUNT, limits: { diffPercent: MAX_DIFF, offsetPx: MAX_OFFSET }, masks: Object.values(MASKS).flat().map((m) => m[2]), parity: {}, baseline: {} };
const note = (ok, text) => {
	if (!ok) failures.push(text);
};

for (const size of VIEWPORTS) {
	await Promise.all(THEMES.map(async (theme) => {
		const id = `${size[0]}x${size[1]}-${theme}`;
		// 一、与原主题逐组件对照。
		const [up, my] = await Promise.all([open(browser, size, theme, upstream.url, routeUpstream, "/"), open(browser, size, theme, ours.url, routeOurs("parity"), "/")]);
		const rows = [];
		for (const [name, selector] of BOUNDARIES) {
			const [a, b] = await Promise.all([box(up, selector), box(my, selector)]);
			const offset = Math.max(Math.abs(a.x - b.x), Math.abs(a.y - b.y), Math.abs(a.width - b.width), name === "设备列表" ? 0 : Math.abs(a.height - b.height));
			rows.push({ name, offsetPx: +offset.toFixed(2) });
			note(offset <= MAX_OFFSET, `${id} ${name} 边界偏移 ${offset.toFixed(1)} px`);
		}
		for (const [name, selector, kind] of COMPONENTS) {
			const [a, b] = await Promise.all([box(up, selector), box(my, selector)]);
			const offset = Math.max(...["x", "width", "height"].map((k) => Math.abs(a[k] - b[k])));
			const masks = (await Promise.all(MASKS[kind].flatMap(([l, r]) => [within(up, selector, l), within(my, selector, r)]))).flat();
			const [ia, ib] = await Promise.all([up, my].map((p) => p.locator(selector).first().screenshot({ animations: "disabled" })));
			const { percent, masked, image } = await compare(my, ia, ib, masks);
			rows.push({ name, diffPercent: +percent.toFixed(3), maskedPercent: +masked.toFixed(1), offsetPx: +offset.toFixed(2) });
			if (percent > MAX_DIFF) await sideBySide(browser, [ia.toString("base64"), ib.toString("base64"), image], path.join(out, `parity-${id}-${name.replace(/[：\s]/g, "")}.png`));
			note(percent <= MAX_DIFF, `${id} ${name} 像素差 ${percent.toFixed(2)}%`);
			note(offset <= MAX_OFFSET, `${id} ${name} 尺寸偏移 ${offset.toFixed(1)} px`);
		}
		report.parity[id] = rows;
		await Promise.all([up, my].map((p) => p.evaluate(() => scrollTo(0, 0))));
		const shots = await Promise.all([up, my].map((p) => p.screenshot({ animations: "disabled" })));
		const whole = await compare(my, ...shots);
		await sideBySide(browser, [...shots.map((s) => s.toString("base64")), whole.image], path.join(UPDATE ? path.join(HERE, "parity") : out, `${id}.png`));
		await Promise.all([up, my].map((p) => p.context().close()));

		// 二、与已提交的基准比较，覆盖全部设备状态。
		for (const [name, target] of [["home", "/"], ["detail", "/server/dev-0004"]]) {
			const page = await open(browser, size, theme, ours.url, routeOurs("default"), target);
			const shot = await page.screenshot({ animations: "disabled", fullPage: name === "detail" });
			const file = path.join(HERE, "baseline", `${name}-${id}.png`);
			if (UPDATE) fs.writeFileSync(file, shot);
			else if (!fs.existsSync(file)) note(false, `${name} ${id} 没有基准`);
			else {
				const { percent, image } = await compare(page, fs.readFileSync(file), shot);
				report.baseline[`${name}-${id}`] = +percent.toFixed(3);
				note(percent <= MAX_DIFF, `${name} ${id} 与基准相差 ${percent.toFixed(2)}%`);
				if (percent > 0) fs.writeFileSync(path.join(out, `baseline-${name}-${id}.png`), Buffer.from(image, "base64"));
			}
			await page.context().close();
		}
	}));
}
await browser.close();
upstream.close();
ours.close();
fs.writeFileSync(path.join(UPDATE ? path.join(HERE, "parity") : out, "report.json"), `${JSON.stringify(report, null, "\t")}\n`);
for (const [id, rows] of Object.entries(report.parity)) {
	const worst = Math.max(...rows.map((r) => r.diffPercent ?? 0));
	const offset = Math.max(...rows.map((r) => r.offsetPx));
	console.log(`${id}  最大像素差 ${worst}%  最大偏移 ${offset} px`);
}
if (!UPDATE) console.log(`基准比较：${Object.values(report.baseline).filter((v) => v <= MAX_DIFF).length}/${VIEWPORTS.length * 4} 通过`);
for (const text of failures) console.log(`失败  ${text}`);
process.exit(failures.length ? 1 : 0);
