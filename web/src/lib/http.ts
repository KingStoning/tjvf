// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
/** 接口返回的错误。code 是稳定的机器可读标识，message 可直接展示。 */
export class ApiError extends Error {
	constructor(
		message: string,
		public readonly status: number,
		public readonly code = "",
	) {
		super(message);
		this.name = "ApiError";
	}
}

export function isUnauthorizedError(error: unknown): boolean {
	return error instanceof ApiError && error.status === 401;
}

export function isNotFoundError(error: unknown): boolean {
	return error instanceof ApiError && error.status === 404;
}

function readError(data: unknown) {
	const error =
		typeof data === "object" && data !== null && "error" in data
			? data.error
			: undefined;
	if (typeof error !== "object" || error === null) return undefined;
	const { code, message } = error as { code?: unknown; message?: unknown };
	return {
		code: typeof code === "string" ? code : "",
		message: typeof message === "string" ? message : "",
	};
}

/** 读取 JSON 接口。请求被取消时保留原始的 AbortError。 */
export async function requestJson<T>(
	url: string,
	init?: RequestInit,
): Promise<T> {
	const response = await fetch(url, init);
	let data: unknown;
	try {
		data = await response.json();
	} catch (error) {
		if (
			response.ok ||
			(error instanceof DOMException && error.name === "AbortError")
		) {
			throw error;
		}
		throw new ApiError(`HTTP ${response.status}`, response.status);
	}
	if (!response.ok) {
		const error = readError(data);
		throw new ApiError(
			error?.message || `HTTP ${response.status}`,
			response.status,
			error?.code,
		);
	}
	return data as T;
}
