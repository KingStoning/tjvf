// 供 terminal.py 调用的浏览器驱动：逐行读取 JSON 命令并执行，每条命令回一行 JSON。
import { createHmac } from "node:crypto";
import { createInterface } from "node:readline";
import { chromium } from "../lib/playwright.mjs";

const { panel, bastion, shots } = JSON.parse(process.argv[2]);
const hosts = [...new Set([panel, bastion].map((url) => new URL(url).hostname))];
const browser = await chromium.launch({
	args: [
		`--host-resolver-rules=${hosts.map((h) => `MAP ${h} 127.0.0.1`).join(",")}`,
		"--no-proxy-server",
	],
});
const context = await browser.newContext({
	viewport: { width: 1280, height: 800 },
	locale: "zh-CN",
	ignoreHTTPSErrors: true,
	permissions: ["clipboard-read", "clipboard-write"],
});
context.setDefaultTimeout(20_000);
const page = await context.newPage();
const tabs = [];

/** 按 RFC 6238 生成一次性验证码。 */
function totp(secret) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
	const bits = [...secret]
		.map((c) => alphabet.indexOf(c).toString(2).padStart(5, "0"))
		.join("");
	const key = Buffer.from(bits.match(/.{8}/g).map((b) => Number.parseInt(b, 2)));
	const counter = Buffer.alloc(8);
	counter.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000)));
	const hash = createHmac("sha1", key).update(counter).digest();
	const at = hash[19] & 15;
	const value = (hash.readUInt32BE(at) & 0x7fffffff) % 1_000_000;
	return String(value).padStart(6, "0");
}

const commands = {
	async login({ user, password }) {
		await page.goto(`${panel}/login`);
		await page.getByLabel("用户名").fill(user);
		await page.getByLabel("密码").fill(password);
		await page.keyboard.press("Enter");
		await page.locator(".server-card-list a, .server-inline-list a").first().waitFor();
	},
	/** 从设备列表的快捷按钮打开终端，返回新窗口的地址。 */
	async open({ name, ticket }) {
		await page.goto(panel);
		await page.getByRole("button", { name: `终端 · ${name}` }).click();
		await page.getByLabel(/工单编号/).fill(ticket);
		const [tab] = await Promise.all([
			context.waitForEvent("page"),
			page.getByRole("button", { name: "打开终端" }).click(),
		]);
		await tab.waitForURL((url) => url.href !== "about:blank");
		tabs.push(tab);
		return { url: tab.url(), opener: await tab.evaluate(() => window.opener === null) };
	},
	/** 再开一个标签页。 */
	async again({ url }) {
		const tab = await context.newPage();
		tabs.push(tab);
		await tab.goto(url);
	},
	async signIn({ tab, user, password, secret }) {
		const p = tabs[tab];
		await p.locator('input[name="username"]').fill(user);
		await p.locator('input[type="password"]').fill(password);
		await p.keyboard.press("Enter");
		const code = p.locator('input[name="code"]');
		await code.waitFor();
		await code.fill(totp(secret));
		await p.keyboard.press("Enter");
	},
	async connect({ tab }) {
		const p = tabs[tab];
		const button = p.getByRole("button", { name: "连接", exact: true }).last();
		await button.waitFor();
		const accounts = await p.locator("nz-select-item, .ant-select-selection-item").allTextContents();
		await button.click();
		await p.frameLocator("iframe").locator(".xterm").first().waitFor();
		await p.waitForTimeout(2500);
		return { accounts: accounts.map((a) => a.trim()) };
	},
	async type({ tab, text }) {
		await tabs[tab].frameLocator("iframe").locator(".xterm").first().click();
		await tabs[tab].keyboard.type(`${text}\n`, { delay: 8 });
		await tabs[tab].waitForTimeout(700);
	},
	/** 经剪贴板粘贴一行并执行。 */
	async paste({ tab, text }) {
		await tabs[tab].bringToFront();
		await tabs[tab].frameLocator("iframe").locator(".xterm").first().click();
		await tabs[tab].evaluate((value) => navigator.clipboard.writeText(value), text);
		await tabs[tab].keyboard.press("Control+Shift+KeyV");
		await tabs[tab].waitForTimeout(400);
		await tabs[tab].keyboard.press("Enter");
		await tabs[tab].waitForTimeout(700);
	},
	async resize({ tab, width, height }) {
		await tabs[tab].setViewportSize({ width, height });
		await tabs[tab].waitForTimeout(1500);
	},
	async shot({ tab, name }) {
		await (tab === undefined ? page : tabs[tab]).screenshot({ path: `${shots}/${name}.png` });
	},
	/** 面板中的会话列表，以及浏览器里残留的内容。 */
	async dialog({ name }) {
		await page.bringToFront();
		await page.goto(panel);
		await page.getByRole("button", { name: `终端 · ${name}` }).click();
		await page.getByText("近期会话").waitFor();
		return { text: await page.getByRole("dialog").innerText() };
	},
	async storage() {
		return { text: await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage })) };
	},
	async close() {
		await browser.close();
	},
};

for await (const line of createInterface({ input: process.stdin })) {
	const { run, ...options } = JSON.parse(line);
	let answer;
	try {
		answer = { ok: true, ...(await commands[run](options)) };
	} catch (error) {
		answer = { ok: false, error: String(error).slice(0, 400) };
		await tabs.at(-1)?.screenshot({ path: `${shots}/failure.png` }).catch(() => {});
	}
	console.log(JSON.stringify(answer));
	if (run === "close") break;
}
