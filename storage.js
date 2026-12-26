const STORAGE_KEY = 'letters.demo.v1';
export function readState() {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw === null) return { ok: true, state: null };
    const envelope = JSON.parse(raw);
    if (envelope.version !== 1 || !envelope.state || !Array.isArray(envelope.state.connections)) {
      return { ok: false, reason: '保存的数据格式无法识别。为避免覆盖，请先导出或确认重置。' };
    }
    return { ok: true, state: envelope.state, revision: envelope.revision || 0 };
  } catch {
    return { ok: false, reason: '浏览器无法读取演示数据。请检查存储设置，或确认重置。' };
  }
}
export function writeState(state, previousRevision = 0) {
  try {
    const currentRaw = localStorage.getItem(STORAGE_KEY);
    if (currentRaw) {
      const current = JSON.parse(currentRaw);
      if ((current.revision || 0) !== previousRevision) return { ok: false, stale: true, reason: '数据已在其他标签页更新，请刷新后再操作。' };
    } else if (previousRevision !== 0) {
      return { ok: false, stale: true, reason: '本机数据已被清空，请刷新页面。' };
    }
    const revision = previousRevision + 1;
    localStorage.setItem(STORAGE_KEY, JSON.stringify({ version: 1, revision, state }));
    const verify = localStorage.getItem(STORAGE_KEY);
    if (!verify || JSON.parse(verify).revision !== revision) throw new Error('验证写入失败');
    return { ok: true, revision };
  } catch (error) {
    return { ok: false, reason: error instanceof DOMException ? '浏览器不允许保存数据。请检查隐私设置或可用空间。' : '保存未能完成，请复制刚才输入后重试。' };
  }
}
export function clearState() {
  try { localStorage.removeItem(STORAGE_KEY); return { ok: true }; }
  catch { return { ok: false, reason: '浏览器不允许清空演示数据。' }; }
}
