import { ApiError, request, requestID, loadArchiveImage } from "./api";
import { beijingTime } from "./time";

const el = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;
const login = el<HTMLElement>("admin-login"), panel = el<HTMLElement>("admin-panel");
const usersBox = el<HTMLElement>("admin-users"), detail = el<HTMLElement>("admin-detail");
let token = "";
function showError(error: unknown) { el("error").textContent = error instanceof Error ? error.message : String(error); }
function adminRequest<T>(path: string) { return request<T>(path, token); }
async function loadUsers() {
	const result = await adminRequest<{ users: { username: string; conversations: number; turns: number; last_active_ms: number }[] }>("admin/users");
	usersBox.replaceChildren();
	if (!result.users.length) usersBox.textContent = "暂无用户归档。";
	for (const user of result.users) {
		const row = document.createElement("section");
		const open = document.createElement("button");
		open.textContent = `${user.username} · ${user.conversations} 个会话 · ${user.turns} 轮 · ${user.last_active_ms ? beijingTime(user.last_active_ms) : "无活动"}`;
		open.onclick = () => void loadConversations(user.username);
		const memories = document.createElement("button");
		memories.textContent = "管理长期记忆";
		memories.onclick = () => void loadMemories(user.username);
		row.append(open, memories);
		if (user.username !== "yeah14") {
			const remove = document.createElement("button"); remove.textContent = "删除该用户全部记录";
			remove.onclick = async () => { if (!confirm(`永久删除 ${user.username} 的全部长期记忆及当前归档中的聊天记录和图片？`)) return; try { await request("admin/delete-user", token, { username: user.username }); await loadUsers(); detail.replaceChildren(); } catch (e) { showError(e); } };
			row.append(remove);
		}
		usersBox.append(row);
	}
}
async function loadMemories(username: string) {
	const path = `admin/memories?username=${encodeURIComponent(username)}`;
	try {
		const { memories } = await adminRequest<{ memories: { detail: string; last_at_ms: number }[] }>(path);
		const heading = document.createElement("h2");
		heading.textContent = `${username} · ${memories.length} 条长期记忆`;
		detail.replaceChildren(heading);
		for (const memory of memories) {
			const p = document.createElement("p");
			p.textContent = `${beijingTime(memory.last_at_ms)} · ${memory.detail}`;
			detail.append(p);
		}
		const clear = document.createElement("button");
		clear.textContent = "清除该用户长期记忆";
		clear.disabled = !memories.length;
		clear.onclick = async () => {
			if (!confirm(`清除 ${username} 的全部长期记忆？聊天和图片不受影响。`)) return;
			try {
				await request(path, token, null);
				detail.textContent = `${username} 的长期记忆已清除。`;
				await loadUsers();
			} catch (e) { showError(e); }
		};
		detail.append(clear);
		detail.scrollIntoView();
	} catch (e) { showError(e); }
}
async function loadConversations(username: string) {
	try {
		const result = await adminRequest<{ conversations: { id: number; started_ms: number; ended_ms: number | null; turns: number }[] }>(`admin/conversations?username=${encodeURIComponent(username)}`);
		detail.replaceChildren();
		for (const conversation of result.conversations) {
			const button = document.createElement("button"); button.textContent = `${beijingTime(conversation.started_ms)} · ${conversation.turns} 轮${conversation.ended_ms ? " · 已结束" : " · 进行中"}`;
			button.onclick = () => void loadHistory(username, conversation.id);
			detail.append(button);
		}
	} catch (e) { showError(e); }
}
async function loadHistory(username: string, id: number) {
	try {
		const result = await adminRequest<{ turns: { at_ms: number; text: string; line: string | null; image_path?: string }[] }>(`admin/history?username=${encodeURIComponent(username)}&conversation=${id}`);
		detail.replaceChildren();
		for (const turn of result.turns) {
			const at = `${beijingTime(turn.at_ms)}（北京时间）　`;
			if (turn.image_path) { const image = document.createElement("img"); void loadArchiveImage(image, `/api/archive/image?username=${encodeURIComponent(username)}&conversation=${id}&file=${encodeURIComponent(turn.image_path.split(/[\\/]/).pop() || "")}`, token).catch(showError); image.alt = "已归档画面"; image.style.maxWidth = "100%"; detail.append(image); }
			if (turn.text) { const p = document.createElement("p"); p.textContent = `${at}${username}：${turn.text}`; detail.append(p); }
			if (turn.line) { const p = document.createElement("p"); p.textContent = `${at}林遥：${turn.line}`; detail.append(p); }
		}
	} catch (e) { showError(e); }
}
el<HTMLFormElement>("admin-form").onsubmit = async (event) => {
	event.preventDefault(); showError("");
	try {
		const id = requestID();
		const response = await fetch("/api/admin/login", { method: "POST", headers: { "Content-Type": "application/json", "X-Request-Id": id }, body: JSON.stringify({ password: el<HTMLInputElement>("admin-password").value }), cache: "no-store" });
		const payload = await response.json(); if (!response.ok) throw new ApiError(payload.message || "登录失败", response.status);
		if (payload.request_id !== id || payload.is_admin !== true) throw new Error("管理员会话校验失败。");
		token = payload.session_token; login.hidden = true; panel.hidden = false; await loadUsers();
	} catch (e) { showError(e); }
};
el("admin-logout").onclick = () => { token = ""; panel.hidden = true; login.hidden = false; el<HTMLInputElement>("admin-password").value = ""; detail.replaceChildren(); };
