import { useQuery } from "@tanstack/react-query";
import { useSession } from "@/hooks/use-session";
import { fetchOperations, fetchTerminal } from "@/lib/api";

/** 设备能力只对管理员提供。运维服务停止时返回错误，不影响监控页面。 */
export function useOperations() {
	const { data: session } = useSession();
	return useQuery({
		queryKey: ["operations"],
		queryFn: ({ signal }) => fetchOperations(signal),
		enabled: session?.user.role === "admin",
		refetchInterval: 30_000,
		refetchIntervalInBackground: false,
	});
}

export function useTerminal(nodeId: string) {
	return useQuery({
		queryKey: ["operations", "terminal", nodeId],
		queryFn: ({ signal }) => fetchTerminal(nodeId, signal),
		// 会话状态以堡垒机为准，窗口打开期间较快刷新。
		refetchInterval: 5_000,
		refetchIntervalInBackground: false,
	});
}
