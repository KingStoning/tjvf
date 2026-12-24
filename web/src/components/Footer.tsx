// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useTranslation } from "react-i18next";
import { useSession, useSite } from "@/hooks/use-session";

const THEME_URL = "https://github.com/hamster1963/nezha-dash";

export default function Footer() {
	const { t } = useTranslation();
	const { data: session } = useSession();
	const site = useSite();
	const isMac = /macintosh|mac os x/i.test(navigator.userAgent);
	return (
		<footer className="mx-auto w-full max-w-5xl px-4 lg:px-0 pb-4 server-footer">
			<section className="mt-1 flex items-center sm:flex-row flex-col justify-between gap-2 text-[13px] font-light tracking-tight text-neutral-600/70 dark:text-neutral-300/70 server-footer-name">
				<p>
					{site?.name || t("brand.name")}
					{/* 版本号只对已登录用户显示。 */}
					{session && ` v${import.meta.env.VITE_APP_VERSION}`}
				</p>
				<div className="server-footer-theme flex flex-col items-center sm:items-end">
					{session && (
						<p className="mt-1">
							<kbd className="pointer-events-none mx-1 inline-flex h-4 select-none items-center gap-1 rounded border bg-muted px-1.5 font-mono text-[10px] font-medium text-muted-foreground opacity-100">
								{isMac ? <span className="text-xs">⌘</span> : "Ctrl "}K
							</kbd>
						</p>
					)}
					<section>
						{t("footer.themeBy")}
						<a href={THEME_URL} target="_blank" rel="noopener noreferrer">
							nezha-dash
						</a>
					</section>
				</div>
			</section>
		</footer>
	);
}
