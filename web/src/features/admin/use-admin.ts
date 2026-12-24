import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
	fetchAdminDevices,
	fetchAssist,
	fetchAudit,
	fetchMaintenance,
} from "@/lib/api";

const refresh = {
	refetchInterval: 30_000,
	refetchIntervalInBackground: false,
} as const;

export const useAdminDevices = () =>
	useQuery({
		queryKey: ["admin", "devices"],
		queryFn: ({ signal }) => fetchAdminDevices(signal),
		...refresh,
	});

export const useMaintenance = () =>
	useQuery({
		queryKey: ["admin", "maintenance"],
		queryFn: ({ signal }) => fetchMaintenance(signal),
		...refresh,
	});

export const useAssist = () =>
	useQuery({
		queryKey: ["admin", "assist"],
		queryFn: ({ signal }) => fetchAssist(signal),
		...refresh,
	});

export const useAudit = () =>
	useQuery({
		queryKey: ["admin", "audit"],
		queryFn: ({ signal }) => fetchAudit(signal),
		...refresh,
	});

/** 管理操作：成功后刷新管理数据与设备列表。失败原因由调用处显示。 */
export function useAdminAction<Input, Output>(
	action: (input: Input) => Promise<Output>,
) {
	const client = useQueryClient();
	const { t } = useTranslation();
	return useMutation({
		mutationFn: action,
		onSuccess: () => {
			toast.success(t("admin.saved"));
			void client.invalidateQueries({ queryKey: ["admin"] });
			void client.invalidateQueries({ queryKey: ["nodes"] });
			void client.invalidateQueries({ queryKey: ["operations"] });
		},
	});
}
