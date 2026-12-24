// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { ExclamationTriangleIcon } from "@heroicons/react/20/solid";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { toast } from "sonner";
import { ModeToggle } from "@/components/ThemeSwitcher";
import { Separator } from "@/components/ui/separator";
import { Attention } from "@/features/servers/attention";
import { useNodes } from "@/hooks/use-monitoring";
import { useLogout, useSession, useSite } from "@/hooks/use-session";
import { formatTime } from "@/lib/format";
import { clickable, cn } from "@/lib/utils";
import { LanguageSwitcher } from "./LanguageSwitcher";
import { Loader } from "./loading/Loader";
import SkeletonBar from "./loading/SkeletonBar";
import { SearchButton } from "./SearchButton";
import { Button } from "./ui/button";

export default function Header() {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { pathname } = useLocation();
	const { data: session } = useSession();
	const site = useSite();
	const siteName = site?.name || t("brand.name");

	useEffect(() => {
		document.title = siteName;
	}, [siteName]);

	return (
		<div className="mx-auto w-full max-w-5xl">
			<section className="flex items-center justify-between header-top">
				<section
					{...clickable("link", () => navigate("/"))}
					className="cursor-pointer flex min-w-0 items-center sm:text-base text-sm font-medium"
				>
					<div className="mr-1 flex shrink-0 flex-row items-center justify-start header-logo">
						<img
							width={40}
							height={40}
							alt=""
							src="/icon.svg"
							className="relative m-0! border-2 border-transparent h-6 w-6 object-cover object-top p-0!"
						/>
					</div>
					<span className="truncate">{siteName}</span>
					<Separator
						orientation="vertical"
						className="mx-2 hidden h-4 w-px md:block"
					/>
					<p className="hidden truncate text-sm font-medium opacity-40 md:block">
						{site?.description || t("brand.description")}
					</p>
				</section>
				<section className="flex shrink-0 items-center gap-2 header-handles">
					{session && (
						<>
							<div className="hidden sm:flex items-center gap-2">
								<HeaderLinks isAdmin={session.user.role === "admin"} />
							</div>
							<SearchButton />
						</>
					)}
					<LanguageSwitcher />
					<ModeToggle />
					{session && <LiveStatus />}
				</section>
			</section>
			{session && (
				<>
					<div className="w-full flex gap-3 sm:hidden mt-1">
						<HeaderLinks isAdmin={session.user.role === "admin"} />
					</div>
					<DataStatus showAttention={pathname === "/"} />
				</>
			)}
		</div>
	);
}

/** 管理入口只对管理员渲染，访客页面中不存在这个链接。 */
function HeaderLinks({ isAdmin }: { isAdmin: boolean }) {
	const { t } = useTranslation();
	const logout = useLogout();
	const style =
		"flex items-center text-nowrap gap-1 text-sm font-medium opacity-50 transition-opacity hover:opacity-100";
	return (
		<>
			<Link to="/alerts" className={style}>
				{t("alerts.title")}
			</Link>
			{isAdmin && (
				<Link to="/admin" className={style}>
					{t("admin.title")}
				</Link>
			)}
			<button
				type="button"
				className={style}
				disabled={logout.isPending}
				onClick={() =>
					logout.mutate(undefined, {
						onError: () => toast.error(t("auth.logoutFailed")),
					})
				}
			>
				{t("auth.logout")}
			</button>
		</>
	);
}

function LiveStatus() {
	const { t } = useTranslation();
	const { data, error, isFetching, refetch } = useNodes();
	const down = Boolean(error) || data?.sourceHealth.status === "down";
	const online = data?.items.filter((node) => node.state === "online").length;
	return (
		<Button
			variant="outline"
			size="sm"
			onClick={() => refetch()}
			disabled={isFetching && !data}
			title={t("refresh")}
			className="rounded-full flex items-center px-[9px] bg-white dark:bg-black"
		>
			{down ? (
				<Loader visible />
			) : online === undefined ? (
				<SkeletonBar className="h-4 w-4" />
			) : (
				<span>{online}</span>
			)}
			<span className="text-muted-foreground">
				{t(down ? "state.source_error" : "state.online")}
			</span>
			<span
				className={cn("h-2 w-2 rounded-full bg-green-500", {
					"bg-red-500": down,
				})}
			/>
		</Button>
	);
}

/** 回答“数据最后何时更新”。时间取服务端快照，按浏览器时区显示。 */
function DataStatus({ showAttention }: { showAttention: boolean }) {
	const { t } = useTranslation();
	const { data } = useNodes();
	const health = data?.sourceHealth;
	const asOf = data ? Date.parse(data.asOf) : null;

	return (
		<>
			<section className="mt-10 flex items-end justify-between gap-3 md:mt-16 header-timer">
				<div className="flex shrink-0 flex-col">
					<p className="text-base font-semibold">👋 {t("overview.title")}</p>
					<div className="flex items-center gap-1">
						<p className="text-sm font-medium opacity-50">
							{t("overview.updatedAt")}
						</p>
						{asOf === null ? (
							<SkeletonBar className="h-[21px] w-16" />
						) : (
							<time
								dateTime={new Date(asOf).toISOString()}
								className="font-medium text-sm tabular-nums"
							>
								{formatTime(asOf, Date.now())}
							</time>
						)}
					</div>
				</div>
				{showAttention && data && asOf !== null && (
					<Attention nodes={data.items} now={asOf} />
				)}
			</section>
			{health && health.status !== "ok" && (
				<p
					role="status"
					className="mt-3 flex items-start gap-1.5 text-sm font-medium text-purple-700 dark:text-purple-300"
				>
					<ExclamationTriangleIcon
						aria-hidden="true"
						className="mt-0.5 size-4 shrink-0"
					/>
					<span>
						{health.message}
						{health.affected.length > 0 &&
							t("source.affected", {
								names: health.affected.join(t("listSeparator")),
							})}
					</span>
				</p>
			)}
		</>
	);
}
