import express from 'express';
import bcrypt from 'bcryptjs';
import { createHash, randomBytes, randomUUID } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { pool, transaction } from './db.js';
import { PROMPTS, makeNoteDraft } from './domain.js';

const app = express();
const root = path.dirname(fileURLToPath(import.meta.url));
const port = Number(process.env.PORT || 8765);
const host = process.env.HOST || '0.0.0.0';
const sessionMs = Math.max(1, Number(process.env.SESSION_DAYS || 14)) * 86400_000;
const cookieName = 'jianzhi_session';
const hashToken = token => createHash('sha256').update(token).digest('hex');
const parseJson = value => typeof value === 'string' ? JSON.parse(value) : value;
const safeUser = row => ({ id: row.id, username: row.username, name: row.display_name });
const jsonObject = value => JSON.stringify(value ?? {});

app.disable('x-powered-by');
app.use(express.json({ limit: '32kb' }));
app.use((req, res, next) => {
  if (req.path.startsWith('/api/') && ['POST', 'PUT', 'PATCH', 'DELETE'].includes(req.method)) {
    const origin = req.get('origin');
    if (origin && origin !== `${req.protocol}://${req.get('host')}`) return res.status(403).json({ error: '跨来源请求被拒绝。' });
  }
  next();
});

function setSessionCookie(res, token) {
  res.cookie(cookieName, token, {
    httpOnly: true,
    sameSite: 'strict',
    secure: process.env.COOKIE_SECURE === 'true',
    path: '/',
    maxAge: sessionMs
  });
}
function clearSessionCookie(res) {
  res.clearCookie(cookieName, { httpOnly: true, sameSite: 'strict', secure: process.env.COOKIE_SECURE === 'true', path: '/' });
}
async function createSession(userId, res) {
  const token = randomBytes(32).toString('base64url');
  await pool.execute('INSERT INTO sessions (id,user_id,token_hash,expires_at) VALUES (?,?,?,DATE_ADD(UTC_TIMESTAMP(3), INTERVAL ? SECOND))', [randomUUID(), userId, hashToken(token), Math.floor(sessionMs / 1000)]);
  setSessionCookie(res, token);
  return token;
}
async function auth(req, res, next) {
  try {
    const token = req.cookies?.[cookieName] || cookieFromHeader(req.headers.cookie, cookieName);
    if (!token) return res.status(401).json({ error: '请先登录。' });
    const [rows] = await pool.execute('SELECT u.id,u.username,u.display_name FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=? AND s.expires_at>UTC_TIMESTAMP(3) LIMIT 1', [hashToken(token)]);
    if (!rows.length) return res.status(401).json({ error: '登录状态已过期，请重新登录。' });
    req.user = safeUser(rows[0]);
    next();
  } catch (error) { next(error); }
}
function cookieFromHeader(header = '', key) {
  const part = header.split(';').map(value => value.trim()).find(value => value.startsWith(`${key}=`));
  return part ? decodeURIComponent(part.slice(key.length + 1)) : null;
}
function validateText(value, min, max, label) {
  if (typeof value !== 'string') throw httpError(400, `${label}格式不正确。`);
  const clean = value.trim();
  if (clean.length < min || clean.length > max) throw httpError(400, `${label}长度需为 ${min}–${max} 个字符。`);
  return clean;
}
function httpError(status, message) { return Object.assign(new Error(message), { status }); }
async function blocked(a, b, executor = pool) {
  const [rows] = await executor.execute('SELECT 1 FROM blocks WHERE (owner_id=? AND target_id=?) OR (owner_id=? AND target_id=?) LIMIT 1', [a, b, b, a]);
  return rows.length > 0;
}
async function visibleProfile(userId, viewerId, active = false, executor = pool) {
  const [rows] = await executor.execute('SELECT preferences FROM profiles WHERE user_id=?', [userId]);
  if (!rows.length) return {};
  const preferences = parseJson(rows[0].preferences);
  if (userId === viewerId) return preferences;
  const allowed = active ? new Set(['互动后', '互选后']) : new Set(['互动后']);
  return Object.fromEntries(Object.entries(preferences).filter(([, field]) => allowed.has(field?.visibility)));
}
async function pairConnection(a, b, executor = pool, lock = false) {
  const low = [a, b].sort()[0], high = [a, b].sort()[1];
  const [rows] = await executor.execute(`SELECT * FROM connections WHERE user_a=? AND user_b=? AND status IN ('invited','negotiating','active') LIMIT 1${lock ? ' FOR UPDATE' : ''}`, [low, high]);
  return rows[0] || null;
}
async function currentTerms(connectionId, version, executor = pool) {
  if (!version) return null;
  const [rows] = await executor.execute('SELECT terms,version FROM agreements WHERE connection_id=? AND version=?', [connectionId, version]);
  return rows.length ? { version: rows[0].version, terms: parseJson(rows[0].terms) } : null;
}
async function agreementFor(connectionId, version, executor = pool) {
  const [rows] = await executor.execute('SELECT version,terms,proposed_by,confirmed_by_a_at,confirmed_by_b_at FROM agreements WHERE connection_id=? AND version=?', [connectionId, version]);
  if (!rows.length) return null;
  const row = rows[0];
  return { version: row.version, terms: parseJson(row.terms), proposedBy: row.proposed_by, confirmed: [row.confirmed_by_a_at && row.user_a, row.confirmed_by_b_at && row.user_b].filter(Boolean) };
}
function connectionMember(row, userId) { return row && (row.user_a === userId || row.user_b === userId); }
function otherMember(row, userId) { return row.user_a === userId ? row.user_b : row.user_a; }
async function getConnection(connectionId, userId, executor = pool, lock = false) {
  const [rows] = await executor.execute(`SELECT * FROM connections WHERE id=?${lock ? ' FOR UPDATE' : ''}`, [connectionId]);
  const row = rows[0];
  if (!row || !connectionMember(row, userId)) throw httpError(404, '找不到这段往来。');
  if (await blocked(row.user_a, row.user_b, executor)) throw httpError(403, '此往来已不可访问。');
  return row;
}
async function activeConnectionFor(userId, executor = pool) {
  const [rows] = await executor.execute("SELECT id FROM connections WHERE status='active' AND (user_a=? OR user_b=?) LIMIT 1", [userId, userId]);
  return rows[0] || null;
}
async function lockUsers(connection, userIds) {
  const sorted = [...new Set(userIds)].sort();
  await connection.execute(`SELECT id FROM users WHERE id IN (${sorted.map(() => '?').join(',')}) ORDER BY id FOR UPDATE`, sorted);
}
async function exclusivityConflict(userIds, connectionId, executor) {
  for (const userId of userIds) {
    const [rows] = await executor.execute("SELECT id FROM connections WHERE status='active' AND (user_a=? OR user_b=?) AND id<>? FOR UPDATE", [userId, userId, connectionId]);
    if (rows.length) return true;
  }
  return false;
}
function serializeConnection(row, members, proposal, agreement, messages = []) {
  return {
    id: row.id, members, status: row.status, inviter: row.inviter_id, invitee: row.invitee_id,
    sourceStoryId: row.source_story_id, sourceStoryTitle: row.source_story_title,
    invitation: row.invitation, createdAt: row.created_at, activeVersion: row.active_version,
    endedAt: row.ended_at, endReason: row.end_reason || null, endedBy: row.ended_by || null,
    proposal, agreement, messages
  };
}
async function connectionsFor(userId) {
  const [rows] = await pool.execute('SELECT * FROM connections WHERE user_a=? OR user_b=? ORDER BY created_at DESC', [userId, userId]);
  const result = [];
  for (const row of rows) {
    const other = otherMember(row, userId);
    if (await blocked(userId, other)) continue;
    const proposalResult = row.proposed_version ? await pool.execute('SELECT version,terms,proposed_by,confirmed_by_a_at,confirmed_by_b_at FROM agreements WHERE connection_id=? AND version=?', [row.id, row.proposed_version]) : [[], []];
    const proposalRow = proposalResult[0][0] || null;
    let proposal = null;
    if (proposalRow) proposal = { version: proposalRow.version, terms: parseJson(proposalRow.terms), proposedBy: proposalRow.proposed_by, confirmed: [[row.user_a, proposalRow.confirmed_by_a_at], [row.user_b, proposalRow.confirmed_by_b_at]].filter(([, at]) => at).map(([id]) => id) };
    const agreement = row.active_version ? await currentTerms(row.id, row.active_version) : null;
    const [messages] = row.status === 'active' ? await pool.execute('SELECT id,sender_id,body,created_at FROM messages WHERE connection_id=? ORDER BY created_at', [row.id]) : [[]];
    const active = row.status === 'active' || Boolean(agreement);
    const otherProfile = await visibleProfile(other, userId, active);
    const [otherRows] = await pool.execute('SELECT display_name FROM users WHERE id=?', [other]);
    result.push({ ...serializeConnection(row, [row.user_a, row.user_b], proposal, agreement, messages.map(m => ({ id: m.id, from: m.sender_id, body: m.body, at: m.created_at }))), otherName: otherRows[0]?.display_name || '一位来信人', otherProfile });
  }
  return result;
}

