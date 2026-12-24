export interface MockUser {
	username: string;
	role: "admin" | "viewer";
}

export type MockHandler = (
	method: string,
	url: string,
	body?: unknown,
) => { status: number; body: unknown };

export const LONG_NAME: string;

export function createMockApi(options?: {
	count?: number;
	scenario?: string;
	now?: () => number;
	signedIn?: MockUser | null;
}): MockHandler;
