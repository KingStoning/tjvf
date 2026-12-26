import type { ReactNode } from "react";
import { Card, CardContent } from "@/components/ui/card";

/** 详情页顶部的一项信息。 */
export function Info({
	label,
	children,
}: {
	label: string;
	children: ReactNode;
}) {
	return (
		<Card className="rounded-[10px] bg-transparent border-none shadow-none ring-0">
			<CardContent className="px-1.5 py-1">
				<section className="flex flex-col items-start gap-0.5">
					<p className="text-xs text-muted-foreground">{label}</p>
					<div className="text-xs">{children}</div>
				</section>
			</CardContent>
		</Card>
	);
}
