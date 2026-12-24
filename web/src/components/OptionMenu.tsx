import { CheckCircleIcon } from "@heroicons/react/20/solid";
import type { ReactNode } from "react";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";

/** 单选下拉菜单。沿用原主题语言与主题菜单的样式。 */
export function OptionMenu<T extends string>({
	trigger,
	options,
	value,
	onChange,
	align = "end",
	keepOpen = false,
}: {
	trigger: ReactNode;
	options: { value: T; label: ReactNode }[];
	value: T;
	onChange: (value: T) => void;
	align?: "start" | "end";
	keepOpen?: boolean;
}) {
	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>{trigger}</DropdownMenuTrigger>
			<DropdownMenuContent className="flex flex-col gap-0.5" align={align}>
				{options.map((option, index) => {
					const selected = option.value === value;
					return (
						<DropdownMenuItem
							key={option.value}
							role="menuitemradio"
							aria-checked={selected}
							onSelect={(e) => {
								if (keepOpen) e.preventDefault();
								onChange(option.value);
							}}
							className={cn("rounded-[5px] text-xs", {
								"gap-3 bg-muted font-semibold": selected,
								"rounded-t-[10px]": index === 0,
								"rounded-b-[10px]": index === options.length - 1,
							})}
						>
							{option.label}
							{selected && <CheckCircleIcon className="size-4" />}
						</DropdownMenuItem>
					);
				})}
			</DropdownMenuContent>
		</DropdownMenu>
	);
}
