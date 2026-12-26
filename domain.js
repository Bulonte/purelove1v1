export const PROMPTS = [
  '一件让你觉得自己被认真放在心上的小事是什么？',
  '你曾经怎样向一个重要的人表达在意？',
  '意见不同时，什么样的回应会让你愿意继续沟通？',
  '约好的事情临时有变时，你希望对方怎么做？'
];

export function pairKey(a, b) { return [a, b].sort().join('::'); }
export function currentAgreement(connection) {
  return connection.agreements.find(item => item.version === connection.activeVersion) || null;
}
export function activeConnectionsFor(state, userId) {
  return state.connections.filter(connection => connection.status === 'active' && connection.members.includes(userId));
}
export function proposalConflicts(state, connection, candidate) {
  if (!candidate.exclusive) return false;
  return connection.members.some(userId => activeConnectionsFor(state, userId).some(other => other.id !== connection.id));
}
export function canConfirm(state, connection, userId) {
  const proposal = connection.proposal;
  if (!proposal || connection.status !== 'negotiating' || !connection.members.includes(userId)) return false;
  if (proposal.confirmed.includes(userId)) return false;
  if (proposalConflicts(state, connection, proposal.terms)) return false;
  return true;
}
export function confirmProposal(state, connectionId, userId, now = new Date().toISOString()) {
  const connection = state.connections.find(item => item.id === connectionId);
  if (!connection || !canConfirm(state, connection, userId)) return { ok: false, reason: '这份约定已经改变，或需要重新打开确认。' };
  connection.proposal.confirmed.push(userId);
  connection.events.push({ type: 'confirmed', userId, at: now, version: connection.proposal.version });
  if (connection.proposal.confirmed.length === 2) {
    if (proposalConflicts(state, connection, connection.proposal.terms)) {
      connection.proposal.confirmed = [];
      return { ok: false, reason: '该约定暂时无法生效，请与对方重新协商。' };
    }
    connection.agreements.push({ version: connection.proposal.version, terms: { ...connection.proposal.terms }, confirmed: [...connection.proposal.confirmed], at: now });
    connection.activeVersion = connection.proposal.version;
    connection.proposal = null;
    connection.status = 'active';
    connection.events.push({ type: 'activated', at: now, version: connection.activeVersion });
  }
  return { ok: true, active: connection.status === 'active' };
}
export function proposeTerms(connection, userId, terms, now = new Date().toISOString()) {
  if (connection.status !== 'active' || !connection.members.includes(userId)) return false;
  const previous = currentAgreement(connection);
  connection.proposal = { version: (previous?.version || 0) + 1, terms: { ...terms }, confirmed: [], proposedBy: userId, at: now };
  connection.events.push({ type: 'proposed', userId, at: now, version: connection.proposal.version });
  return true;
}
export function canMessage(connection, userId) {
  return connection.status === 'active' && connection.members.includes(userId);
}
export function closeConnection(connection, userId, now = new Date().toISOString()) {
  if (!['active', 'negotiating', 'invited', 'pending'].includes(connection.status) || !connection.members.includes(userId)) return false;
  connection.status = 'ended';
  connection.proposal = null;
  connection.messages = [];
  connection.events.push({ type: 'ended', userId, at: now });
  return true;
}
export function visibleProfile(profile, viewer, stage) {
  if (profile.id === viewer) return profile.preferences;
  const allowed = stage === 'active' ? ['互动后', '互选后'] : ['互动后'];
  return Object.fromEntries(Object.entries(profile.preferences || {}).filter(([, field]) => allowed.includes(field.visibility)).map(([key, field]) => [key, field.value]));
}
export function makeNoteDraft(profile) {
  const cared = profile.noteInputs?.cared?.trim();
  const needs = profile.noteInputs?.needs?.trim();
  const lines = [];
  if (cared) lines.push(`我比较容易从${cared}这样的细节里感到被在意。`);
  if (needs) lines.push(`当我不舒服时，我会希望对方${needs}。`);
  return lines.join('\n');
}