app.get('/api/health', async (req, res, next) => {
  try { await pool.query('SELECT 1'); res.json({ ok: true }); } catch (error) { next(error); }
});
app.post('/api/auth/register', async (req, res, next) => {
  try {
    const username = validateText(req.body.username, 3, 32, '用户名').toLowerCase();
    if (!/^[a-z0-9_]+$/.test(username)) throw httpError(400, '用户名只能由英文字母、数字和下划线组成。');
    const password = validateText(req.body.password, 10, 72, '密码');
    const displayName = validateText(req.body.name, 1, 40, '昵称');
    if (req.body.adult !== true) throw httpError(400, '请确认你已年满 18 周岁。');
    const id = randomUUID(), passwordHash = await bcrypt.hash(password, 12);
    await transaction(async connection => {
      await connection.execute('INSERT INTO users (id,username,display_name,password_hash,adult_confirmed_at) VALUES (?,?,?,?,UTC_TIMESTAMP(3))', [id, username, displayName, passwordHash]);
      await connection.execute('INSERT INTO profiles (user_id,preferences,note_inputs) VALUES (?,?,?)', [id, jsonObject({}), jsonObject({})]);
    });
    await createSession(id, res);
    res.status(201).json({ user: { id, username, name: displayName } });
  } catch (error) { next(error.code === 'ER_DUP_ENTRY' ? httpError(409, '用户名已被使用。') : error); }
});
app.post('/api/auth/login', async (req, res, next) => {
  try {
    const username = validateText(req.body.username, 3, 32, '用户名').toLowerCase();
    const password = validateText(req.body.password, 1, 72, '密码');
    const [rows] = await pool.execute('SELECT id,username,display_name,password_hash FROM users WHERE username=? LIMIT 1', [username]);
    const row = rows[0];
    if (!row || !(await bcrypt.compare(password, row.password_hash))) throw httpError(401, '用户名或密码不正确。');
    await createSession(row.id, res);
    res.json({ user: safeUser(row) });
  } catch (error) { next(error); }
});
app.post('/api/auth/logout', async (req, res, next) => {
  try {
    const token = cookieFromHeader(req.headers.cookie, cookieName);
    if (token) await pool.execute('DELETE FROM sessions WHERE token_hash=?', [hashToken(token)]);
    clearSessionCookie(res);
    res.json({ ok: true });
  } catch (error) { next(error); }
});
app.get('/api/auth/me', auth, (req, res) => res.json({ user: req.user }));

