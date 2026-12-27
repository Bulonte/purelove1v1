import { Camera, compress } from "./camera";
import { beijingTime } from "./time";
import { companionNames, consent, feedback, legacy, names, naturalHint, quietHint, timing, validWalk, type SendOutcome } from "./walk";
import type { CompanionModeID, WalkConfig, WalkProfile } from "./api";
import {
	ApiError,
	loadArchiveImage,
	request,
	requestID,
	Slot,
	type Mode,
	type Result,
	type Snapshot,
	type Wish,
} from "./api";

const el = <T extends HTMLElement = HTMLElement>(id: string) =>
	document.getElementById(id) as T;
const button = (id: string) => el<HTMLButtonElement>(id);
const input = (id: string) => el<HTMLInputElement>(id);
const show = (id: string, on: boolean) => {
	el(id).hidden = !on;
};
const say = (id: string, value: string) => {
	el(id).textContent = value;
};
const error = (e: unknown) =>
	say("error", e instanceof Error ? e.message : String(e));
const preview = el<HTMLImageElement>("preview"),
	text = input("text"),
	reply = input("reply"),
	memoryConsent = input("memory-consent"),
	archiveConsent = input("consent");
const local = ["localhost", "127.0.0.1", "[::1]"].includes(location.hostname);
const opening = "今天站里的灯又准点落山了。你那边呢？";
let serverAnchorMS = Date.now();
let serverAnchorPerf = performance.now();
let currentTimeZone = "Asia/Shanghai";
function syncServerClock(ms: number, zone = "Asia/Shanghai") {
	serverAnchorMS = ms; serverAnchorPerf = performance.now(); currentTimeZone = zone;
}
function renderServerClock() {
	const now = serverAnchorMS + (performance.now() - serverAnchorPerf);
	say("server-clock", `服务器北京时间 · ${beijingTime(now)}${currentTimeZone !== "Asia/Shanghai" ? ` · 你的时区 ${currentTimeZone}` : ""}`);
}
setInterval(renderServerClock, 1000);
const slot = new Slot();
let token = "",
	isAdmin = false,
	mode: Mode,
	version = 0,
	wish: Wish | null = null;
let draft: Blob | string | undefined,
	processing = false,
	generation = 0,
	stale = false,
	exhausted = false;
let turns: NonNullable<Snapshot["turns"]> = [];
let phase: "welcome" | "room" | "closing" | "ending" = "welcome";
const profileSelect = el<HTMLSelectElement>("profile"),
	companionSelect = el<HTMLSelectElement>("companion");
