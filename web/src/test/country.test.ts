import { describe, expect, it } from "vitest";
import { countryFlag, countryName } from "@/lib/country";

describe("country", () => {
	it("代码转国旗", () => {
		expect(countryFlag("JP")).toBe("🇯🇵");
		expect(countryFlag("us")).toBe("🇺🇸");
		expect(countryFlag("DE")).toBe("🇩🇪");
	});
	it("非法代码返回空", () => {
		for (const bad of ["", null, undefined, "X", "USA", "1A", "测"]) {
			expect(countryFlag(bad)).toBe("");
			expect(countryName(bad, "zh-CN")).toBe("");
		}
	});
	it("本地化国家名", () => {
		expect(countryName("JP", "zh-CN")).toContain("日本");
		expect(countryName("US", "en-US")).toBe("United States");
	});
});
