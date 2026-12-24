// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { type ClassValue, clsx } from "clsx";
import type { KeyboardEvent } from "react";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
	return twMerge(clsx(inputs));
}

/** 让卡片等非按钮元素可以用键盘操作。 */
export function clickable(
	role: "button" | "link",
	onClick: () => void,
): {
	role: string;
	tabIndex: number;
	onClick: () => void;
	onKeyDown: (event: KeyboardEvent) => void;
} {
	return {
		role,
		tabIndex: 0,
		onClick,
		onKeyDown: (event) => {
			if (event.target !== event.currentTarget) return;
			if (event.key === "Enter" || (role === "button" && event.key === " ")) {
				event.preventDefault();
				onClick();
			}
		},
	};
}
