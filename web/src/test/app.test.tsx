// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { LONG_NAME } from "../../../tests/fixtures/api.mjs";
import { renderApp, VIEWER } from "./app";

const cards = () => [
	...document.querySelectorAll<HTMLElement>(".server-card-list a"),
];
const card = (id: string) =>
	document.querySelector<HTMLElement>(`a[href="/server/${id}"]`);

describe("登录", () => {
	it("未登录转到登录页，登录后回到原地址", async () => {
		const { user, requests } = renderApp("/alerts", { signedIn: null });
		await user.type(await screen.findByLabelText("用户名"), "viewer");
		await user.type(screen.getByLabelText("密码"), "wrong");
		await user.click(screen.getByRole("button", { name: "登录" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"用户名或密码错误",
		);
		await user.type(screen.getByLabelText("密码"), "right{Enter}");
		expect(await screen.findByRole("heading", { name: "告警" })).toBeVisible();
		expect(window.location.pathname).toBe("/alerts");
		// 密码只出现在请求体，不出现在地址中。
		expect(requests.every(({ path }) => !path.includes("right"))).toBe(true);
	});

	it("访客看不到管理入口，直接访问为 404", async () => {
		renderApp("/admin", { signedIn: VIEWER });
		expect(await screen.findByText("404")).toBeVisible();
		expect(screen.queryByRole("link", { name: "管理" })).toBeNull();
	});

	it("退出后清除设备数据", async () => {
		const { user, client } = renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		await user.click(screen.getAllByRole("button", { name: "退出" })[0]);
		expect(await screen.findByLabelText("用户名")).toBeVisible();
		expect(client.getQueryData(["nodes"])).toBeUndefined();
	});
});

describe("首页", () => {
	it("卡片显示设备国旗", async () => {
		renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		expect(card("dev-0001")).toHaveTextContent("🇯🇵"); // dev-0001 在 JP
	});

	it("可按国家筛选设备", async () => {
		const { user } = renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		await user.click(screen.getByRole("button", { name: /^国家/ }));
		// 选日本；dev-0001 在 JP，应保留，其它国家的设备被过滤掉。
		await user.click(
			await screen.findByRole("menuitemradio", { name: /日本/ }),
		);
		await waitFor(() => expect(card("dev-0001")).toBeInTheDocument());
		expect(card("dev-0002")).toBeNull(); // dev-0002 在 US
	});

	it("保存的国家已没有设备时回到全部，列表不会变空", async () => {
		sessionStorage.setItem("countryFilter", "IS");
		renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		expect(screen.getByRole("button", { name: "国家" })).toBeVisible();
	});

	it("可开关世界地图并点击国家分布筛选", async () => {
		const { user } = renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		await user.click(screen.getByRole("button", { name: "地图" }));
		expect(await screen.findByText("设备分布")).toBeVisible();
		const chips = document.querySelector(".server-map-chips") as HTMLElement;
		await user.click(within(chips).getByRole("button", { name: /日本/ }));
		await waitFor(() => expect(card("dev-0001")).toBeInTheDocument());
		expect(card("dev-0002")).toBeNull();
	});
	it("各种状态分别显示，不编造读数", async () => {
		renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		expect(card("dev-0004")).toHaveTextContent("96.40%");
		expect(card("dev-0008")).toHaveTextContent("只读");
		expect(card("dev-0009")).toHaveTextContent("失联 · 3 小时前上报");
		expect(card("dev-0009")).not.toHaveTextContent("CPU");
		expect(card("dev-0011")).toHaveTextContent("未挂载");
		expect(card("dev-0015")).toHaveTextContent("读取失败");
		expect(card("dev-0019")).toHaveTextContent("CPU—内存—磁盘—上行—下行—");
	});

	it("名称按纯文本显示", async () => {
		renderApp("/", { scenario: "names" });
		await waitFor(() => expect(cards()).toHaveLength(24));
		expect(document.querySelector("main img[src='x']")).toBeNull();
		expect(card("dev-0002")).toHaveTextContent('<img src=x onerror="');
		expect(
			within(card("dev-0001") as HTMLElement).getByTitle(LONG_NAME),
		).toBeVisible();
	});

	it("搜索无结果时可以清除条件", async () => {
		const { user } = renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		await user.click(screen.getByRole("button", { name: "搜索设备" }));
		await user.keyboard("不存在的设备");
		expect(await screen.findByText("没有符合条件的设备")).toBeVisible();
		await user.click(screen.getByRole("button", { name: "清除筛选条件" }));
		expect(cards()).toHaveLength(24);
	});

	it("状态、分组、排序与列表视图", async () => {
		const { user } = renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		await user.click(screen.getByRole("button", { name: /^失联设备/ }));
		expect(cards()).toHaveLength(2);
		await user.click(screen.getByRole("button", { name: /^设备总数/ }));
		await user.click(screen.getByRole("button", { name: "VPS" }));
		expect(cards()).toHaveLength(2);
		await user.click(screen.getByRole("button", { name: "全部" }));
		await user.selectOptions(screen.getByLabelText("排序方式"), "disk");
		expect(cards()[0]).toHaveTextContent("采集终端 004");
		await user.click(screen.getByRole("button", { name: "改为升序" }));
		expect(cards()[0]).toHaveTextContent("采集终端 001");
		expect(localStorage.getItem("sortType")).toBe("disk");
		await user.click(screen.getByRole("button", { name: "列表视图" }));
		expect(document.querySelectorAll(".server-inline-list a")).toHaveLength(24);
		await user.click(screen.getByRole("button", { name: /^按状态筛选/ }));
		await user.click(screen.getByRole("menuitemradio", { name: /延迟/ }));
		expect(document.querySelectorAll(".server-inline-list a")).toHaveLength(1);
	});

	it.each([
		["没有可查看的设备", { count: 0 }],
		["暂时无法获取监控数据", { scenario: "down" }],
		["正在等待首次数据", { scenario: "waiting", count: 2 }],
	])("空态：%s", async (text, options) => {
		renderApp("/", options);
		expect(await screen.findByText(text)).toBeVisible();
	});

	it("采集来源异常时说明影响范围", async () => {
		renderApp("/", { scenario: "degraded" });
		expect(await screen.findByText(/受影响：一号采集网关/)).toBeVisible();
	});

	it("刷新失败时保留旧数据并提示", async () => {
		const { user, network } = renderApp("/");
		await waitFor(() => expect(cards()).toHaveLength(24));
		network.down = true;
		await user.click(screen.getByTitle("立即刷新"));
		expect(await screen.findByText(/无法连接监控服务/)).toBeVisible();
		expect(cards()).toHaveLength(24);
	});

	it("需要关注列表与命令面板可以打开设备", async () => {
		const { user } = renderApp("/");
		await user.click(
			await screen.findByRole("button", { name: "3 项需要关注" }),
		);
		expect(await screen.findByRole("dialog")).toHaveTextContent("内存 92.7%");
		await user.keyboard("{Escape}{Control>}k{/Control}dev-0002");
		await user.click(
			await screen.findByRole("option", { name: /采集终端 002/ }),
		);
		expect(window.location.pathname).toBe("/server/dev-0002");
	});

	it("切换语言与主题", async () => {
		const { user } = renderApp("/");
		await user.click(await screen.findByRole("button", { name: "切换主题" }));
		await user.click(screen.getByRole("menuitemradio", { name: "暗色" }));
		expect(document.documentElement).toHaveClass("dark");
		await user.keyboard("{Escape}");
		await user.click(screen.getByRole("button", { name: "切换语言" }));
		await user.click(screen.getByRole("menuitemradio", { name: "English" }));
		expect(document.documentElement.lang).toBe("en-US");
		await user.click(screen.getByRole("menuitemradio", { name: "简体中文" }));
	});
});

describe("设备详情", () => {
	it("显示读数、采样情况与数据表", async () => {
		const { user, requests } = renderApp("/server/dev-0002");
		expect(
			await screen.findByRole("heading", { name: "采集终端 002" }),
		).toBeVisible();
		await user.click(await screen.findByRole("button", { name: "查看数据表" }));
		const dialog = await screen.findByRole("dialog");
		expect(within(dialog).getByText("无数据")).toBeVisible();
		await user.selectOptions(within(dialog).getByLabelText("指标"), "上行");
		expect(within(dialog).getAllByText(/[KM]b\/s$/).length).toBeGreaterThan(20);
		await user.keyboard("{Escape}");
		await user.click(screen.getByRole("button", { name: "24 小时" }));
		await waitFor(() =>
			expect(requests.some(({ path }) => path.includes("range=24h"))).toBe(
				true,
			),
		);
		await user.click(screen.getByRole("button", { name: "告警" }));
		expect(await screen.findByText("已恢复")).toBeVisible();
		await user.click(screen.getByRole("button", { name: "返回" }));
		expect(window.location.pathname).toBe("/");
	});

	it.each([
		["dev-0019", "没有性能曲线"],
		["dev-0017", "收到第一次上报后"],
	])("%s 没有曲线时说明原因", async (id, text) => {
		const { requests } = renderApp(`/server/${id}`);
		expect(await screen.findByText(new RegExp(text))).toBeVisible();
		if (id === "dev-0019")
			expect(requests.some(({ path }) => path.includes("history"))).toBe(false);
	});

	it("详情显示设备地址，手动填写的加标注", async () => {
		renderApp("/server/dev-0001");
		expect(await screen.findByText("203.0.113.1")).toBeVisible();
		expect(screen.getByText("（手动）")).toBeVisible();
	});

	it("详情显示国家/地区（国旗 + 本地化名称）", async () => {
		renderApp("/server/dev-0001"); // dev-0001 落在 JP 段
		expect(await screen.findByText("国家/地区")).toBeVisible();
		expect(screen.getByText(/🇯🇵\s*日本/)).toBeVisible();
	});

	it("不存在或无权访问的设备显示同样的提示", async () => {
		renderApp("/server/other");
		expect(
			await screen.findByText("设备不存在，或当前账号无权查看"),
		).toBeVisible();
	});

	it("运维入口只对已授权设备出现，登记工单后给出外部地址", async () => {
		const { user, requests } = renderApp("/server/dev-0001");
		await user.click(await screen.findByRole("button", { name: "运维入口" }));
		await user.type(screen.getByLabelText("工单编号"), "OPS-7{Enter}");
		const link = await screen.findByRole("link", { name: "前往运维系统" });
		expect(link).toHaveAttribute("rel", "noopener noreferrer");
		const write = requests.find(({ method }) => method === "POST");
		expect(write?.init?.headers).toMatchObject({ "X-CSRF-Token": "mock-csrf" });
	});

	it("未授权设备没有运维入口", async () => {
		const { requests } = renderApp("/server/dev-0002");
		await screen.findByRole("heading", { name: "采集终端 002" });
		await waitFor(() =>
			expect(requests.some(({ path }) => path.includes("/ops/"))).toBe(true),
		);
		expect(screen.queryByRole("button", { name: "运维入口" })).toBeNull();
	});
});

it("告警按分组和级别筛选", async () => {
	const { user } = renderApp("/alerts");
	await waitFor(() => expect(screen.getAllByRole("listitem")).toHaveLength(4));
	await user.click(screen.getByRole("button", { name: "旧固件" }));
	expect(screen.getAllByRole("listitem").length).toBeLessThan(4);
	await user.selectOptions(screen.getByLabelText("按严重程度筛选"), "warning");
	expect(await screen.findByText("没有告警")).toBeVisible();
});

describe("管理", () => {
	it("审核、调整分组与撤销", async () => {
		const { user } = renderApp("/admin", { count: 3 });
		await user.click(await screen.findByRole("button", { name: /^审核通过/ }));
		let dialog = within(await screen.findByRole("dialog"));
		await user.clear(dialog.getByLabelText("别名"));
		await user.type(dialog.getByLabelText("别名"), "新主机");
		await user.selectOptions(dialog.getByLabelText("分组"), "VPS");
		await user.click(dialog.getByRole("button", { name: "审核通过" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		await user.click(screen.getByRole("button", { name: /编辑.*001/ }));
		dialog = within(await screen.findByRole("dialog"));
		await user.clear(dialog.getByLabelText("别名"));
		await user.type(dialog.getByLabelText("别名"), "一号终端");
		await user.selectOptions(dialog.getByLabelText("分组"), "VPS");
		await user.click(dialog.getByRole("button", { name: "保存" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		await user.click(screen.getByRole("button", { name: /撤销.*002/ }));
		dialog = within(await screen.findByRole("dialog"));
		await user.type(dialog.getByLabelText("原因"), "报废");
		await user.click(dialog.getByRole("button", { name: "撤销" }));
		expect(await screen.findByText("已撤销")).toBeVisible();
		expect(screen.getAllByText("一号终端")[0]).toBeVisible();

		await user.click(screen.getByRole("button", { name: "审计" }));
		expect(await screen.findByText("撤销设备")).toBeVisible();
	});

	it("编辑时可填写或清除设备地址", async () => {
		const { user, requests } = renderApp("/admin", { count: 3 });
		// 管理列表显示地址（采集器的实时地址来自 /nodes）。
		expect(await screen.findByText("203.0.113.2")).toBeVisible();
		await user.click(await screen.findByRole("button", { name: /编辑.*001/ }));
		const dialog = within(await screen.findByRole("dialog"));
		const ip = dialog.getByLabelText(/^地址/);
		expect(ip).toHaveValue("203.0.113.1"); // 手动地址已回填
		await user.clear(ip);
		await user.type(ip, "203.0.113.50");
		await user.click(dialog.getByRole("button", { name: "保存" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		const sent = requests.find(({ path }) => path.endsWith("/group"));
		expect(JSON.parse(String(sent?.init?.body)).ip).toBe("203.0.113.50");
	});

	it("新建与撤销 AI 接入密钥，密钥只显示一次", async () => {
		const { user, requests } = renderApp("/admin", { count: 3 });
		await user.click(await screen.findByRole("button", { name: "AI 接入" }));
		await user.click(await screen.findByRole("button", { name: "新建密钥" }));
		let dialog = within(await screen.findByRole("dialog"));
		const create = dialog.getByRole("button", { name: "生成" });
		await user.type(dialog.getByLabelText(/^名称/), "运维助手");
		expect(create).toBeDisabled();
		await user.click(dialog.getByLabelText("VPS"));
		await user.click(dialog.getByLabelText(/^整理/));
		// 新增的权限须主动勾选。
		for (const name of [/^诊断/, /^申请升级/, /^审计/]) {
			expect(dialog.getByLabelText(name)).not.toBeChecked();
		}
		await user.click(create);
		expect(await screen.findByText(/Bearer lmk_example/)).toBeVisible();
		const sent = requests.find((r) => r.path.endsWith("/assist/keys"));
		expect(JSON.parse(String(sent?.init?.body))).toEqual({
			name: "运维助手",
			scopes: ["read", "install"],
			groupIds: ["23"],
			days: 30,
		});
		await user.click(screen.getByRole("button", { name: "复制" }));
		expect(await navigator.clipboard.readText()).toContain("lmk_example");
		await user.click(screen.getByRole("button", { name: "完成" }));
		expect(screen.queryByText(/lmk_example/)).toBeNull();

		await user.click(screen.getByRole("button", { name: /撤销.*运维助手/ }));
		dialog = within(await screen.findByRole("dialog"));
		await user.click(dialog.getByRole("button", { name: "撤销" }));
		expect(await screen.findByText("已撤销")).toBeVisible();
		await user.click(screen.getByRole("button", { name: "审计" }));
		expect(await screen.findByText("撤销 AI 密钥")).toBeVisible();
	});

	it("生成主机与旧固件的安装命令", async () => {
		const { user } = renderApp("/admin", { count: 3 });
		await user.click(await screen.findByRole("button", { name: "AI 接入" }));
		const open = async () => {
			await user.click(
				await screen.findByRole("button", { name: "生成安装命令" }),
			);
			return within(await screen.findByRole("dialog"));
		};
		let dialog = await open();
		await user.selectOptions(dialog.getByLabelText("分组"), "VPS");
		await user.type(dialog.getByLabelText(/^设备名称/), "香港 {n}");
		await user.clear(dialog.getByLabelText("可安装台数"));
		await user.type(dialog.getByLabelText("可安装台数"), "3");
		await user.click(dialog.getByRole("button", { name: "生成" }));
		expect(await screen.findByText(/LITEMON_CODE=lmi_example/)).toBeVisible();
		await user.click(screen.getByRole("button", { name: "完成" }));
		expect(await screen.findByText("0 / 3")).toBeVisible();

		dialog = await open();
		await user.selectOptions(dialog.getByLabelText("类型"), "collector");
		expect(dialog.queryByLabelText("可安装台数")).toBeNull();
		await user.selectOptions(dialog.getByLabelText("分组"), "旧固件");
		await user.selectOptions(dialog.getByLabelText(/^架构/), "armv5te-soft");
		await user.click(dialog.getByRole("button", { name: "生成" }));
		expect(await screen.findByText(/--arch armv5te-soft/)).toBeVisible();
		await user.click(screen.getByRole("button", { name: "完成" }));

		await user.click(
			screen.getByRole("button", { name: /撤销.*VPS的安装命令/ }),
		);
		dialog = within(await screen.findByRole("dialog"));
		await user.click(dialog.getByRole("button", { name: "撤销" }));
		expect(await screen.findByText("已撤销")).toBeVisible();
	});

	it("旧设备网关不能使用时说明原因，只提供主机安装", async () => {
		const { user } = renderApp("/admin", { scenario: "gateway-issue" });
		await user.click(await screen.findByRole("button", { name: "AI 接入" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			/旧固件暂时不能一键安装.*LOCAL_GATEWAY_PUBLIC=yes/,
		);
		await user.click(screen.getByRole("button", { name: "生成安装命令" }));
		const dialog = within(await screen.findByRole("dialog"));
		expect(
			within(dialog.getByLabelText("类型")).getAllByRole("option"),
		).toHaveLength(1);
	});

	it("新建与提前结束维护期", async () => {
		const { user } = renderApp("/admin", { count: 3 });
		await user.click(await screen.findByRole("button", { name: "维护期" }));
		await user.click(await screen.findByRole("button", { name: "新建维护期" }));
		const dialog = within(await screen.findByRole("dialog"));
		const start = dialog.getByRole("button", { name: "开始维护" });
		expect(start).toBeDisabled();
		await user.click(dialog.getAllByRole("checkbox")[0]);
		await user.click(dialog.getAllByRole("checkbox")[1]);
		await user.click(dialog.getAllByRole("checkbox")[1]);
		await user.selectOptions(dialog.getByLabelText("时长"), "1 天");
		await user.type(dialog.getByLabelText("原因"), "换电源");
		await user.click(start);
		await user.click(await screen.findByRole("button", { name: "提前结束" }));
		await user.click(
			within(await screen.findByRole("dialog")).getByRole("button", {
				name: "提前结束",
			}),
		);
		expect(await screen.findByText("已结束")).toBeVisible();
	});
});

describe("终端与版本", () => {
	const row = (name: string) =>
		screen.getAllByText(name)[0].closest("tr") as HTMLElement;

	it("升级面板后，没有登记的旧设备显示未知与需首次迁移", async () => {
		const { user } = renderApp("/admin");
		await user.click(await screen.findByRole("button", { name: "终端" }));
		expect(await screen.findByText(/终端功能未开启/)).toBeVisible();
		expect(row("采集终端 001")).toHaveTextContent("可用");
		expect(row("采集终端 002")).toHaveTextContent("待核验");
		expect(row("采集终端 003")).toHaveTextContent("待绑定");
		expect(row("采集终端 004")).toHaveTextContent("未提供终端服务");
		expect(row("采集终端 006")).toHaveTextContent("还没有登记");
		expect(row("采集终端 019")).toHaveTextContent("仅监控");
		await user.click(screen.getByRole("button", { name: "版本" }));
		expect(row("采集终端 002")).toHaveTextContent("旧机采集器 · 版本未知");
		expect(row("采集终端 002")).toHaveTextContent("需首次迁移");
		expect(row("云主机 010")).toHaveTextContent("Zabbix Agent · 7.0.33");
		await user.click(screen.getByText(/台设备需要首次迁移，查看步骤/));
		expect(screen.getByText(/不需要删除或重新注册/)).toBeVisible();
		expect(screen.getByRole("link", { name: "导出设备清单" })).toHaveAttribute(
			"href",
			"/api/v1/operations/readiness/report",
		);
		expect(row("采集终端 019")).toHaveTextContent("不适用");
	});

	it("终端未开启时，管理员仍能看到缺少什么", async () => {
		const { user } = renderApp("/server/dev-0002");
		await user.click(await screen.findByRole("button", { name: "终端" }));
		const dialog = await screen.findByRole("dialog");
		expect(await within(dialog).findByText("未开启")).toBeVisible();
		expect(dialog).toHaveTextContent("还没有确认资产就是这台设备");
		expect(
			within(dialog).queryByRole("button", { name: /打开终端/ }),
		).toBeNull();
	});

	it("已绑定的设备从列表打开终端，并能主动结束", async () => {
		const tab = { opener: {}, location: { replace: vi.fn() }, close: vi.fn() };
		const open = vi.spyOn(window, "open").mockReturnValue(tab as never);
		const { user, requests } = renderApp("/", { scenario: "operations" });
		const quick = await screen.findByRole("button", {
			name: "终端 · 采集终端 001",
		});
		// 只有条件齐全的设备才有快捷入口，且按钮不嵌套在卡片链接中。
		expect(screen.getAllByRole("button", { name: /^终端 · / })).toHaveLength(1);
		expect(quick.closest("a")).toBeNull();
		await user.click(quick);
		await user.type(await screen.findByLabelText(/工单编号/), "OPS-1");
		await user.click(screen.getByRole("button", { name: "打开终端" }));
		await waitFor(() =>
			expect(tab.location.replace).toHaveBeenCalledWith(
				"https://bastion.example.com/luna/connect?login_to=asset-1",
			),
		);
		expect(open).toHaveBeenCalledWith("about:blank", "_blank");
		expect(tab.opener).toBeNull();
		expect(await screen.findByText("已连接 1 个")).toBeVisible();
		await user.click(screen.getByRole("button", { name: "结束" }));
		expect(await screen.findByText("在面板上结束")).toBeVisible();
		expect(
			requests.some(
				({ method, path }) => method === "POST" && /end$/.test(path),
			),
		).toBe(true);
		// 浏览器中不留下任何终端相关的内容。
		expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toMatch(
			/bastion|asset|OPS-1/,
		);
		open.mockRestore();
	});

	it("打开失败时关闭预开的窗口并说明原因", async () => {
		const tab = { opener: {}, location: { replace: vi.fn() }, close: vi.fn() };
		const open = vi.spyOn(window, "open").mockReturnValue(tab as never);
		const { user, network } = renderApp("/server/dev-0001", {
			scenario: "operations",
		});
		await user.click(await screen.findByRole("button", { name: "终端" }));
		const submit = await screen.findByRole("button", { name: "打开终端" });
		network.down = true;
		await user.click(submit);
		expect(await screen.findByText(/无法连接监控服务/)).toBeVisible();
		expect(tab.close).toHaveBeenCalled();
		expect(tab.location.replace).not.toHaveBeenCalled();
		open.mockRestore();
	});

	it("登记、绑定与核验", async () => {
		const { user } = renderApp("/admin", { scenario: "operations" });
		await user.click(await screen.findByRole("button", { name: "终端" }));
		await user.click(
			await screen.findByRole("button", { name: "登记采集终端 006" }),
		);
		await user.selectOptions(
			screen.getByLabelText("设备的终端服务"),
			"dropbear",
		);
		await user.selectOptions(
			await screen.findByLabelText(/^堡垒机资产/),
			await screen.findByRole("option", { name: "asset-9（Linux）" }),
		);
		await user.click(screen.getByRole("button", { name: "保存" }));
		await waitFor(() =>
			expect(row("采集终端 006")).toHaveTextContent("待核验"),
		);
		await user.click(screen.getByRole("button", { name: "核验采集终端 006" }));
		expect(
			await screen.findByText("cat /proc/sys/kernel/random/boot_id"),
		).toBeVisible();
		const output = screen.getByLabelText("把输出粘贴到这里");
		await user.type(output, "ffff");
		await user.click(screen.getByRole("button", { name: "核验" }));
		expect(await screen.findByText(/开机标识不一致/)).toBeVisible();
		await user.clear(output);
		await user.type(output, "0123");
		await user.click(screen.getByRole("button", { name: "核验" }));
		await waitFor(() =>
			expect(row("采集终端 006")).toHaveTextContent("已比对开机标识"),
		);
	});

	it("先逐台预检再申请，申请人不能审批自己的申请", async () => {
		const { user, requests } = renderApp("/admin", { scenario: "operations" });
		await user.click(await screen.findByRole("button", { name: "版本" }));
		expect(
			await screen.findByText("ARMv5TE 软浮点，2.6.39"),
		).toBeInTheDocument();
		expect(screen.getByText("安装包签名没有核验")).toBeInTheDocument();
		// 不满足条件的设备也可以选择，结果会逐台说明原因；没有本地程序的不能选择。
		expect(screen.getByLabelText("选择 采集终端 019")).toBeDisabled();
		// 全选只包括筛选后列出的、条件齐全的设备。
		const filter = screen.getByRole("searchbox", { name: /筛选/ });
		await user.type(filter, "采集终端 00");
		const all = screen.getByLabelText("选择列出的全部可升级设备");
		await user.click(all);
		expect(
			screen.getByRole("button", { name: "申请升级（6 台）" }),
		).toBeEnabled();
		await user.click(all);
		await user.clear(filter);
		for (const name of ["采集终端 001", "采集终端 002", "采集终端 007"]) {
			await user.click(screen.getByLabelText(`选择 ${name}`));
		}
		await user.click(screen.getByLabelText("选择 云主机 010"));
		await user.click(screen.getByRole("button", { name: "申请升级（4 台）" }));
		const dialog = await screen.findByRole("dialog");
		const inside = within(dialog);
		await user.selectOptions(
			inside.getByLabelText("目标版本"),
			"collector-1.2.0-armv5te-soft",
		);
		await user.click(inside.getByRole("button", { name: "逐台预检" }));
		expect(await inside.findByText(/共 4 台，其中 2 台可以升级/)).toBeVisible();
		expect(inside.getByText("待审批 2")).toBeVisible();
		expect(inside.getByText("阻塞 1")).toBeVisible();
		expect(inside.getByText("需首次迁移 1")).toBeVisible();
		expect(inside.getByText("磁盘已满或接近写满")).toBeVisible();
		expect(
			requests.some(({ path }) => path.endsWith("/operations/upgrades")),
		).toBe(false);

		// 改动任何一项后必须重新预检。
		await user.selectOptions(inside.getByLabelText(/^每批数量/), "10");
		expect(inside.queryByText(/共 4 台/)).toBeNull();
		await user.click(inside.getByRole("button", { name: "逐台预检" }));
		await user.type(await inside.findByLabelText("原因"), "修复上报问题");
		await user.click(
			inside.getByRole("button", { name: "提交申请（2 台可升级）" }),
		);
		const task = within(await screen.findByRole("dialog"));
		expect(await task.findByText("原因：修复上报问题")).toBeVisible();
		expect(await task.findByText(/申请人不能审批自己的申请/)).toBeVisible();
		expect(task.queryByRole("button", { name: /^批准/ })).toBeNull();
		await user.click(task.getByRole("button", { name: "取消任务" }));
		expect(await task.findByText("已取消 2")).toBeVisible();
	});

	it("分批审批，暂停与恢复须填写原因", async () => {
		const { user, requests } = renderApp("/admin", { scenario: "operations" });
		await user.click(await screen.findByRole("button", { name: "版本" }));
		await user.click(
			(await screen.findAllByRole("button", { name: /^查看/ }))[0],
		);
		const task = within(await screen.findByRole("dialog"));
		expect(await task.findByText(/由 AI:升级助手 申请/)).toBeVisible();
		await user.click(await task.findByRole("button", { name: "批准第 1 批" }));
		expect(
			await task.findByRole("button", { name: "批准第 2 批" }),
		).toBeVisible();
		expect(
			requests.find(({ path }) => path.endsWith("/approve"))?.init?.body,
		).toBe(JSON.stringify({ digest: "digest-t-demo-2", wave: 1 }));
		const pause = task.getByRole("button", { name: "暂停" });
		expect(pause).toBeDisabled();
		await user.type(task.getByLabelText("原因"), "先观察");
		await user.click(pause);
		expect(
			await task.findByText(/已由admin暂停：先观察。后续批次不会执行/),
		).toBeVisible();
		await user.type(task.getByLabelText("原因"), "正常");
		await user.click(task.getByRole("button", { name: "恢复" }));
		await waitFor(() => expect(task.queryByText(/先观察/)).toBeNull());
	});

	it("结果覆盖全部 10 台设备，受理不当作成功", async () => {
		const { user } = renderApp("/admin", { scenario: "operations" });
		await user.click(await screen.findByRole("button", { name: "版本" }));
		await user.click(
			(await screen.findAllByRole("button", { name: /^查看/ }))[1],
		);
		const task = within(await screen.findByRole("dialog"));
		for (const text of [
			"成功 4",
			"需首次迁移 2",
			"阻塞 2",
			"失败 1",
			"待核验 1",
		]) {
			expect(await task.findByText(text)).toBeVisible();
		}
		expect(task.getAllByRole("listitem")).toHaveLength(10);
		const failed = task.getByText("安装程序返回错误").closest("li");
		expect(failed).toHaveTextContent("升级前 1.1.0 · 目标 1.2.0 · 实际 1.1.0");
		await user.selectOptions(task.getByLabelText("按状态筛选"), "blocked");
		await waitFor(() => expect(task.getAllByRole("listitem")).toHaveLength(2));
		// 筛选后数量仍覆盖全部设备。
		expect(task.getByText("成功 4")).toBeVisible();
		expect(task.getByRole("link", { name: "导出报告" })).toHaveAttribute(
			"href",
			"/api/v1/operations/tasks/t-demo-1/report?status=blocked",
		);
		await user.click(task.getByRole("button", { name: "取消任务" }));
		expect(await task.findByText(/平台不支持中途取消/)).toBeVisible();
	});

	it("运维服务停止时只影响这两页", async () => {
		const { user } = renderApp("/admin", { scenario: "operations-down" });
		await user.click(await screen.findByRole("button", { name: "终端" }));
		expect(await screen.findByText(/监控不受影响/)).toBeVisible();
		await user.click(screen.getByRole("button", { name: "设备" }));
		expect((await screen.findAllByText("采集终端 001"))[0]).toBeVisible();
	});

	it("访客不请求设备能力", async () => {
		const { requests } = renderApp("/server/dev-0001", { signedIn: VIEWER });
		expect(await screen.findByText("旧机采集器 · 1.2.0")).toBeVisible();
		expect(screen.queryByRole("button", { name: "终端" })).toBeNull();
		expect(requests.some(({ path }) => path.includes("operations"))).toBe(
			false,
		);
	});
});