let walk = legacy, profile = legacy.profiles[0], companion: CompanionModeID = "natural", companionRun = "", reserved = false;
const pulse = el("room").classList;
const clearPulse = () => pulse.remove("delivered");
el("room").addEventListener("animationend", clearPulse);
function setTiming(value: string) {
	if (el("timing").textContent !== value) say("timing", value);
}
const camera = new Camera(el<HTMLVideoElement>("video"), {
	busy: () =>
		slot.busy ||
		!!draft ||
		processing ||
		!!text.value ||
		document.activeElement === text ||
		reply.checked ||
		el<HTMLDialogElement>("dialog").open ||
		stale ||
		phase !== "room",
	send: sendTurn,
	status: (event) => {
		if (event === "ready") return say("state", `${names[profile.id]}同行 · 每 ${profile.check_ms / 1000} 秒检查`);
		if (event === "unavailable") {
			say("state", "镜头已关闭");
			return say("feedback", "无法开启镜头，可以改用手拍或相册。");
		}
		if (stale || el("error").textContent || slot.busy) return;
		setTiming(event === "busy" && (text.value || document.activeElement === text) ? "正在输入，暂缓分享" : timing[event]);
	},
	stopped: (reason) => stop(reason === "send-failed" ? `${feedback.failure}，同行已停止。` : "镜头连接已中断，同行已停止。"),
});
function render() {
	const active = camera.active,
		locked = slot.busy || processing || stale || exhausted;
	show("welcome", phase === "welcome");
	show("room", phase === "room");
	show("ending", phase === "ending");
	show("sync", stale && phase !== "closing");
	show("clear", phase === "room" || phase === "ending");
	show("samples", mode === "demo");
	show("manual", mode === "live" && !active);
	show("walk", mode === "live");
	show("video", active);
	show("preview", !active && preview.hasAttribute("src"));
	show("discard", !!draft);
	show("wish", !!wish);
	show("quiet", active);
	button("walk").classList.toggle("stop", active);
	say("walk", active ? "停止同行" : "开启前台同行");
	show("walk-settings", mode === "live");
	show("companion-settings", mode === "live");
	profileSelect.disabled = active || reserved || exhausted || walk === legacy;
	companionSelect.disabled = active || reserved || exhausted;
	button("walk").disabled = !active && (locked || reserved || !!draft);
	for (const b of document.querySelectorAll<HTMLButtonElement>(
		"#samples button,#manual button,#dismiss,#discard",
	))
		b.disabled = locked;
	text.disabled = locked;
	reply.disabled = locked;
	button("send").disabled = locked || (!draft && !text.value.trim());
	say("send", draft ? "确认发送" : "发送");
	button("sync").disabled = slot.busy;
}
async function init() {
	try {
		const health = await request<{ walk?: WalkConfig; companion_modes?: string[]; companion_default?: string; mode: Mode; configured: boolean; server_now_ms: number; time_zone: string }>("health");
		syncServerClock(health.server_now_ms, health.time_zone);
		if (!health.configured || !["demo", "live"].includes(health.mode))
			throw new Error("服务配置未完成。");
		mode = health.mode;
		if (mode === "live") {
			walk = validWalk(health.walk) ? health.walk : legacy;
			for (const p of walk.profiles) profileSelect.add(new Option(`${names[p.id]} · 每 ${p.check_ms / 1000} 秒检查`, p.id));
			profileSelect.value = walk.default_profile;
			const modes = health.companion_modes === undefined ? ["natural" as CompanionModeID] : health.companion_modes.filter((m): m is CompanionModeID => m === "quiet" || m === "natural");
			const def = health.companion_default === "quiet" || health.companion_default === "natural" ? health.companion_default : "natural";
			for (const m of modes) {
				const hint = m === "quiet" ? quietHint : naturalHint;
				companionSelect.add(new Option(`${companionNames[m]} · ${hint}`, m));
			}
			companion = modes.includes(def) ? def : modes[0] ?? "natural";
			companionSelect.value = companion;
		}
		say("mode", mode === "demo" ? "离线样例" : "云端 AI");
		say(
			"privacy",
			"普通用户名不验证身份，同名用户可查看归档。另行勾选后，长期记忆和主题偏好会跨重启保存，默认最多 32 条长期记忆（每条自最后更新起保留 180 天）；主题偏好会记录你主动分享和少量经筛选的画面观察，用于让林遥调整表达，不推断你喜欢什么。同名用户和管理员均可查看或清除，请勿使用敏感信息。" +
			(mode === "demo" ? "离线样例不调用云模型。" : "图文还会发送给云模型，请避开人脸、证件和屏幕。") +
				(!local && !isSecureContext
					? " 当前为明文连接，仅限可信网络和非敏感内容。"
					: ""),
		);
		button("begin").disabled = !archiveConsent.checked;
		archiveConsent.onchange = () => { button("begin").disabled = !archiveConsent.checked; };
	} catch (e) {
		say("mode", "未连接");
		error(e);
		say("begin", "重试连接");
		button("begin").formNoValidate = true;
		button("begin").disabled = false;
	}
}
const passwordDialog = el<HTMLDialogElement>("password-dialog");
passwordDialog.onclose = () => {
	input("login-password").value = "";
};
passwordDialog.querySelector("form")!.onsubmit = (event) => {
	if (event.submitter?.getAttribute("value") === "cancel") return;
	event.preventDefault();
	const password = input("login-password").value;
	passwordDialog.close();
	void enter(password);
};
el("connect").onsubmit = (event) => {
	event.preventDefault();
	if (mode && input("username").value.trim().toLowerCase() === "yeah14") {
		passwordDialog.showModal();
		return;
	}
	void enter();
};
async function enter(password?: string) {
	if (!mode) {
		location.reload();
		return;
	}
	button("begin").disabled = true;
	error("");
	try {
		const session = await request<{ session_token: string; mode: Mode; is_admin: boolean; server_now_ms: number; time_zone: string; first_connected_ms: number; previous_activity_ms: number; long_memory_count: number }>(
			"sessions",
			"",
			{ password, consent: archiveConsent.checked, memory_consent: memoryConsent.checked, username: input("username").value.trim(), time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone },
		);
		if (!session.session_token || session.mode !== mode)
			throw new Error("服务模式变更，请刷新后重新确认。");
		token = session.session_token;
		isAdmin = session.is_admin;
		syncServerClock(session.server_now_ms, session.time_zone);
		phase = "room";
		say("line", opening);
		say(
			"feedback",
			mode === "demo"
				? "选一幅样例预览，也可以只说一句。"
				: "拍照或选图后，确认才会发送。",
		);
		render();
	} catch (e) {
		error(e);
	} finally {
		button("begin").disabled = false;
	}
};
function release() {
	if (preview.src.startsWith("blob:")) URL.revokeObjectURL(preview.src);
	preview.removeAttribute("src");
	draft = undefined;
}
function select(value?: Blob | string) {
	release();
	draft = value;
	if (value)
		preview.src =
			typeof value === "string"
				? `/still.svg#${value}`
				: URL.createObjectURL(value);
	say("state", value ? "仅预览 · 未发送" : "还没有分享画面");
	say("feedback", "");
	error("");
	render();
}
for (const b of document.querySelectorAll<HTMLButtonElement>("[data-sample]"))
	b.onclick = () => select(b.dataset.sample);
