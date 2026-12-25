import { useTranslation } from "react-i18next";
import type { CountryCount } from "@/features/servers/selectors";
import { countryFlag, countryName } from "@/lib/country";
import { cn } from "@/lib/utils";
import { WORLD_PATHS, WORLD_VIEWBOX } from "./world-map-paths";

type Props = {
	countries: CountryCount[];
	selected: string;
	onSelect: (code: string) => void;
};

// 顺序色阶：单一蓝色由浅到深表示设备数量；无设备用中性灰。
const FILL = [
	"fill-stone-200 dark:fill-stone-800",
	"fill-blue-200 dark:fill-blue-900",
	"fill-blue-300 dark:fill-blue-800",
	"fill-blue-400 dark:fill-blue-700",
	"fill-blue-500 dark:fill-blue-600",
	"fill-blue-600 dark:fill-blue-500",
];
const LEGEND = ["1", "2–3", "4–7", "8–15", "16+"];

function level(count: number): number {
	if (count >= 16) return 5;
	if (count >= 8) return 4;
	if (count >= 4) return 3;
	if (count >= 2) return 2;
	if (count >= 1) return 1;
	return 0;
}

export default function WorldMap({ countries, selected, onSelect }: Props) {
	const { t, i18n } = useTranslation();
	const lang = i18n.language;
	const byCode = new Map(countries.map((c) => [c.code, c.count]));
	const codes = Object.keys(WORLD_PATHS);
	const name = (cc: string) => countryName(cc, lang) || cc;

	return (
		<section className="mt-6 rounded-xl border bg-card p-3 server-world-map">
			<div className="mb-2 flex items-center justify-between gap-2">
				<p className="text-sm font-medium">{t("map.title")}</p>
				<Legend label={t("map.legend")} />
			</div>
			<svg
				viewBox={WORLD_VIEWBOX}
				role="img"
				aria-label={t("map.title")}
				className="h-auto w-full"
			>
				{codes.map((cc) => {
					const count = byCode.get(cc) ?? 0;
					const active = count > 0;
					const isSel = selected === cc;
					return (
						<path
							key={cc}
							d={WORLD_PATHS[cc]}
							className={cn(
								FILL[level(count)],
								"stroke-white transition-opacity dark:stroke-stone-950",
								active && "cursor-pointer hover:opacity-70",
								isSel && "stroke-blue-700 dark:stroke-blue-200",
							)}
							strokeWidth={isSel ? 1.4 : 0.4}
							tabIndex={active ? 0 : undefined}
							role={active ? "button" : undefined}
							aria-label={active ? `${name(cc)} ${count}` : undefined}
							onClick={active ? () => onSelect(isSel ? "" : cc) : undefined}
							onKeyDown={
								active
									? (e) => {
											if (e.key === "Enter" || e.key === " ") {
												e.preventDefault();
												onSelect(isSel ? "" : cc);
											}
										}
									: undefined
							}
						>
							<title>
								{countryFlag(cc)} {name(cc)}
								{active ? `：${count}` : ""}
							</title>
						</path>
					);
				})}
			</svg>
			{countries.length > 0 && (
				<div className="mt-3 flex flex-wrap gap-1.5 server-map-chips">
					{countries.map((c) => {
						const isSel = selected === c.code;
						return (
							<button
								key={c.code}
								type="button"
								onClick={() => onSelect(isSel ? "" : c.code)}
								aria-pressed={isSel}
								className={cn(
									"flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs transition-colors",
									isSel
										? "border-transparent bg-blue-600 text-white dark:bg-blue-500"
										: "bg-card hover:bg-accent",
								)}
							>
								<span aria-hidden="true">{countryFlag(c.code)}</span>
								<span>{name(c.code)}</span>
								<span className="tabular-nums opacity-70">{c.count}</span>
							</button>
						);
					})}
				</div>
			)}
			<p className="mt-2 text-right text-[10px] text-muted-foreground">
				{t("map.attribution")}
			</p>
		</section>
	);
}

function Legend({ label }: { label: string }) {
	return (
		<div className="flex items-center gap-1 text-[10px] text-muted-foreground">
			<span className="mr-0.5">{label}</span>
			{LEGEND.map((range, i) => (
				<span key={range} className="flex items-center gap-0.5">
					<span
						aria-hidden="true"
						className={cn("inline-block size-2.5 rounded-sm", FILL[i + 1])}
					/>
					<span className="tabular-nums">{range}</span>
				</span>
			))}
		</div>
	);
}