app.get('/api/bootstrap', auth, async (req, res, next) => {
  try {
    const user = req.user;
    const [profileRows] = await pool.execute('SELECT preferences,note_inputs FROM profiles WHERE user_id=?', [user.id]);
    const profile = profileRows[0] || { preferences: {}, note_inputs: {} };
    const [stories] = await pool.execute(`SELECT s.id,s.author_id,s.prompt_index,s.title,s.body,s.alias,s.created_at,u.display_name FROM stories s JOIN users u ON u.id=s.author_id WHERE s.deleted_at IS NULL ORDER BY s.created_at DESC LIMIT 100`);
    const visibleStories = [];
    for (const story of stories) if (!await blocked(user.id, story.author_id)) visibleStories.push({ id: story.id, author: story.author_id, prompt: story.prompt_index, title: story.title, body: story.body, alias: story.alias, seeded: false, deleted: false, createdAt: story.created_at, authorName: story.alias === '昵称' ? story.display_name : null });
    const [responseRows] = await pool.execute('SELECT r.id,r.story_id,r.user_id,r.quote,r.body,r.created_at,s.author_id FROM responses r JOIN stories s ON s.id=r.story_id WHERE s.deleted_at IS NULL AND (s.author_id=? OR r.user_id=?) ORDER BY r.created_at', [user.id, user.id]);
    const responses = [];
    for (const response of responseRows) if (!await blocked(user.id, response.author_id) && !await blocked(user.id, response.user_id)) responses.push(response);
    const [reactions] = await pool.execute('SELECT story_id,user_id,type FROM reactions WHERE user_id=?', [user.id]);
    const [notes] = await pool.execute('SELECT body,version FROM notes WHERE user_id=?', [user.id]);
    const [shares] = await pool.execute('SELECT ns.id,ns.connection_id,ns.user_id,ns.body,ns.note_version,ns.created_at,c.user_a,c.user_b,u.display_name FROM note_shares ns JOIN connections c ON c.id=ns.connection_id JOIN users u ON u.id=ns.user_id WHERE ns.revoked_at IS NULL AND c.status="active" AND (c.user_a=? OR c.user_b=?)', [user.id, user.id]);
    const visibleShares = [];
    for (const share of shares) if (!await blocked(share.user_id, user.id)) visibleShares.push({ id: share.id, connectionId: share.connection_id, userId: share.user_id, target: share.user_id === user.id ? (share.user_a === user.id ? share.user_b : share.user_a) : user.id, body: share.body, noteVersion: share.note_version, sharedAt: share.created_at, userName: share.display_name });
    const connections = await connectionsFor(user.id);
    const [blocks] = await pool.execute('SELECT owner_id,target_id,created_at FROM blocks WHERE owner_id=?', [user.id]);
    const [reports] = await pool.execute('SELECT id,target_type,target_id,reason,status,created_at FROM reports WHERE reporter_id=? ORDER BY created_at DESC', [user.id]);
    const ownPreferences = parseJson(profile.preferences);
    const ownNoteInputs = parseJson(profile.note_inputs);
    res.json({ user, prompts: PROMPTS, profile: { name: user.name, preferences: ownPreferences, noteInputs: ownNoteInputs }, stories: visibleStories, responses: responses.map(r => ({ id: r.id, storyId: r.story_id, userId: r.user_id, quote: r.quote, body: r.body, createdAt: r.created_at })), reactions: reactions.map(r => ({ storyId: r.story_id, userId: r.user_id, type: r.type })), connections, notes: notes.length ? [{ userId: user.id, body: notes[0].body, version: notes[0].version }] : [], shares: visibleShares, blocks: blocks.map(b => ({ id: `${b.owner_id}:${b.target_id}`, owner: b.owner_id, target: b.target_id, createdAt: b.created_at })), reports: reports.map(r => ({ id: r.id, reporter: user.id, kind: r.target_type, targetId: r.target_id, reason: r.reason, createdAt: r.created_at, status: r.status })) });
  } catch (error) { next(error); }
});

