import { QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { vi } from "vitest";
import App from "@/App";
import { ThemeProvider } from "@/components/ThemeProvider";
import { CommandProvider } from "@/context/command-provider";
import { createQueryClient } from "@/lib/query-client";
import { createMockApi } from "../../../tests/fixtures/api.mjs";

export const ADMIN = { username: "admin", role: "admin" } as const;
export const VIEWER = { username: "viewer", role: "viewer" } as const;

type Options = NonNullable<Parameters<typeof createMockApi>[0]>;

/** 用模拟接口运行完整应用。requests 记录全部请求，network.down 模拟断网。 */
export function renderApp(path: string, options: Options = {}) {
	window.history.replaceState(null, "", path);
	const handle = createMockApi({ signedIn: ADMIN, count: 24, ...options });
	const requests: { method: string; path: string; init?: RequestInit }[] = [];
	const network = { down: false };
	vi.stubGlobal(
		"fetch",
		vi.fn(async (url: string, init?: RequestInit) => {
			const method = init?.method ?? "GET";
			requests.push({ method, path: url, init });
			if (network.down) throw new TypeError("Failed to fetch");
			const { status, body } = handle(
				method,
				url,
				init?.body ? JSON.parse(String(init.body)) : {},
			);
			return new Response(JSON.stringify(body), { status });
		}),
	);
	const client = createQueryClient();
	client.setDefaultOptions({ queries: { retry: false } });
	const view = render(
		<ThemeProvider>
			<QueryClientProvider client={client}>
				<CommandProvider>
					<App />
				</CommandProvider>
			</QueryClientProvider>
		</ThemeProvider>,
	);
	return { ...view, client, requests, network, user: userEvent.setup() };
}
