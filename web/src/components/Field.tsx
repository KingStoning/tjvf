import type { ReactNode } from "react";

export function Field({
	label,
	hint,
	children,
}: {
	label: string;
	hint?: string;
	children: ReactNode;
}) {
	return (
		// biome-ignore lint/a11y/noLabelWithoutControl: 控件由 children 传入。
		<label className="flex flex-col gap-1.5 text-sm font-medium">
			{label}
			{children}
			{hint && (
				<span className="text-xs font-normal text-muted-foreground">
					{hint}
				</span>
			)}
		</label>
	);
}