app.get('/api/users/:id/profile', auth, async (req, res, next) => {
  try {
    if (await blocked(req.user.id, req.params.id)) throw httpError(403, '此资料不可访问。');
    if (req.user.id !== req.params.id) {
      const [connections] = await pool.execute("SELECT status FROM connections WHERE ((user_a=? AND user_b=?) OR (user_a=? AND user_b=?)) AND status IN ('negotiating','active') LIMIT 1", [req.user.id, req.params.id, req.params.id, req.user.id]);
      if (!connections.length) throw httpError(403, '尚未互选，不能查看对方的关系偏好。');
    }
    const [rows] = await pool.execute('SELECT user_id,preferences FROM profiles WHERE user_id=?', [req.params.id]);
    if (!rows.length) throw httpError(404, '找不到用户资料。');
    const active = req.user.id === req.params.id || Boolean((await pool.execute("SELECT id FROM connections WHERE ((user_a=? AND user_b=?) OR (user_a=? AND user_b=?)) AND status='active' LIMIT 1", [req.user.id, req.params.id, req.params.id, req.user.id]))[0].length);
    res.json({ preferences: await visibleProfile(req.params.id, req.user.id, active) });
  } catch (error) { next(error); }
});
app.put('/api/profile', auth, async (req, res, next) => {
  try {
    const displayName = validateText(req.body.name, 1, 40, '昵称');
    const preferences = req.body.preferences && typeof req.body.preferences === 'object' && !Array.isArray(req.body.preferences) ? req.body.preferences : {};
    const noteInputs = req.body.noteInputs && typeof req.body.noteInputs === 'object' && !Array.isArray(req.body.noteInputs) ? req.body.noteInputs : {};
    for (const field of Object.values(preferences)) if (!field || typeof field.value !== 'string' || !['仅自己', '互动后', '互选后'].includes(field.visibility)) throw httpError(400, '关系偏好格式不正确。');
    await transaction(async connection => {
      await connection.execute('UPDATE users SET display_name=? WHERE id=?', [displayName, req.user.id]);
      await connection.execute('UPDATE profiles SET preferences=?,note_inputs=? WHERE user_id=?', [jsonObject(preferences), jsonObject(noteInputs), req.user.id]);
    });
    res.json({ ok: true });
  } catch (error) { next(error); }
});

