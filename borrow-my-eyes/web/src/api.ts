export type Mode = "demo" | "live";
export type Wish = { turn_id: string; text: string; expires_at_ms: number };
export type Recap = { detail: string; line: string | null };
export type ProfileID = "eco" | "normal" | "sensitive";
export type WalkProfile = { id: ProfileID; check_ms: number; min_upload_ms: number; auto_per_minute: number };
export type WalkConfig = { default_profile: ProfileID; first_delay_ms: number; manual_reserve: number; profiles: WalkProfile[] };
export type CompanionModeID = "quiet" | "natural";
export type CompanionConfig = { modes: CompanionModeID[]; default: CompanionModeID };
export function validCompanion(c?: unknown): c is CompanionConfig {
	if (!c || typeof c !== "object") return false;
	const v = c as { modes?: unknown; default?: unknown };
	return Array.isArray(v.modes) && v.modes.length >= 2 && v.modes.length <= 3 &&
		new Set(v.modes).size === v.modes.length &&
		v.modes.every(m => m === "quiet" || m === "natural" || m === "chatty") &&
		(v.default === "quiet" || v.default === "natural" || v.default === "chatty") &&
		v.modes.includes(v.default);
}
const limits = ["window", "upstream", "manual_reserve", "exhausted"] as const;
export type Snapshot = {
	remaining_calls?: number;
	version: number;
	status: "ended" | "active";
	pending_wish: Wish | null;
	turns: { text: string; line: string | null; at_ms: number }[] | null;
	server_now_ms: number;
	time_zone: string;
	recap: Recap[] | null;
};
export type Result = {
	version: number;
	action: "speak" | "silent";
	line: string | null;
	at_ms: number;
	pending_wish: Wish | null;
	source: Mode;
	remaining_calls: number;
	limit_reason?: "window" | "upstream" | "manual_reserve" | "exhausted";
	auto_paused?: boolean;
};
export class ApiError extends Error {
	constructor(
		message: string,
		readonly status: number,
		readonly limitReason?: (typeof limits)[number],
		readonly retryAfter?: number,
	) {
		super(message);
	}
}
export async function loadArchiveImage(image: HTMLImageElement, url: string, token: string) {
	const response = await fetch(url, { headers: { Authorization: `Bearer ${token}` }, cache: "no-store" });
	if (!response.ok) return;
	const src = URL.createObjectURL(await response.blob());
	image.onload = image.onerror = () => URL.revokeObjectURL(src);
	image.src = src;
}
export function requestID() {
	return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
		b.toString(16).padStart(2, "0"),
	).join("");
}
export async function request<T>(
	path: string,
	token = "",
	data?: FormData | object | null,
	signal?: AbortSignal,
): Promise<T> {
	const id = requestID();
	const headers = new Headers({ "X-Request-Id": id });
	if (token) headers.set("Authorization", `Bearer ${token}`);
	const method = data === undefined ? "GET" : data === null ? "DELETE" : "POST";
	const body =
		data instanceof FormData ? data : data ? JSON.stringify(data) : undefined;
	if (typeof body === "string") headers.set("Content-Type", "application/json");
	const controller = new AbortController();
	const abort = () => controller.abort();
	const timer = setTimeout(abort, 12000);
	signal?.addEventListener("abort", abort);
	try {
		if (signal?.aborted) abort();
		const response = await fetch(`/api/${path}`, {
			method,
			headers,
			body,
			signal: controller.signal,
			cache: "no-store",
		});
		if (response.status === 204) return undefined as T;
		const payload = await response.json();
		if (!response.ok) {
			const seconds = Number(response.headers.get("Retry-After"));
			throw new ApiError(
				payload.message || "请求失败，请稍后再试。",
				response.status,
				limits.find((reason) => reason === payload.limit_reason),
				Number.isSafeInteger(seconds) && seconds > 0 ? seconds : undefined,
			);
		}
		if (!payload || (method === "POST" && payload.request_id !== id))
			throw new Error("响应与本次请求不一致。");
		return payload;
	} catch (error) {
		if (controller.signal.aborted) throw new Error("连接超时，请先同步记录。");
		if (error instanceof TypeError || error instanceof SyntaxError)
			throw new Error("连不上电脑，请检查网络和服务。");
		throw error;
	} finally {
		clearTimeout(timer);
		signal?.removeEventListener("abort", abort);
	}
}

// A stop invalidates both the network request and any already queued continuation.
export class Slot {
	private current?: AbortController;
	get busy() {
		return !!this.current;
	}
	cancel() {
		this.current?.abort();
		this.current = undefined;
	}
	async run<T>(
		job: (signal: AbortSignal) => Promise<T>,
		commit: (value: T) => void,
		failed: (error: unknown) => void,
	) {
		if (this.current) return false;
		const controller = new AbortController();
		this.current = controller;
		try {
			const value = await job(controller.signal);
			if (controller !== this.current) return false;
			commit(value);
			return true;
		} catch (error) {
			if (controller === this.current) failed(error);
			return false;
		} finally {
			if (controller === this.current) this.current = undefined;
		}
	}
}
