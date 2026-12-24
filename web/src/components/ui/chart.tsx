// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import * as React from "react";
import { ResponsiveContainer } from "recharts";
import { cn } from "@/lib/utils";

/** 沿用原主题图表容器的配色与尺寸规则。 */
const ChartContainer = React.forwardRef<
	HTMLDivElement,
	React.ComponentProps<"div"> & {
		children: React.ComponentProps<typeof ResponsiveContainer>["children"];
	}
>(({ className, children, ...props }, ref) => (
	<div
		data-chart=""
		ref={ref}
		className={cn(
			"flex aspect-video justify-center text-xs [&_.recharts-cartesian-axis-tick_text]:fill-muted-foreground [&_.recharts-cartesian-grid_line[stroke='#ccc']]:stroke-border/50 [&_.recharts-curve.recharts-tooltip-cursor]:stroke-border [&_.recharts-layer]:outline-hidden [&_.recharts-surface]:outline-hidden",
			className,
		)}
		{...props}
	>
		{/* 首次测量前先给出近似尺寸，避免按 -1 渲染。 */}
		<ResponsiveContainer initialDimension={{ width: 285, height: 130 }}>
			{children}
		</ResponsiveContainer>
	</div>
));
ChartContainer.displayName = "Chart";

export { ChartContainer };
