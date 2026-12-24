import type { ComponentType } from "react";

type Module<P> = { default: ComponentType<P> };

export interface LazyPage<P> {
	load: () => Promise<Module<P>>;
	getLoaded: () => ComponentType<P> | undefined;
}

/** 可预加载的页面。加载失败后允许重试，已加载时直接渲染，不出现占位闪烁。 */
export function lazyPage<P>(importer: () => Promise<Module<P>>): LazyPage<P> {
	let loaded: ComponentType<P> | undefined;
	let pending: Promise<Module<P>> | undefined;
	return {
		getLoaded: () => loaded,
		load: () => {
			pending ??= importer().then(
				(module) => {
					loaded = module.default;
					return module;
				},
				(error) => {
					pending = undefined;
					throw error;
				},
			);
			return pending;
		},
	};
}
