// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import path from "node:path";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";
import { version } from "./package.json";

// Node ≥25 默认启用实验性 webstorage：其全局 localStorage 在无有效存储文件时
// 会遮蔽 jsdom 注入的同名全局（localStorage.clear 变为非函数）。测试 worker
// 进程统一禁用，保证 jsdom 的 storage 生效。
process.env.NODE_OPTIONS = [
	process.env.NODE_OPTIONS,
	"--no-experimental-webstorage",
]
	.filter(Boolean)
	.join(" ");

// 本地开发时接口的地址。生产环境由入口代理统一转发。
const adapter = process.env.ADAPTER_URL ?? "http://127.0.0.1:8080";
const identity = process.env.IDENTITY_URL ?? adapter;

const getVendorChunkName = (moduleId: string) => {
	const normalizedId = moduleId.replace(/\\/g, "/");

	if (!normalizedId.includes("/node_modules/")) {
		return null;
	}

	const packagePath = normalizedId.split("/node_modules/").pop();
	if (!packagePath) {
		return null;
	}

	const packageName = packagePath.split("/")[0];
	return packageName || null;
};

// https://vite.dev/config/
export default defineConfig({
	base: "/",
	define: {
		"import.meta.env.VITE_APP_VERSION": JSON.stringify(version),
	},
	plugins: [react()],
	resolve: {
		alias: {
			"@": path.resolve(__dirname, "./src"),
		},
	},
	server: {
		proxy: {
			"/api/v1/nodes": adapter,
			"/api/v1/alerts": adapter,
			"/api/v1/": identity,
		},
		headers: {
			"Cache-Control": "no-store",
			Pragma: "no-cache",
		},
	},
	test: {
		environment: "jsdom",
		environmentOptions: {
			jsdom: {
				url: "https://localhost/",
			},
		},
		globals: true,
		setupFiles: ["./src/test/setup.ts"],
		css: true,
		include: ["src/test/**/*.{test,spec}.{ts,tsx}"],
		coverage: {
			provider: "v8",
			reporter: ["text", "html", "lcov"],
			reportsDirectory: "./coverage",
			thresholds: {
				statements: 86,
				branches: 74,
				functions: 86,
				lines: 86,
			},
			include: ["src/**/*.{ts,tsx}"],
			exclude: [
				"src/**/*.test.{ts,tsx}",
				"src/**/*.spec.{ts,tsx}",
				"src/test/**",
				"src/types/**",
				"src/main.tsx",
				"src/i18n.ts",
				"src/vite-env.d.ts",
			],
		},
	},
	build: {
		// Target older Safari versions (iOS 15/16) explicitly, since Vite's
		// default "widely-available browsers" target only covers the latest
		// two major Safari releases and would otherwise emit syntax that
		// crashes on older WebKit engines (white screen on load).
		target: ["es2020", "safari15"],
		cssTarget: ["safari15"],
		rolldownOptions: {
			output: {
				entryFileNames: `assets/[name].[hash].js`,
				chunkFileNames: `assets/[name].[hash].js`,
				assetFileNames: `assets/[name].[hash].[ext]`,
				codeSplitting: {
					groups: [
						{
							name: getVendorChunkName,
							test: /[\\/]node_modules[\\/]/,
						},
					],
				},
			},
		},
		chunkSizeWarningLimit: 1500,
	},
});
