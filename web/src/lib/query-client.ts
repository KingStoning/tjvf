import { MutationCache, QueryCache, QueryClient } from "@tanstack/react-query";
import { ApiError, isUnauthorizedError } from "@/lib/http";

export const SESSION_KEY = ["session"];
const PUBLIC_KEYS = new Set(["session", "site"]);

/** 会话失效、退出或切换账号时清除全部数据，不留下上一个账号的内容。 */
export function endSession(client: QueryClient) {
	client.setQueryData(SESSION_KEY, null);
	client.removeQueries({
		predicate: (query) => !PUBLIC_KEYS.has(String(query.queryKey[0])),
	});
}

export function createQueryClient(): QueryClient {
	const onError = (error: unknown) => {
		if (isUnauthorizedError(error)) endSession(client);
	};
	const client = new QueryClient({
		queryCache: new QueryCache({ onError }),
		mutationCache: new MutationCache({
			// 登录失败同样返回 401，此时还没有会话可结束。
			onError: (error) => client.getQueryData(SESSION_KEY) && onError(error),
		}),
		defaultOptions: {
			queries: {
				// 4xx 重试没有意义；其他失败只补一次，其余交给下一轮刷新。
				retry: (count, error) =>
					count < 1 && !(error instanceof ApiError && error.status < 500),
			},
		},
	});
	return client;
}
