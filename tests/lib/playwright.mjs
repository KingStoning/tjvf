// 使用全局安装或 tests/ 下安装的 Playwright，不进入前端依赖。
import { execSync } from "node:child_process";
import { createRequire } from "node:module";

function load() {
	try {
		return createRequire(import.meta.url)("playwright");
	} catch {
		const root = execSync("npm root -g", { encoding: "utf8" }).trim();
		return createRequire(`${root}/`)("playwright");
	}
}

export const { chromium } = load();
