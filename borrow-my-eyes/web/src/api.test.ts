import { afterEach, expect, it, vi } from "vitest";
import { request, requestID, Slot } from "./api";

afterEach(() => {
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

it("does not commit an old response or unblock its replacement after stop", async () => {
	const slot = new Slot(),
		commit = vi.fn(),
		failed = vi.fn();
	let resolveOld = () => {},
		resolveCurrent = () => {};
	const old = slot.run(
		() =>
			new Promise<void>((resolve) => {
				resolveOld = resolve;
			}),
		commit,
		failed,
	);
	slot.cancel();
	const current = slot.run(
		() =>
			new Promise<void>((resolve) => {
				resolveCurrent = resolve;
			}),
		commit,
		failed,
	);
	resolveOld();
	expect(await old).toBe(false);
	const duplicate = vi.fn();
	expect(await slot.run(duplicate, commit, failed)).toBe(false);
	expect(duplicate).not.toHaveBeenCalled();
	expect(commit).not.toHaveBeenCalled();
	resolveCurrent();
	expect(await current).toBe(true);
	expect(commit).toHaveBeenCalledTimes(1);
	expect(failed).not.toHaveBeenCalled();
});
it.each(["window", "upstream", "manual_reserve", "exhausted"])("preserves 429 %s and retry delay", async (reason) => {
	vi.stubGlobal("fetch", vi.fn(async () => Response.json(
		{ message: "稍后再试", limit_reason: reason },
		{ status: 429, headers: { "Retry-After": "13" } },
	)));
	await expect(request("turns", "token", new FormData())).rejects.toMatchObject({
		status: 429, limitReason: reason, retryAfter: 13,
	});
});
it("rejects a mismatched request id", async () => {
	expect(requestID()).toMatch(/^[a-f0-9]{32}$/);
	vi.stubGlobal(
		"fetch",
		vi.fn(async () => Response.json({ request_id: "old" })),
	);
	await expect(request("turns", "token", new FormData())).rejects.toThrow(
		"不一致",
	);
});
it("aborts without retrying a paid request", async () => {
	vi.useFakeTimers();
	const fetcher = vi.fn(
		(_: string, { signal }: RequestInit) =>
			new Promise((_, reject) =>
				signal?.addEventListener("abort", () => reject(new Error())),
			),
	);
	vi.stubGlobal("fetch", fetcher);
	const assertion = expect(
		request("turns", "token", new FormData()),
	).rejects.toThrow("超时");
	await vi.advanceTimersByTimeAsync(12000);
	await assertion;
	expect(fetcher).toHaveBeenCalledTimes(1);
});
