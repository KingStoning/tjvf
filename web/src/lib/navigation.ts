// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useCallback } from "react";
import { useNavigate } from "react-router-dom";
import { safeSessionStorage } from "@/lib/storage";

const scrollKey = () => `scroll:${window.location.pathname}`;

export const nodePath = (nodeId: string) =>
	`/server/${encodeURIComponent(nodeId)}`;

/** 标记详情是从站内页面打开的，返回时回到原页面而不是首页。 */
export const FROM_APP = { fromApp: true };

/** 离开当前页面前记下滚动位置，供返回时恢复。 */
export function rememberScroll() {
	safeSessionStorage.setItem(scrollKey(), String(window.scrollY || 0));
}

/** 取出并清除当前页面保存的滚动位置。 */
export function takeScrollPosition() {
	const saved = safeSessionStorage.getItem(scrollKey());
	safeSessionStorage.removeItem(scrollKey());
	const top = saved === null ? Number.NaN : Number(saved);
	return Number.isFinite(top) ? top : null;
}

export function useOpenNode() {
	const navigate = useNavigate();
	return useCallback(
		(nodeId: string) => {
			rememberScroll();
			navigate(nodePath(nodeId), { state: FROM_APP });
		},
		[navigate],
	);
}
