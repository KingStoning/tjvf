import { ArrowTopRightOnSquareIcon } from "@heroicons/react/20/solid";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { useTranslation } from "react-i18next";
import { Field } from "@/components/Field";
import { Button } from "@/components/ui/button";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogTitle,
	DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { fetchOpsAvailable, openOpsSession } from "@/lib/api";
import { errorText } from "@/lib/error-text";
import type { Node } from "@/types/api";

/**
 * 独立运维系统入口。默认隐藏，服务端确认当前账号对该设备有有效授权时才出现。
 * 面板只登记工单并打开门户地址，登录、MFA 与终端都在运维系统内完成。
 */
export function OpsEntry({ node }: { node: Node }) {
	const { t } = useTranslation();
	const [ticket, setTicket] = useState("");
	const { data } = useQuery({
		queryKey: ["ops", node.id],
		queryFn: ({ signal }) => fetchOpsAvailable(node.id, signal),
		staleTime: 30_000,
	});
	const session = useMutation({
		mutationFn: () => openOpsSession(node.id, ticket.trim()),
	});
	if (!data?.available) return null;

	const submit = (event: FormEvent) => {
		event.preventDefault();
		session.mutate();
	};

	return (
		<Dialog
			onOpenChange={() => {
				setTicket("");
				session.reset();
			}}
		>
			<DialogTrigger asChild>
				<Button variant="outline" size="sm" className="rounded-full">
					<ArrowTopRightOnSquareIcon aria-hidden="true" />
					{t("ops.entry")}
				</Button>
			</DialogTrigger>
			<DialogContent>
				<DialogTitle>{t("ops.title", { name: node.name })}</DialogTitle>
				<DialogDescription>{t("ops.description")}</DialogDescription>
				{session.data ? (
					<div className="flex flex-col gap-3">
						<p className="text-sm">
							{t("ops.auditId")}
							<code className="ml-1 rounded bg-muted px-1.5 py-0.5 text-xs">
								{session.data.auditId}
							</code>
						</p>
						<Button asChild>
							<a
								href={session.data.url}
								target="_blank"
								rel="noopener noreferrer"
							>
								{t("ops.open")}
								<ArrowTopRightOnSquareIcon aria-hidden="true" />
							</a>
						</Button>
					</div>
				) : (
					<form onSubmit={submit} className="flex flex-col gap-3">
						<Field label={t("ops.ticket")}>
							<Input
								value={ticket}
								onChange={(e) => setTicket(e.target.value)}
								required
								maxLength={64}
								autoComplete="off"
								placeholder={t("ops.ticketPlaceholder")}
							/>
						</Field>
						{session.isError && (
							<p
								role="alert"
								className="text-sm text-red-600 dark:text-red-500"
							>
								{errorText(session.error, t)}
							</p>
						)}
						<Button type="submit" disabled={session.isPending}>
							{t("ops.submit")}
						</Button>
					</form>
				)}
			</DialogContent>
		</Dialog>
	);
}