button("discard").onclick = () => select();
for (const [id, target] of [
	["shoot", "capture"],
	["album", "file"],
]) {
	const picker = input(target);
	button(id).onclick = () => picker.click();
	picker.onchange = async () => {
		const file = picker.files?.[0];
		picker.value = "";
		if (!file || phase !== "room" || camera.active || slot.busy) return;
		const ticket = ++generation;
		processing = true;
		render();
		try {
			const blob = await compress(file);
			if (ticket === generation) select(blob);
		} catch (e) {
			if (ticket === generation) error(e);
		} finally {
			if (ticket === generation) {
				processing = false;
				render();
			}
		}
	};
}
function setWish(value: Wish | null) {
	wish = value;
	reply.checked = false;
}
setInterval(() => {
	if (wish && Date.now() >= wish.expires_at_ms) {
		setWish(null);
		render();
	}
}, 1000);
function fail(e: unknown) {
	say("feedback", "");
	if (e instanceof ApiError) {
		if (e.status === 401) {
			stop("会话已过期");
			error("会话已过期，请刷新重新登录。");
			return;
		}
		if (e.status >= 500) {
			error("这一眼或本地归档没写好，请稍后重试。");
			return;
		}
		if (e.status !== 409) {
			error(e);
			return;
		}
	}
	stale = true;
	error(e);
}
async function run<T>(
	job: (signal: AbortSignal) => Promise<T>,
	commit: (v: T) => void,
	onError = fail,
) {
	error("");
	const result = slot.run(job, commit, onError);
	render();
	const ok = await result;
	render();
	return ok;
}
function updateBudget(remaining?: number) {
	if (remaining === undefined) return;
	exhausted = remaining === 0;
	reserved = mode === "live" && remaining > 0 && remaining <= walk.manual_reserve;
}
function settleBudget() {
	if (exhausted) {
		if (camera.active) stop(feedback.exhausted);
		else { clearPulse(); say("feedback", feedback.exhausted); render(); }
	} else if (reserved && camera.active) stop(feedback.manual_reserve);
}
async function sendTurn(auto?: Blob, selected?: WalkProfile): Promise<SendOutcome> {
	if (slot.busy || phase !== "room" || stale || exhausted || processing || (auto && reserved))
		return { kind: "skip" };
	const image = auto || draft,
		words = auto ? "" : text.value.trim();
	if (!image && !words) return { kind: "skip" };
	const ticket = generation;
	const data = new FormData();
	if (auto && selected && walk !== legacy) data.set("walk_profile", selected.id);
	if (auto && companionRun) {
		data.set("companion_mode", companion);
		data.set("companion_run", companionRun);
	}
	data.set("version", String(version));
	data.set(
		"kind",
		auto
			? "auto"
			: typeof image === "string"
				? "sample"
				: image
					? "manual"
					: "text",
	);
	if (typeof image === "string") data.set("sample_id", image);
	else if (image) data.set("image", image, "frame.jpg");
	if (words) data.set("text", words);
	if (!auto && reply.checked && wish) data.set("reply_to", wish.turn_id);
	clearPulse();
	setTiming("");
	say("feedback", feedback.sending);
	let expired = false;
	let autoPaused = false;
	let outcome: SendOutcome = { kind: "failure" };
	const ok = await run(
		(signal) => request<Result>("turns", token, data, signal),
		(res) => {
			if (
				res.source !== mode ||
				res.version !== version + 1 ||
				!(res.action === "silent"
					? res.line === null
					: res.action === "speak" && typeof res.line === "string")
			)
				throw new Error("请同步本局记录。");
			version = res.version;
			autoPaused = !!res.auto_paused;
			updateBudget(res.remaining_calls);
			setWish(res.pending_wish);
			syncServerClock(res.at_ms, currentTimeZone);
			turns = [...turns, { text: words, line: res.line, at_ms: res.at_ms }].slice(-6);
			if (res.line) say("line", res.line);
			if (!auto) {
				draft = undefined;
				text.value = "";
			}
			if (image && !auto) say("state", "已发送");
			show("previous", res.action === "silent");
			say("feedback", res.auto_paused ? feedback.manual_reserve : feedback[res.action]);
			pulse.add("delivered");
			updateBudget(res.remaining_calls);
		},
		(e) => {
			if (e instanceof ApiError && e.status === 429) {
				const until = Date.now() + (e.retryAfter ?? 2) * 1000;
				if (e.limitReason === "manual_reserve" || e.limitReason === "exhausted") {
					updateBudget(e.limitReason === "exhausted" ? 0 : walk.manual_reserve);
					say("feedback", feedback[e.limitReason]);
					outcome = { kind: "stop" };
					return;
				}
				if (auto && e.limitReason === "window") {
					outcome = { kind: "wait", until };
					say("feedback", "");
					return;
				}
				outcome = { kind: "failure", until };
			}
			if (e instanceof ApiError && e.status === 401) {
				expired = true;
				return;
			}
			fail(e);
			if (auto) say("feedback", feedback.failure);
		},
	);
	if (ticket !== generation || phase !== "room") return { kind: "stop" };
	if (expired) {
		stop("会话已过期");
		error("会话已过期，请刷新重新登录。");
		return { kind: "stop" };
	}
	settleBudget();
	if (auto && autoPaused && ok) outcome = { kind: "stop" };
	if (stale && !slot.busy) await sync(auto ? el("error").textContent ?? "" : "");
	return outcome.kind === "stop" ? outcome : ok ? { kind: "success" } : outcome;
}
text.oninput = render;
el("compose").onsubmit = (event) => {
	event.preventDefault();
	void sendTurn();
};
button("dismiss").onclick = async () => {
	await run(
		(signal) =>
			request<{ version: number }>(
				"session/dismiss",
				token,
				{ version },
				signal,
			),
		(r) => {
			version = r.version;
			setWish(null);
			say("feedback", "好，我们聊点别的。");
		},
	);
};
function paragraph(id: string, value: string) {
	const p = document.createElement("p");
	p.textContent = value;
	el(id).append(p);
}
button("history").onclick = () => {
	el("log").replaceChildren();
	say("dialog-title", "本局对话");
	for (const t of turns) {
		const at = t.at_ms ? `${beijingTime(t.at_ms)}（北京时间）　` : "";
		if (t.text) paragraph("log", `${at}你：${t.text}`);
		paragraph("log", `${at}${t.line ? `林遥：${t.line}` : "林遥静静看了一眼。"}`);
	}
	el<HTMLDialogElement>("dialog").showModal();
};
button("archive").onclick = async () => {
	const name = input("username").value.trim();
	if (!name) {
		error("请先填写用户名，归档按此用户名查找。");
		return;
	}
	try {
		if (name.toLowerCase() === "yeah14" && !isAdmin) return;
		const result = await request<{ conversations: { id: number; started_ms: number; ended_ms: number | null; turns: number }[] }>(`archive?username=${encodeURIComponent(name)}`, token);
		say("dialog-title", `${name} 的会话归档`);
		const log = el("log");
		log.replaceChildren();
		if (!result.conversations.length) paragraph("log", "还没有已归档的会话。结束本局后会保留在这里。");
		for (const conversation of result.conversations) {
			const item = document.createElement("section");
			const title = document.createElement("button");
			title.textContent = `${beijingTime(conversation.started_ms)}（北京时间） · ${conversation.turns} 轮${conversation.ended_ms ? " · 已结束" : " · 进行中"}`;
			title.onclick = async () => {
				try {
					const history = await request<{ turns: { at_ms: number; kind: string; text: string; line: string | null; image_path?: string }[] }>(`archive/history?username=${encodeURIComponent(name)}&conversation=${conversation.id}`, token);
					log.replaceChildren();
					for (const turn of history.turns) {
						if (turn.image_path) {
							const image = document.createElement("img");
							void loadArchiveImage(image, `/api/archive/image?username=${encodeURIComponent(name)}&conversation=${conversation.id}&file=${encodeURIComponent(turn.image_path.split(/[\\/]/).pop() || "")}`, token).catch(error);
							image.alt = "已归档画面";
							image.style.maxWidth = "100%";
							log.append(image);
						}
						const at = `${beijingTime(turn.at_ms)}（北京时间）　`;
						if (turn.text) paragraph("log", `${at}你：${turn.text}`);
						paragraph("log", `${at}${turn.line ? `林遥：${turn.line}` : "林遥静静看了一眼。"}`);
					}
				} catch (e) { error(e); }
			};
			item.append(title);
			log.append(item);
		}
		const memoryButton = document.createElement("button");
		memoryButton.textContent = "查看林遥记得的事";
		memoryButton.onclick = async () => {
			try {
				const data = await request<{ memories: { origin: string; detail: string; count: number; last_at_ms: number }[]; retention_days: number; limit: number }>("session/memories", token);
				log.replaceChildren();
				paragraph("log", data.limit < 0 ? "记忆条数不限，不自动过期。" : `最多 ${data.limit} 条，每条自最后更新起保留 ${data.retention_days} 天。`);
				if (!data.memories.length) paragraph("log", "她还没有形成长期记忆。");
				for (const m of data.memories) paragraph("log", `${beijingTime(m.last_at_ms)}（北京时间） · ${m.origin} ×${m.count}：${m.detail}`);
				const clearMemory = document.createElement("button");
				clearMemory.textContent = "清除林遥的全部长期记忆";
				clearMemory.onclick = async () => {
					if (!confirm("清除这个用户名下所有林遥长期记忆？聊天归档和图片会保留。")) return;
					await request("session/memories", token, null);
					log.replaceChildren(); paragraph("log", "林遥的长期记忆已清除。聊天归档仍保留。");
				};
				log.append(clearMemory);
			} catch (e) { error(e); }
		};
		log.prepend(memoryButton);
		el<HTMLDialogElement>("dialog").showModal();
	} catch (e) { error(e); }
};
function stop(reason: string) {
	clearPulse();
	camera.stop();
	companionRun = "";
	generation++;
	processing = false;
	if (slot.busy) {
		slot.cancel();
		stale = true;
	}
	say("timing", "");
	clearPulse();
	say("feedback", reason);
	if (!preview.hasAttribute("src")) say("state", "镜头已关闭");
	render();
}
button("quiet").onclick = () => {
	stop("镜头已关闭，不再自动发送。想继续时再开启同行。");
	if (stale) void sync();
};
button("walk").onclick = async () => {
	if (camera.active) {
		stop("已停止。已传出的内容无法撤回。");
		if (stale) await sync();
		return;
	}
	if (!isSecureContext || !navigator.mediaDevices?.getUserMedia) {
		error("需要可信 HTTPS 或本机浏览器。仍可以手拍和选图。");
		return;
	}
	const selected = walk.profiles.find(p => p.id === profileSelect.value);
	const chosen: CompanionModeID = companionSelect.value === "quiet" ? "quiet" : "natural";
	if (!selected || reserved || exhausted || phase !== "room" || mode !== "live") return;
	if (!confirm(consent(selected, walk.first_delay_ms, chosen)) || document.hidden) return;
	profile = selected;
	companion = chosen;
	companionRun = requestID();
	release();
	error("");
	say("state", `${names[profile.id]}同行 · 镜头准备中`);
	say("feedback", "可随时停止，或停止后手拍。");
	try {
		const started = camera.start(profile, walk.first_delay_ms);
		render();
		await started;
	} catch (e) {
		stop("可以改用手拍或相册。");
		error(e);
	} finally {
		render();
	}
};
function ended(snapshot: Pick<Snapshot, "recap">) {
	phase = "ending";
	stale = false;
	el("recap").replaceChildren();
	for (const item of snapshot.recap ?? []) {
		paragraph("recap", item.detail);
		if (item.line) paragraph("recap", `林遥：${item.line}`);
	}
	render();
}
async function sync(transferError = "") {
	if (slot.busy) return;
	const synced = await run(
		(signal) => request<Snapshot>("session", token, undefined, signal),
		(snapshot) => {
			stale = false;
			if (snapshot.status === "ended") {
				closeLocal();
				ended(snapshot);
				return;
			}
			if (snapshot.version !== version) {
				draft = undefined;
				text.value = "";
				if (!camera.active) say("state", "已同步 · 请查看最近对话");
				const recent = snapshot.turns ?? [];
				const last = [...recent].reverse().find(t => t.line);
				if (last?.line) say("line", last.line);
				show("previous", recent.at(-1)?.line === null);
			}
			turns = snapshot.turns ?? [];
			version = snapshot.version;
			syncServerClock(snapshot.server_now_ms, snapshot.time_zone);
			setWish(snapshot.pending_wish);
			updateBudget(snapshot.remaining_calls);
			const syncedMessage = transferError ? `${feedback.failure}。记录已同步，未自动重发。` : "记录已同步，未自动重发。";
			say("feedback", reserved ? feedback.manual_reserve : syncedMessage);
			if (transferError && !reserved && !exhausted) error(transferError);
		},
	);
	if (synced && phase === "room") settleBudget();
}
button("sync").onclick = () => sync();
function closeLocal() {
	phase = "closing";
	stop("");
	release();
	turns = [];
	setWish(null);
	text.value = "";
	say("line", "");
	el("log").replaceChildren();
	el("recap").replaceChildren();
	render();
}
button("finish").onclick = async () => {
	closeLocal();
	say("error", "正在结束…");
	try {
		const r = await request<Snapshot>("session/end", token, {});
		error("");
		ended(r);
	} catch {
		error("未确认结束，请同步记录或清除。");
		phase = "room";
		stale = true;
		render();
	}
};
async function clear() {
	if (!confirm("删除服务器上的本局对话和图片？其他会话不会被删除。")) return;
	closeLocal();
	show("clear", false);
	say("error", "正在清除…");
	try {
		await request("session", token, null);
	} catch {
		phase = "ending";
		render();
		error("未确认删除，服务器可能仍保留本局归档。请重试清除。");
		return;
	}
	token = "";
	location.reload();
}
button("clear").onclick = clear;
button("again").onclick = () => location.reload();
function hide() {
	if (phase === "room" && (camera.active || slot.busy || processing))
		stop("已暂停。已传出的内容无法撤回。");
}
window.addEventListener("pagehide", hide);
document.addEventListener("visibilitychange", () => {
	if (document.hidden) hide();
	else if (stale && phase === "room") void sync();
});
void init();