app.post('/api/stories', auth, async (req, res, next) => {
  try {
    const title = validateText(req.body.title, 1, 120, '标题');
    const body = validateText(req.body.body, 20, 5000, '故事');
    const prompt = Number(req.body.prompt);
    if (!Number.isInteger(prompt) || prompt < 0 || prompt >= PROMPTS.length) throw httpError(400, '请选择一个有效问题。');
    const alias = req.body.alias === '昵称' ? '昵称' : '匿名来信';
    const id = randomUUID();
    await pool.execute('INSERT INTO stories (id,author_id,prompt_index,title,body,alias) VALUES (?,?,?,?,?,?)', [id, req.user.id, prompt, title, body, alias]);
    res.status(201).json({ id });
  } catch (error) { next(error); }
});
app.delete('/api/stories/:id', auth, async (req, res, next) => {
  try {
    const [result] = await pool.execute('UPDATE stories SET deleted_at=UTC_TIMESTAMP(3) WHERE id=? AND author_id=? AND deleted_at IS NULL', [req.params.id, req.user.id]);
    if (!result.affectedRows) throw httpError(404, '找不到这封信。');
    await pool.execute("UPDATE connections SET status='ended',ended_at=UTC_TIMESTAMP(3),end_reason='story_deleted',ended_by=? WHERE source_story_id=? AND status IN ('invited','negotiating')", [req.user.id, req.params.id]);
    res.json({ ok: true });
  } catch (error) { next(error); }
});
app.post('/api/stories/:id/responses', auth, async (req, res, next) => {
  try {
    const body = validateText(req.body.body, 8, 5000, '回应');
    const quote = typeof req.body.quote === 'string' ? req.body.quote.trim().slice(0, 500) : '';
    const [stories] = await pool.execute('SELECT author_id FROM stories WHERE id=? AND deleted_at IS NULL', [req.params.id]);
    if (!stories.length) throw httpError(404, '找不到这封信。');
    if (stories[0].author_id === req.user.id) throw httpError(400, '不能回应自己的来信。');
    if (await blocked(req.user.id, stories[0].author_id)) throw httpError(403, '这封来信不可访问。');
    await pool.execute('INSERT INTO responses (id,story_id,user_id,quote,body) VALUES (?,?,?,?,?)', [randomUUID(), req.params.id, req.user.id, quote, body]);
    res.status(201).json({ ok: true });
  } catch (error) { next(error.code === 'ER_DUP_ENTRY' ? httpError(409, '你已经回应过这封信。') : error); }
});
app.put('/api/stories/:id/reactions/:type', auth, async (req, res, next) => {
  try {
    if (!['saved', 'understood'].includes(req.params.type)) throw httpError(400, '不支持的回应标记。');
    const [stories] = await pool.execute('SELECT author_id FROM stories WHERE id=? AND deleted_at IS NULL', [req.params.id]);
    if (!stories.length || stories[0].author_id === req.user.id) throw httpError(404, '找不到这封信。');
    const [existing] = await pool.execute('SELECT 1 FROM reactions WHERE user_id=? AND story_id=? AND type=?', [req.user.id, req.params.id, req.params.type]);
    if (existing.length) await pool.execute('DELETE FROM reactions WHERE user_id=? AND story_id=? AND type=?', [req.user.id, req.params.id, req.params.type]);
    else await pool.execute('INSERT INTO reactions (user_id,story_id,type) VALUES (?,?,?)', [req.user.id, req.params.id, req.params.type]);
    res.json({ active: !existing.length });
  } catch (error) { next(error); }
});

