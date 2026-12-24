import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { fetchSession, fetchSite, login, logout } from "@/lib/api";
import { endSession, SESSION_KEY } from "@/lib/query-client";
import type { Site } from "@/types/api";

/** data 为 null 表示未登录。切回页面时重新核验，撤权后立即退出。 */
export function useSession() {
	return useQuery({
		queryKey: SESSION_KEY,
		queryFn: ({ signal }) => fetchSession(signal),
		staleTime: 30_000,
	});
}

export function useSite(): Site | undefined {
	return useQuery({
		queryKey: ["site"],
		queryFn: ({ signal }) => fetchSite(signal),
		staleTime: Number.POSITIVE_INFINITY,
	}).data;
}

export function useLogin() {
	const client = useQueryClient();
	return useMutation({
		mutationFn: (input: { username: string; password: string }) =>
			login(input.username, input.password),
		onSuccess: (session) => {
			endSession(client);
			client.setQueryData(SESSION_KEY, session);
		},
	});
}

export function useLogout() {
	const client = useQueryClient();
	return useMutation({
		mutationFn: logout,
		onSuccess: () => endSession(client),
	});
}
