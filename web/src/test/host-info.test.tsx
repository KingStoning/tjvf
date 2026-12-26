import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { byteCeil } from "@/features/server-detail/TrafficCard";
import { ADMIN, renderApp } from "./app";

/** 夹具中 dev-0010 使用官方 Agent，dev-0002 是旧采集器。 */
const AGENT = "/server/dev-0010";
const OLD = "/server/dev-0002";

describe("系统信息与补充指标", () => {
	it("显示规格、负载、连接、温度与本月流量", async () => {
		renderApp(AGENT, { signedIn: ADMIN });
		const info = await screen.findByRole("region", { name: "系统信息" });
		for (const text of [
			"4 核",
			"8.00 GiB",
			"80.0 GiB",
			"0.42 / 0.36 / 0.31",
			"3.50%",
			"143",
			"TCP 1,286 · UDP 12",
			"52.4°C",
		])
			expect(within(info).getByText(text)).toBeVisible();
		expect(within(info).getByText(/^↑ .*GiB · ↓ .*GiB$/)).toBeVisible();
		const more = await screen.findByRole("region", { name: "更多性能曲线" });
		await waitFor(() =>
			expect(within(more).getByText("更多指标的采样")).toBeVisible(),
		);
		for (const name of ["负载", "连接数", "进程数", "交换分区", "温度"])
			expect(within(more).getAllByText(name)[0]).toBeVisible();
	});

	it("旧采集器没有的项目不显示，也不查询", async () => {
		const { requests } = renderApp(OLD);
		const info = await screen.findByRole("region", { name: "系统信息" });
		expect(within(info).queryByText("CPU 核数")).toBeNull();
		expect(within(info).getByText("本月流量")).toBeVisible();
		await screen.findByRole("button", { name: "查看数据表" });
		expect(screen.queryByRole("region", { name: "更多性能曲线" })).toBeNull();
		expect(requests.some(({ path }) => path.includes("load1"))).toBe(false);
	});

	it("30 天曲线说明是每小时平均值", async () => {
		const { user, requests } = renderApp(OLD);
		await user.click(await screen.findByRole("button", { name: "30 天" }));
		expect(screen.getByText(/每小时的平均值/)).toBeVisible();
		await waitFor(() =>
			expect(requests.some(({ path }) => path.includes("range=30d"))).toBe(
				true,
			),
		);
	});

	it("流量可以逐日核对，没有数据的日期不显示为零", async () => {
		const { user } = renderApp(OLD);
		await user.click(await screen.findByRole("button", { name: "每日流量表" }));
		const dialog = await screen.findByRole("dialog");
		const rows = within(dialog).getAllByRole("row");
		expect(rows).toHaveLength(31);
		expect(rows[30]).toHaveTextContent(/——$/);
		expect(rows[1]).toHaveTextContent(/GiB.*GiB/);
		expect(dialog).toHaveTextContent("Asia/Shanghai");
	});
});

describe("首页显示本月流量", () => {
	it("默认显示速率，打开后替换同一位置并记住选择", async () => {
		const { user, unmount } = renderApp("/");
		const toggle = await screen.findByRole("button", { name: "显示本月流量" });
		expect(toggle).toHaveAttribute("aria-pressed", "false");
		expect(screen.queryByText("本月上行")).toBeNull();
		await user.click(toggle);
		expect(screen.getAllByText("本月上行").length).toBeGreaterThan(10);
		expect(screen.getAllByText(/GiB$/).length).toBeGreaterThan(10);
		unmount();
		renderApp("/");
		expect((await screen.findAllByText("本月下行")).length).toBeGreaterThan(10);
	});
});

it("流量纵轴取整齐的二进制上限", () => {
	const MIB = 1024 ** 2;
	expect(byteCeil(0)).toBe(MIB);
	expect(byteCeil(3 * MIB)).toBe(4 * MIB);
	expect(byteCeil(1000 * MIB)).toBe(1000 * MIB);
	expect(byteCeil(1001 * MIB)).toBe(1024 * MIB);
	expect(byteCeil(130 * 1024 * MIB)).toBe(200 * 1024 * MIB);
});
