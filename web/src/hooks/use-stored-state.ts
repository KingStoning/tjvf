import { useCallback, useState } from "react";
import type { safeLocalStorage } from "@/lib/storage";

/** 写入浏览器存储的字符串状态。存储不可用或内容无效时使用默认值。 */
export function useStoredState<T extends string>(
	storage: typeof safeLocalStorage,
	key: string,
	fallback: T,
	isValid: (value: string) => value is T,
) {
	const [value, setValue] = useState<T>(() => {
		const stored = storage.getItem(key);
		return stored !== null && isValid(stored) ? stored : fallback;
	});
	const update = useCallback(
		(next: T) => {
			setValue(next);
			storage.setItem(key, next);
		},
		[storage, key],
	);
	return [value, update] as const;
}
