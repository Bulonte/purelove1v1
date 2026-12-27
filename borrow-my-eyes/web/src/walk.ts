import type { WalkConfig, WalkProfile, CompanionModeID } from './api'

export const names = { eco: '省流', normal: '自然', sensitive: '灵敏' }
export const companionNames: Record<CompanionModeID, string> = { quiet: '安静同行', natural: '自然同行' }
export const quietHint = '只回应你的文字、手动分享和明显的画面变化；不会在静止房间主动起话题。'
export const naturalHint = '在已发生的同行采样中，安静够久时林遥可能接续有来源的旧话题或当前场景；不会额外开启镜头或增加调用，没回应时不会连续追问。'
export const eco: WalkProfile = { id: 'eco', check_ms: 8000, min_upload_ms: 12000, auto_per_minute: 4 }
export const legacy: WalkConfig = { default_profile: 'eco', first_delay_ms: 3000, manual_reserve: 4, profiles: [eco] }

function within(n: number, min: number, max: number) {
  return Number.isSafeInteger(n) && n >= min && n <= max
}

export function validWalk(w?: WalkConfig): w is WalkConfig {
  return !!w && w.first_delay_ms === 3000 && w.manual_reserve === 4 &&
    Array.isArray(w.profiles) && w.profiles.length === 3 &&
    w.profiles.every(p => p && typeof p.id === 'string' && Object.hasOwn(names, p.id) &&
      within(p.check_ms, 1000, 60000) && within(p.min_upload_ms, 4000, 60000) &&
      within(p.auto_per_minute, 1, 15)) &&
    new Set(w.profiles.map(p => p.id)).size === 3 && w.profiles.some(p => p.id === w.default_profile)
}

export function consent(p: WalkProfile, delay: number, companion?: CompanionModeID) {
  const mode = companion === 'quiet' ? 'quiet' : 'natural'
  const detail = mode === 'quiet' ? quietHint : naturalHint
  return `${names[p.id]}同行：镜头就绪 ${delay / 1000} 秒后开始，每 ${p.check_ms / 1000} 秒检查画面。变化明显时会自动把图片发给云模型并按已同意的方式归档，至少间隔 ${p.min_upload_ms / 1000} 秒，每分钟最多 ${p.auto_per_minute} 次。${companionNames[mode]}（本局默认自然，与画面感知独立）：${detail}请避开私人信息。切到后台即停止，已发出的内容无法撤回。是否开启？`
}

export type SendOutcome = { kind: 'success' | 'skip' | 'stop' } | { kind: 'wait'; until: number } | { kind: 'failure'; until?: number }
export type CameraEvent = 'ready' | 'unavailable' | 'busy' | 'similar' | 'waiting' | 'capture-error'
export const timing = {
  busy: '暂缓分享', similar: '画面相近，未发送', waiting: '稍后再检查', 'capture-error': '这一帧没取到，下一轮再试',
}
export const feedback = {
  sending: '正在传给林遥…', speak: '已送达', silent: '已送达 · 林遥安静地陪着你',
  failure: '未确认送达，请检查连接', manual_reserve: '同行已暂停，剩余次数留给你手动分享',
  exhausted: '本局已达发送上限，可以结束回顾。',
}
