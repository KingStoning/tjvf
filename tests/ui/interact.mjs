// 真实浏览器中的交互检查：登录、筛选、返回恢复、轮询与后台暂停、管理操作、运维入口。
// 用法：先在 web/ 执行 pnpm build && pnpm exec vite preview，再运行 node tests/ui/interact.mjs [地址]
import { createMockApi } from "../fixtures/api.mjs";
import { chromium } from "../lib/playwright.mjs";

let bad = 0;
const ok = (c, m) => {
	if (!c) bad++;
	console.log(c ? "ok  " : "FAIL", m);
};
const browser = await chromium.launch();
async function open(user, opts = {}, ctxOpts = {}) {
	const ctx = await browser.newContext({
		viewport: { width: 1440, height: 900 },
		locale: "zh-CN",
		timezoneId: "Asia/Shanghai",
		...ctxOpts,
	});
	const handle = createMockApi({ signedIn: user, ...opts });
	const page = await ctx.newPage();
	page.setDefaultTimeout(5000);
	const calls = [];
	const state = { fail: false };
	page.on("pageerror", (e) => ok(false, "pageerror " + e.message));
	await page.route("**/api/v1/**", (route) => {
		const r = route.request();
		calls.push(`${r.method()} ${new URL(r.url()).pathname}`);
		if (state.fail) return route.abort();
		const { status, body } = handle(
			r.method(),
			r.url(),
			r.postDataJSON() ?? {},
		);
		return route.fulfill({ status, json: body });
	});
	return { ctx, page, calls, state };
}
const B = process.argv[2] ?? "http://127.0.0.1:4173";
const part0 = async () => {
	// 登录与访客
	const { page, ctx } = await open(null);
	await page.goto(B + "/server/dev-0002");
	await page.waitForURL("**/login");
	await page.getByLabel("用户名").fill("viewer");
	await page.getByLabel("密码").fill("wrong");
	await page.getByRole("button", { name: "登录" }).click();
	ok(
		await page
			.getByRole("alert")
			.textContent()
			.then((t) => t.includes("用户名或密码错误")),
		"登录失败提示",
	);
	ok((await page.getByLabel("密码").inputValue()) === "", "失败后清空密码");
	await page.getByLabel("密码").fill("x");
	await page.keyboard.press("Enter");
	await page.waitForURL("**/server/dev-0002");
	ok(true, "登录后回到原页面");
	ok(
		(await page.getByRole("link", { name: "管理" }).count()) === 0,
		"访客页面没有管理入口",
	);
	await page.goto(B + "/admin");
	await page.getByText("404").waitFor();
	ok(true, "访客访问管理页为 404");
	await ctx.close();
};
const part1 = async () => {
	// 列表、筛选、返回恢复
	const { page, ctx, calls } = await open(
		{ username: "admin", role: "admin" },
		{ count: 100 },
	);
	await page.goto(B);
	await page.locator(".server-card-list a").first().waitFor();
	ok(
		(await page.locator(".server-card-list a").count()) === 100,
		"100 台全部显示",
	);
	await page.getByRole("button", { name: "旧固件" }).click();
	await page.getByLabel("排序方式").selectOption("cpu");
	await page.getByRole("button", { name: "搜索设备", exact: true }).click();
	await page.keyboard.type("终端");
	const n = await page.locator(".server-card-list a").count();
	await page.evaluate(() => window.scrollTo({ top: 700, behavior: "instant" }));
	const name = await page
		.locator(".server-card-list a p")
		.nth(80)
		.textContent();
	await page.locator(".server-card-list a").nth(24).click();
	await page.waitForURL("**/server/**");
	await page.waitForTimeout(300);
	ok((await page.evaluate(() => scrollY)) === 0, "详情从顶部开始");
	await page.getByRole("button", { name: "返回" }).click();
	await page.waitForTimeout(400);
	ok(
		Math.abs((await page.evaluate(() => scrollY)) - 700) < 3,
		"返回恢复滚动 " + (await page.evaluate(() => scrollY)),
	);
	ok(
		(await page.locator(".server-card-list a").count()) === n && n < 100,
		`返回恢复分组与搜索 ${n}`,
	);
	ok(
		(await page.getByLabel("按别名或设备编号搜索").inputValue()) === "终端",
		"搜索框内容恢复",
	);
	ok((await page.getByLabel("排序方式").inputValue()) === "cpu", "排序恢复");
	await page.reload();
	await page.locator(".server-card-list a").first().waitFor();
	ok(
		(await page.getByLabel("排序方式").inputValue()) === "cpu",
		"刷新后记住排序",
	);
	await page.getByRole("button", { name: /按状态筛选/ }).click();
	await page.getByRole("menuitemradio", { name: /待接入/ }).click();
	await page.getByRole("status").waitFor();
	await page.getByRole("button", { name: "列表视图" }).click();
	await page.getByRole("button", { name: /按状态筛选/ }).click();
	await page.getByRole("menuitemradio", { name: /全部状态/ }).click();
	await page.keyboard.press("Control+k");
	await page.keyboard.type("dev-0042");
	await page.keyboard.press("Enter");
	await page.waitForURL("**/server/dev-0042");
	ok(true, "命令面板打开设备");
	// 图表悬停
	await page.waitForTimeout(400);
	const chart = page.locator(".server-charts svg.recharts-surface").nth(3);
	const box = await chart.boundingBox();
	await page.mouse.move(box.x + box.width * 0.4, box.y + 50);
	await page.mouse.move(box.x + box.width * 0.6, box.y + 50);
	await page.waitForTimeout(200);
	ok(
		await page
			.locator(".recharts-tooltip-wrapper")
			.nth(3)
			.innerText()
			.then((t) => t.includes("无数据")),
		"缺口处提示无数据",
	);
	await page.getByRole("button", { name: "查看数据表" }).click();
	await page.getByRole("dialog").waitFor();
	await page.keyboard.press("Escape");
	await page.getByRole("button", { name: "7 天" }).click();
	await page.waitForTimeout(300);
	ok(
		calls.filter((c) => c.endsWith("/history")).length >= 2,
		"切换时间范围重新查询",
	);
	await ctx.close();
};
const part2 = async () => {
	// 轮询、后台暂停、上游失败
	const { page, ctx, calls, state } = await open({
		username: "viewer",
		role: "viewer",
	});
	await page.clock.install();
	await page.goto(B);
	await page.locator(".server-card-list a").first().waitFor();
	const count = () => calls.filter((c) => c === "GET /api/v1/nodes").length;
	const a = count();
	await page.clock.runFor(15_500);
	await page.waitForTimeout(200);
	ok(count() === a + 1, "15 秒刷新一次");
	await page.evaluate(() => {
		Object.defineProperty(document, "visibilityState", {
			value: "hidden",
			configurable: true,
		});
		document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
	});
	const b = count();
	await page.clock.runFor(60_000);
	await page.waitForTimeout(200);
	ok(count() === b, "后台标签页暂停 " + (count() - b));
	await page.evaluate(() => {
		Object.defineProperty(document, "visibilityState", {
			value: "visible",
			configurable: true,
		});
		document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
	});
	await page.waitForTimeout(300);
	ok(count() === b + 1, "切回立即刷新");
	state.fail = true;
	for (let i = 0; i < 3; i++) {
		await page.clock.runFor(8_000);
		await page.waitForTimeout(100);
	}
	ok(
		(await page.getByText("无法连接监控服务").count()) > 0,
		"失败后有提示且保留旧值 " +
			(await page.locator(".server-card-list a").count()),
	);
	ok((await page.getByText(/^正常 · /).count()) > 0, "短时失败保留原状态");
	for (let i = 0; i < 10; i++) {
		await page.clock.runFor(8_000);
		await page.waitForTimeout(80);
	}
	ok(
		(await page.getByText(/^正常 · /).count()) === 0 &&
			(await page.getByText(/^采集异常/).count()) > 30,
		"持续失败标为采集异常",
	);
	await ctx.close();
};
const part3 = async () => {
	// 管理与运维
	const { page, ctx } = await open(
		{ username: "admin", role: "admin" },
		{ count: 6 },
	);
	await page.goto(B + "/admin");
	await page.getByRole("button", { name: /审核通过/ }).click();
	await page.getByLabel("别名").fill("新云主机");
	await page.getByRole("dialog").getByLabel("分组").selectOption("23");
	await page
		.getByRole("dialog")
		.getByRole("button", { name: "审核通过" })
		.click();
	await page.getByRole("dialog").waitFor({ state: "detached" });
	ok(true, "审核提交");
	await page.getByRole("button", { name: /撤销.*003/ }).click();
	await page.getByLabel("原因").fill("报废");
	await page.getByRole("dialog").getByRole("button", { name: "撤销" }).click();
	await page.getByRole("dialog").waitFor({ state: "detached" });
	await page.getByText("已撤销").first().waitFor();
	ok(true, "撤销后显示已撤销");
	await page.getByRole("button", { name: "AI 接入" }).click();
	await page.getByRole("button", { name: "新建密钥" }).click();
	await page.getByLabel(/^名称/).fill("运维助手");
	await page.getByLabel("VPS").check();
	await page.getByRole("button", { name: "生成", exact: true }).click();
	await page.getByText(/Bearer lmk_example/).waitFor();
	await page.getByRole("button", { name: "完成" }).click();
	await page.getByRole("cell", { name: "运维助手", exact: true }).waitFor();
	ok(true, "新建 AI 接入密钥");
	await page.getByRole("button", { name: "维护期" }).click();
	await page.getByRole("button", { name: "新建维护期" }).click();
	await page.getByRole("checkbox").first().check();
	await page.getByLabel("原因").fill("换电源");
	await page.getByRole("button", { name: "开始维护" }).click();
	await page.getByRole("button", { name: "提前结束" }).click();
	await page
		.getByRole("dialog")
		.getByRole("button", { name: "提前结束" })
		.click();
	await page.getByText("已结束").waitFor();
	ok(true, "维护期新建与结束");
	await page.getByRole("button", { name: "审计" }).click();
	await page.getByText("撤销设备").waitFor();
	await page.goto(B + "/server/dev-0001");
	await page.getByRole("button", { name: "运维入口" }).click();
	await page.getByLabel("工单编号").fill("OPS-1");
	await page.getByRole("button", { name: "登记并获取入口" }).click();
	const link = page.getByRole("link", { name: "前往运维系统" });
	await link.waitFor();
	ok(
		(await link.getAttribute("href")).startsWith("https://bastion.") &&
			(await link.getAttribute("rel")).includes("noopener"),
		"运维入口为外部链接",
	);
	await page.goto(B + "/server/dev-0002");
	await page.locator(".server-charts").waitFor();
	ok(
		(await page.getByRole("button", { name: "运维入口" }).count()) === 0,
		"未授权设备不显示运维入口",
	);
	await page.goto(B + "/server/nope");
	await page.getByText("设备不存在").waitFor();
	ok(true, "未知设备 404");
	await page.getByRole("button", { name: "退出" }).click();
	await page.waitForURL("**/login");
	ok(true, "退出回到登录页");
	await ctx.close();
};
await Promise.all(
	[part0(), part1(), part2(), part3()].map((p) =>
		p.catch((e) => ok(false, e.message.slice(0, 300))),
	),
);
await browser.close();
console.log(bad ? `${bad} FAILED` : "ALL OK");
process.exit(bad ? 1 : 0);
