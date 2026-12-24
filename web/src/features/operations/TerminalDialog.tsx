import { ArrowTopRightOnSquareIcon } from "@heroicons/react/20/solid";
import { type FormEvent, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Field } from "@/components/Field";
import { Button } from "@/components/ui/button";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useAdminAction } from "@/features/admin/use-admin";
import { useTerminal } from "@/hooks/use-operations";
import { endTerminal, openTerminal } from "@/lib/api";
import { errorText } from "@/lib/error-text";
import { formatTime } from "@/lib/format";
import type {
	TerminalCheck,
	TerminalDetail,
	TerminalSession,
} from "@/types/operations";
import { StateBadge, TERMINAL_TONE, type Tone } from "./parts";

const PERMISSION: TerminalCheck[] = [
	"grant",
	"user",
	"mfa",
	"permission",
	"account",
];

/** 分开说明面板入口、设备服务、账号权限与会话四件事。 */
export function TerminalDialog({
	nodeId,
	name,
	onClose,
}: {
	nodeId: string;
	name: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const { data, error } = useTerminal(nodeId);
	return (
		<Dialog open onOpenChange={(open) => !open && onClose()}>
			<DialogContent className="max-h-[90vh] overflow-y-auto">
				<DialogTitle>{t("operations.terminal.of", { name })}</DialogTitle>
				<DialogDescription>
					{t("operations.terminal.description")}
				</DialogDescription>
				{data ? (
					<>
						<Facts data={data} />
						<OpenForm nodeId={nodeId} data={data} />
						<Sessions sessions={data.sessions} />
					</>
				) : (
					<p role={error ? "alert" : "status"} className="py-6 text-sm">
						{error ? errorText(error, t) : t("loading")}
					</p>
				)}
			</DialogContent>
		</Dialog>
	);
}

function Facts({ data }: { data: TerminalDetail }) {
	const { t } = useTranslation();
	const { device, features, checks } = data;
	const failing = new Set(
		checks.filter((c) => c.ok === false).map((c) => c.code),
	);
	const denied = PERMISSION.find((code) => failing.has(code));
	const unknown = checks.some(
		(c) => PERMISSION.includes(c.code) && c.ok === null,
	);
	const live = data.sessions.filter((s) => s.state === "connected");
	const permission: [Tone, string] = denied
		? ["warn", "missing"]
		: unknown
			? ["plain", "unknown"]
			: ["good", "granted"];
	return (
		<dl className="flex flex-col gap-3 text-sm">
			<Fact label={t("operations.terminal.facts.entry")}>
				<StateBadge tone={features.terminal.status === "ok" ? "good" : "plain"}>
					{t(`operations.feature.statuses.${features.terminal.status}`)}
				</StateBadge>
				{features.terminal.message && <Hint>{features.terminal.message}</Hint>}
			</Fact>
			<Fact label={t("operations.terminal.facts.service")}>
				<StateBadge tone={TERMINAL_TONE[device.terminal.state]}>
					{t(`operations.terminal.states.${device.terminal.state}`)}
				</StateBadge>
				<Hint>
					{device.terminal.asset?.issue
						? t(`operations.terminal.issues.${device.terminal.asset.issue}`)
						: t(`operations.terminal.stateHints.${device.terminal.state}`)}
				</Hint>
			</Fact>
			<Fact label={t("operations.terminal.facts.permission")}>
				<StateBadge tone={permission[0]}>
					{t(`operations.terminal.permission.${permission[1]}`)}
				</StateBadge>
				{PERMISSION.filter((code) => failing.has(code)).map((code) => (
					<Hint key={code}>{t(`operations.terminal.checks.${code}`)}</Hint>
				))}
			</Fact>
			<Fact label={t("operations.terminal.facts.session")}>
				<StateBadge tone={live.length > 0 ? "good" : "plain"}>
					{live.length > 0
						? t("operations.terminal.live", { count: live.length })
						: t("operations.terminal.idle")}
				</StateBadge>
			</Fact>
		</dl>
	);
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
	return (
		<div className="grid grid-cols-[5.5rem_1fr] items-start gap-2">
			<dt className="pt-0.5 text-muted-foreground">{label}</dt>
			<dd>{children}</dd>
		</div>
	);
}

function Hint({ children }: { children: ReactNode }) {
	return <p className="mt-1 text-xs text-muted-foreground">{children}</p>;
}

/** 条件齐全时才能打开。终端在堡垒机的新窗口中运行，可同时打开多个。 */
function OpenForm({ nodeId, data }: { nodeId: string; data: TerminalDetail }) {
	const { t } = useTranslation();
	const [ticket, setTicket] = useState("");
	const session = useAdminAction(() => openTerminal(nodeId, ticket.trim()));
	if (!data.checks.every((check) => check.ok)) return null;
	const submit = (event: FormEvent) => {
		event.preventDefault();
		// 在点击时先开窗口，避免等待应答后被浏览器拦截。
		const tab = window.open("about:blank", "_blank");
		if (tab) tab.opener = null;
		session.mutate(undefined, {
			onSuccess: ({ url }) => tab?.location.replace(url),
			onError: () => tab?.close(),
		});
	};
	return (
		<form onSubmit={submit} className="flex flex-col gap-3 border-t pt-4">
			<Field label={t("operations.terminal.ticket")}>
				<Input
					value={ticket}
					onChange={(e) => setTicket(e.target.value)}
					maxLength={64}
					autoComplete="off"
					placeholder={t("ops.ticketPlaceholder")}
				/>
			</Field>
			{session.isError && (
				<p role="alert" className="text-sm text-red-600 dark:text-red-500">
					{errorText(session.error, t)}
				</p>
			)}
			<Button type="submit" disabled={session.isPending}>
				{t("operations.terminal.open")}
				<ArrowTopRightOnSquareIcon aria-hidden="true" />
			</Button>
			{session.data && (
				<p className="text-xs text-muted-foreground">
					{t("operations.terminal.opened")}{" "}
					<a
						href={session.data.url}
						target="_blank"
						rel="noopener noreferrer"
						className="underline"
					>
						{t("operations.terminal.openAgain")}
					</a>
				</p>
			)}
		</form>
	);
}

function Sessions({ sessions }: { sessions: TerminalSession[] }) {
	const { t } = useTranslation();
	const end = useAdminAction(endTerminal);
	if (sessions.length === 0) return null;
	return (
		<section className="border-t pt-4">
			<h3 className="mb-2 text-sm font-medium">
				{t("operations.terminal.recent")}
			</h3>
			<ul className="flex flex-col gap-2 text-xs">
				{sessions.map((item) => (
					<li key={item.id} className="flex items-center justify-between gap-2">
						<div>
							<p>
								{item.user} · {formatTime(Date.parse(item.requestedAt))} ·{" "}
								{t(`operations.terminal.sessionStates.${item.state}`)}
								{item.count > 1 &&
									t("operations.terminal.windows", { count: item.count })}
							</p>
							<p className="text-muted-foreground">
								{item.unconfirmed
									? t("operations.terminal.unconfirmed")
									: item.reason &&
										t(`operations.terminal.reasons.${item.reason}`)}
							</p>
						</div>
						{item.state !== "ended" && (
							<Button
								type="button"
								variant="outline"
								size="sm"
								disabled={end.isPending}
								onClick={() => end.mutate(item.id)}
							>
								{t("operations.terminal.end")}
							</Button>
						)}
					</li>
				))}
			</ul>
			{end.isError && (
				<p role="alert" className="mt-2 text-sm text-red-600 dark:text-red-500">
					{errorText(end.error, t)}
				</p>
			)}
		</section>
	);
}
