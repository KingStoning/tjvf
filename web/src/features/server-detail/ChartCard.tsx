import type { ReactNode } from "react";
import LocalErrorBoundary from "@/components/LocalErrorBoundary";
import { Card, CardContent } from "@/components/ui/card";

/** 单张图表的卡片。图表出错时只影响自己。 */
export function ChartCard({
	title,
	resetKey,
	className,
	children,
}: {
	title: string;
	resetKey: string;
	className?: string;
	children: ReactNode;
}) {
	return (
		<LocalErrorBoundary title={title} resetKey={resetKey} className={className}>
			<Card className={className}>
				<CardContent className="px-6 py-3">
					<section className="flex flex-col gap-1">{children}</section>
				</CardContent>
			</Card>
		</LocalErrorBoundary>
	);
}

/** 图例与当前值。 */
export function ValueLegend({
	label,
	value,
	color,
}: {
	label: string;
	value: string;
	color: string;
}) {
	return (
		<div className="flex w-20 flex-col">
			<p className="text-xs text-muted-foreground">{label}</p>
			<div className="flex items-center gap-1">
				<span
					aria-hidden="true"
					className="relative inline-flex size-1.5 rounded-full"
					style={{ backgroundColor: color }}
				/>
				<p className="text-xs font-medium">{value}</p>
			</div>
		</div>
	);
}
