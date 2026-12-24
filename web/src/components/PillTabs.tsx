import type { RefObject } from "react";
import { useActiveIndicator } from "@/hooks/use-active-indicator";
import { cn } from "@/lib/utils";

const INDICATOR_TRANSITION =
	"transform 0.5s var(--timing), width 0.5s var(--timing), height 0.5s var(--timing)";

const VARIANTS = {
	tab: {
		container:
			"relative flex items-center gap-1 rounded-[50px] bg-stone-100 p-[3px] dark:bg-stone-800",
		indicator:
			"rounded-[46px] bg-white shadow-lg shadow-black/5 dark:bg-stone-700 dark:shadow-white/5",
		item: "relative rounded-3xl px-2.5 py-2 text-[13px] font-semibold whitespace-nowrap transition-all duration-500 ease-in-out hover:text-stone-950 hover:dark:text-stone-50",
		active: "text-black dark:text-white",
		inactive: "text-stone-500 dark:text-stone-400",
	},
	period: {
		container:
			"relative flex w-fit flex-wrap gap-0.5 rounded-full border border-border/60 bg-muted p-0.5 dark:border-border dark:bg-muted/40",
		indicator:
			"rounded-full bg-white ring-1 ring-border/60 dark:bg-background dark:ring-border/40",
		item: "relative rounded-full px-3 py-1.5 text-xs font-medium whitespace-nowrap transition-colors duration-300",
		active: "text-foreground",
		inactive: "text-muted-foreground hover:text-foreground",
	},
};

export interface PillTabsProps<T extends string> {
	label: string;
	tabs: readonly T[];
	currentTab: T;
	setCurrentTab: (tab: T) => void;
	renderTab: (tab: T) => string;
	variant?: keyof typeof VARIANTS;
	className?: string;
	activeRef?: RefObject<HTMLButtonElement | null>;
}

/** 原主题的滑块切换。分组、详情页签与时间范围共用。 */
export function PillTabs<T extends string>({
	label,
	tabs,
	currentTab,
	setCurrentTab,
	renderTab,
	variant = "tab",
	className,
	activeRef,
}: PillTabsProps<T>) {
	const style = VARIANTS[variant];
	const { containerRef, enableIndicatorAnimation, indicator, setItemRef } =
		useActiveIndicator(tabs, currentTab);
	return (
		// biome-ignore lint/a11y/useSemanticElements: fieldset 会改变原主题的布局。
		<div
			ref={containerRef}
			role="group"
			aria-label={label}
			className={cn(style.container, className)}
		>
			{indicator && (
				<div
					className={cn(
						"active-indicator-fade-in absolute top-0 left-0 z-10",
						style.indicator,
					)}
					style={{
						height: indicator.height,
						transform: `translate(${indicator.x}px, ${indicator.y}px)`,
						transition: indicator.shouldAnimate ? INDICATOR_TRANSITION : "none",
						width: indicator.width,
					}}
				/>
			)}
			{tabs.map((tab, index) => {
				const active = currentTab === tab;
				const setRef = setItemRef(index);
				return (
					<button
						key={tab}
						type="button"
						ref={(node) => {
							setRef(node);
							if (active && activeRef) activeRef.current = node;
						}}
						aria-pressed={active}
						onClick={() => {
							if (!active) enableIndicatorAnimation();
							setCurrentTab(tab);
						}}
						className={cn(style.item, active ? style.active : style.inactive)}
					>
						<span className="relative z-20">{renderTab(tab)}</span>
					</button>
				);
			})}
		</div>
	);
}
