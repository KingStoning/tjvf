// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { lazy, type ReactNode, Suspense, useState } from "react";
import LocalErrorBoundary from "@/components/LocalErrorBoundary";
import { isChunkLoadError, LazyChunkLoadError } from "@/lib/lazy-load-error";
import type { LazyPage } from "@/lib/lazy-page";

interface Props<P extends object> {
	page: LazyPage<P>;
	componentProps: P;
	fallback: ReactNode;
	title?: string;
}

function createContent<P extends object>({ load, getLoaded }: LazyPage<P>) {
	return (
		getLoaded() ??
		lazy(async () => {
			try {
				return await load();
			} catch (error) {
				if (isChunkLoadError(error)) throw new LazyChunkLoadError(error);
				throw error;
			}
		})
	);
}

export default function RetryableLazy<P extends object>({
	page,
	componentProps,
	fallback,
	title,
}: Props<P>) {
	// Keep state above Suspense, and use completed preloads without a fallback flash.
	const [Content, setContent] = useState(() => createContent(page));
	return (
		<LocalErrorBoundary
			title={title}
			allowReload
			onRetry={() => {
				// Non-asset failures can retry locally with a fresh lazy identity.
				setContent(() => createContent(page));
			}}
		>
			<Suspense fallback={fallback}>
				<Content {...componentProps} />
			</Suspense>
		</LocalErrorBoundary>
	);
}