app.post('/api/connections', auth, async (req, res, next) => {
  try {
    const storyId = validateText(req.body.storyId, 1, 36, '故事 ID');
    const invitation = validateText(req.body.invitation, 1, 240, '邀请内容');
    const [rows] = await pool.execute('SELECT id,author_id,title FROM stories WHERE id=? AND deleted_at IS NULL', [storyId]);
    if (!rows.length) throw httpError(404, '找不到这封信。');
    if (rows[0].author_id === req.user.id && !req.body.targetUserId) throw httpError(400, '查看回应后选择一位回应者发出邀请。');
    if (rows[0].author_id !== req.user.id && req.body.targetUserId) throw httpError(403, '只有来信作者可以邀请回应者。');
    const story = rows[0];
    let target = story.author_id;
    if (req.body.targetUserId) {
      const [reply] = await pool.execute('SELECT id FROM responses WHERE story_id=? AND user_id=?', [storyId, req.body.targetUserId]);
      if (!reply.length) throw httpError(404, '找不到这位用户对来信的回应。');
      target = req.body.targetUserId;
    } else {
      const [reply] = await pool.execute('SELECT id FROM responses WHERE story_id=? AND user_id=?', [storyId, req.user.id]);
      if (!reply.length) throw httpError(400, '先回应这封信，再决定是否继续认识。');
    }
    if (await blocked(req.user.id, target)) throw httpError(403, '无法向此用户发出邀请。');
    const pair = [req.user.id, target].sort();
    const id = randomUUID();
    await transaction(async connection => {
      await lockUsers(connection, pair);
      if (await activeConnectionFor(req.user.id, connection)) throw httpError(409, '你正在一段关系中，先结束现有关系再邀请他人。');
      if (await activeConnectionFor(target, connection)) throw httpError(409, '对方正在一段关系中，暂时无法邀请。');
      await connection.execute('INSERT INTO connections (id,user_a,user_b,source_story_id,source_story_title,inviter_id,invitee_id,invitation) VALUES (?,?,?,?,?,?,?,?)', [id, pair[0], pair[1], story.id, story.title, req.user.id, target, invitation]);
    });
    res.status(201).json({ id });
  } catch (error) { next(error.code === 'ER_DUP_ENTRY' ? httpError(409, '你们已有待处理或进行中的往来。') : error); }
});
app.post('/api/connections/:id/accept', auth, async (req, res, next) => {
  // Neither side may enter a new connection while already active with someone else.
  try {
    const terms = normalizeTerms(req.body.terms);
    await transaction(async connection => {
      const row = await getConnection(req.params.id, req.user.id, connection, true);
      if (row.status !== 'invited' || row.invitee_id !== req.user.id) throw httpError(409, '邀请状态已变化。');
      await lockUsers(connection, [row.user_a, row.user_b]);
      if (await activeConnectionFor(req.user.id, connection)) throw httpError(409, '你正在一段关系中，先结束现有关系再接受新的邀请。');
      if (await activeConnectionFor(otherMember(row, req.user.id), connection)) throw httpError(409, '对方正在一段关系中，暂时无法继续。');
      const [existing] = await connection.execute('SELECT version FROM agreements WHERE connection_id=? ORDER BY version DESC LIMIT 1', [row.id]);
      const version = (existing[0]?.version || 0) + 1;
      await connection.execute("INSERT INTO agreements (connection_id,version,terms,proposed_by) VALUES (?,?,?,?)", [row.id, version, jsonObject(terms), req.user.id]);
      await connection.execute("UPDATE connections SET status='negotiating',proposed_version=? WHERE id=?", [version, row.id]);
    });
    res.json({ ok: true });
  } catch (error) { next(error); }
});
function normalizeTerms(input) {
  if (!input || typeof input !== 'object') throw httpError(400, '约定内容格式不正确。');
  return { intention: validateText(input.intention, 1, 120, '关系意图'), exclusive: input.exclusive === true, contact: validateText(input.contact, 1, 1000, '联系节奏'), privateBoundary: validateText(input.privateBoundary, 1, 1000, '私聊边界'), exit: validateText(input.exit, 1, 500, '退出方式') };
}
app.put('/api/connections/:id/proposal', auth, async (req, res, next) => {
  try {
    const terms = normalizeTerms(req.body.terms);
    await transaction(async connection => {
      const row = await getConnection(req.params.id, req.user.id, connection, true);
      if (!['active', 'negotiating'].includes(row.status)) throw httpError(409, '当前关系不能修改约定。');
      const [latest] = await connection.execute('SELECT version FROM agreements WHERE connection_id=? ORDER BY version DESC LIMIT 1', [row.id]);
      const version = (latest[0]?.version || 0) + 1;
      await connection.execute('INSERT INTO agreements (connection_id,version,terms,proposed_by) VALUES (?,?,?,?)', [row.id, version, jsonObject(terms), req.user.id]);
      await connection.execute('UPDATE connections SET status=IF(status=\'active\',\'negotiating\',status),proposed_version=? WHERE id=?', [version, row.id]);
    });
    res.json({ ok: true });
  } catch (error) { next(error); }
});
app.post('/api/connections/:id/confirm', auth, async (req, res, next) => {
  // Exclusive terms are re-checked on activation below; invitations and acceptance are already blocked while either side has an active connection.
  try {
    const outcome = await transaction(async connection => {
      const row = await getConnection(req.params.id, req.user.id, connection, true);
      if (row.status !== 'negotiating' || !row.proposed_version) throw httpError(409, '当前没有待确认约定。');
      const [rows] = await connection.execute('SELECT version,terms,proposed_by,confirmed_by_a_at,confirmed_by_b_at FROM agreements WHERE connection_id=? AND version=? FOR UPDATE', [row.id, row.proposed_version]);
      const proposal = rows[0];
      if (!proposal) throw httpError(409, '找不到待确认约定。');
      const confirmColumn = req.user.id === row.user_a ? 'confirmed_by_a_at' : 'confirmed_by_b_at';
      if (proposal[confirmColumn]) throw httpError(409, '你已经确认了这一版。');
      const [updated] = await connection.execute(`UPDATE agreements SET ${confirmColumn}=UTC_TIMESTAMP(3) WHERE connection_id=? AND version=? AND ${confirmColumn} IS NULL`, [row.id, proposal.version]);
      if (!updated.affectedRows) throw httpError(409, '这一版约定已变化。');
      const otherConfirmed = req.user.id === row.user_a ? proposal.confirmed_by_b_at : proposal.confirmed_by_a_at;
      if (!otherConfirmed) return { active: false };
      const terms = parseJson(proposal.terms);
      if (terms.exclusive && await exclusivityConflict([row.user_a, row.user_b], row.id, connection)) {
        await connection.execute(`UPDATE agreements SET ${confirmColumn}=NULL WHERE connection_id=? AND version=?`, [row.id, proposal.version]);
        throw httpError(409, '该约定与现有平台内排他约定冲突，暂时无法生效。');
      }
      await connection.execute("UPDATE connections SET status='active',active_version=?,proposed_version=NULL WHERE id=?", [proposal.version, row.id]);
      await connection.execute("UPDATE connections SET status='ended',proposed_version=NULL,ended_at=UTC_TIMESTAMP(3),end_reason='partner_active',ended_by=? WHERE id<>? AND status IN ('invited','negotiating') AND (user_a IN (?,?) OR user_b IN (?,?))", [req.user.id, row.id, row.user_a, row.user_b, row.user_a, row.user_b]);
      return { active: true };
    });
    res.json(outcome);
  } catch (error) { next(error); }
});
app.post('/api/connections/:id/decline', auth, async (req, res, next) => {
  try {
    await transaction(async connection => {
      const row = await getConnection(req.params.id, req.user.id, connection, true);
      if (row.status !== 'invited' || row.invitee_id !== req.user.id) throw httpError(409, '邀请状态已变化。');
      await connection.execute("UPDATE connections SET status='declined',ended_at=UTC_TIMESTAMP(3),end_reason='declined',ended_by=? WHERE id=?", [req.user.id, row.id]);
    });
    res.json({ ok: true });
  } catch (error) { next(error); }
});
app.post('/api/connections/:id/withdraw', auth, async (req, res, next) => {
  try {
    await transaction(async connection => {
      const row = await getConnection(req.params.id, req.user.id, connection, true);
      if (row.status !== 'invited' || row.inviter_id !== req.user.id) throw httpError(409, '邀请状态已变化。');
      await connection.execute("UPDATE connections SET status='ended',proposed_version=NULL,ended_at=UTC_TIMESTAMP(3),end_reason='withdrawn',ended_by=? WHERE id=?", [req.user.id, row.id]);
    });
    res.json({ ok: true });
  } catch (error) { next(error); }
});
app.post('/api/connections/:id/messages', auth, async (req, res, next) => {
  try {
    const body = validateText(req.body.body, 1, 5000, '消息');
    await transaction(async connection => {
      const row = await getConnection(req.params.id, req.user.id, connection, true);
      if (row.status === 'ended' || row.status === 'declined') throw httpError(409, '这段关系已结束。');
      if (!row.active_version) throw httpError(403, '双方确认约定后才能聊天。');
      const id = randomUUID();
      await connection.execute('INSERT INTO messages (id,connection_id,sender_id,body) VALUES (?,?,?,?)', [id, row.id, req.user.id, body]);
    });
    res.status(201).json({ ok: true });
  } catch (error) { next(error); }
});
app.post('/api/connections/:id/end', auth, async (req, res, next) => {
  try {
    await transaction(async connection => {
      const row = await getConnection(req.params.id, req.user.id, connection, true);
      if (['ended', 'declined'].includes(row.status)) throw httpError(409, '关系已经结束。');
      await connection.execute("UPDATE connections SET status='ended',proposed_version=NULL,ended_at=UTC_TIMESTAMP(3),end_reason='ended_by_user',ended_by=? WHERE id=?", [req.user.id, row.id]);
      await connection.execute('DELETE FROM messages WHERE connection_id=?', [row.id]);
      await connection.execute('UPDATE note_shares SET revoked_at=UTC_TIMESTAMP(3) WHERE connection_id=? AND revoked_at IS NULL', [row.id]);
    });
    res.json({ ok: true });
  } catch (error) { next(error); }
});
app.post('/api/blocks/:targetId', auth, async (req, res, next) => {
  try {
    if (req.params.targetId === req.user.id) throw httpError(400, '不能屏蔽自己。');
    await transaction(async connection => {
      await connection.execute('INSERT IGNORE INTO blocks (owner_id,target_id) VALUES (?,?)', [req.user.id, req.params.targetId]);
      const [rows] = await connection.execute("SELECT id FROM connections WHERE status IN ('invited','negotiating','active') AND ((user_a=? AND user_b=?) OR (user_a=? AND user_b=?)) FOR UPDATE", [req.user.id, req.params.targetId, req.params.targetId, req.user.id]);
      for (const row of rows) {
        await connection.execute("UPDATE connections SET status='ended',proposed_version=NULL,ended_at=UTC_TIMESTAMP(3),end_reason='blocked',ended_by=? WHERE id=?", [req.user.id, row.id]);
        await connection.execute('DELETE FROM messages WHERE connection_id=?', [row.id]);
        await connection.execute('UPDATE note_shares SET revoked_at=UTC_TIMESTAMP(3) WHERE connection_id=? AND revoked_at IS NULL', [row.id]);
      }
    });
    res.json({ ok: true });
  } catch (error) { next(error); }
});
app.delete('/api/blocks/:targetId', auth, async (req, res, next) => {
  try { await pool.execute('DELETE FROM blocks WHERE owner_id=? AND target_id=?', [req.user.id, req.params.targetId]); res.json({ ok: true }); } catch (error) { next(error); }
});
app.delete('/api/account', auth, async (req, res, next) => {
  try {
    await transaction(async connection => {
      await connection.execute('DELETE FROM sessions WHERE user_id=?', [req.user.id]);
      const [rows] = await connection.execute("SELECT id,user_a,user_b FROM connections WHERE (user_a=? OR user_b=?) AND status IN ('invited','negotiating','active') FOR UPDATE", [req.user.id, req.user.id]);
      for (const row of rows) {
        await connection.execute("UPDATE connections SET status='ended',proposed_version=NULL,ended_at=UTC_TIMESTAMP(3),end_reason='account_deleted',ended_by=? WHERE id=?", [req.user.id, row.id]);
        await connection.execute('DELETE FROM messages WHERE connection_id=?', [row.id]);
        await connection.execute('UPDATE note_shares SET revoked_at=UTC_TIMESTAMP(3) WHERE connection_id=? AND revoked_at IS NULL', [row.id]);
      }
      await connection.execute('DELETE FROM users WHERE id=?', [req.user.id]);
    });
    clearSessionCookie(res);
    res.json({ ok: true });
  } catch (error) { next(error); }
});
app.post('/api/reports', auth, async (req, res, next) => {
  try {
    const allowedTypes = new Set(['story', 'response', 'connection', 'user', 'message']);
    const allowedReasons = new Set(['harassment', 'threat', 'self-harm', 'minor', 'privacy', 'other']);
    if (!allowedTypes.has(req.body.targetType) || !allowedReasons.has(req.body.reason)) throw httpError(400, '举报内容格式不正确。');
    const [result] = await pool.execute('INSERT INTO reports (id,reporter_id,target_type,target_id,reason) VALUES (?,?,?,?,?)', [randomUUID(), req.user.id, req.body.targetType, validateText(req.body.targetId, 1, 36, '举报对象'), req.body.reason]);
    res.status(201).json({ ok: true });
  } catch (error) { next(error); }
});
app.post('/api/notes/draft', auth, async (req, res, next) => {
  try {
    const cared = typeof req.body.cared === 'string' ? req.body.cared.trim().slice(0, 500) : '';
    const needs = typeof req.body.needs === 'string' ? req.body.needs.trim().slice(0, 500) : '';
    const draft = makeNoteDraft({ noteInputs: { cared, needs } });
    if (!draft) throw httpError(400, '请先填写至少一条自己的感受。');
    res.json({ draft });
  } catch (error) { next(error); }
});
app.put('/api/notes', auth, async (req, res, next) => {
  try {
    const body = validateText(req.body.body, 1, 3000, '相处说明');
    const [result] = await pool.execute('INSERT INTO notes (user_id,body,version) VALUES (?,?,1) ON DUPLICATE KEY UPDATE body=VALUES(body),version=version+1', [req.user.id, body]);
    const [rows] = await pool.execute('SELECT version FROM notes WHERE user_id=?', [req.user.id]);
    res.json({ version: rows[0].version });
  } catch (error) { next(error); }
});
app.post('/api/connections/:id/shares', auth, async (req, res, next) => {
  try {
    const id = randomUUID();
    await transaction(async connection => {
      const row = await getConnection(req.params.id, req.user.id, connection, true);
      if (row.status !== 'active') throw httpError(403, '只有正在认识的关系可以分享说明。');
      const [notes] = await connection.execute('SELECT body,version FROM notes WHERE user_id=?', [req.user.id]);
      if (!notes.length) throw httpError(400, '请先保存私有相处说明。');
      await connection.execute('INSERT INTO note_shares (id,connection_id,user_id,body,note_version) VALUES (?,?,?,?,?)', [id, row.id, req.user.id, notes[0].body, notes[0].version]);
    });
    res.status(201).json({ id });
  } catch (error) { next(error); }
});
app.delete('/api/shares/:id', auth, async (req, res, next) => {
  try {
    const [result] = await pool.execute('UPDATE note_shares SET revoked_at=UTC_TIMESTAMP(3) WHERE id=? AND user_id=? AND revoked_at IS NULL', [req.params.id, req.user.id]);
    if (!result.affectedRows) throw httpError(404, '找不到可撤回的分享。');
    res.json({ ok: true });
  } catch (error) { next(error); }
});

const publicFiles = new Map([
  ['/', 'index.html'],
  ['/index.html', 'index.html'],
  ['/styles.css', 'styles.css'],
  ['/app.js', 'app.js']
]);
app.use((req, res, next) => {
  if (req.method !== 'GET' && req.method !== 'HEAD') return next();
  const file = publicFiles.get(req.path);
  if (!file) return next();
  res.setHeader('Cache-Control', 'no-cache');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.sendFile(path.join(root, file));
});
app.use((req, res) => res.status(404).json({ error: '没有找到这个地址。' }));
app.use((error, req, res, next) => {
  if (res.headersSent) return next(error);
  const status = Number(error.status) || (error.code === 'ER_DUP_ENTRY' ? 409 : 500);
  if (status >= 500) console.error(error);
  res.status(status).json({ error: status >= 500 ? '服务暂时不可用，请稍后重试。' : error.message });
});

const server = app.listen(port, host, async () => {
  try { await pool.query('SELECT 1'); console.log(`见字服务已启动：http://${host}:${port}`); }
  catch (error) { console.error('MySQL 连接失败：', error.message); process.exitCode = 1; server.close(); }
});
async function shutdown() { server.close(async () => { await pool.end(); process.exit(0); }); }
process.on('SIGINT', shutdown);
process.on('SIGTERM', shutdown);
