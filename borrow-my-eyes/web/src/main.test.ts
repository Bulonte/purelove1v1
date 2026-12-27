// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import html from '../index.html?raw'
import type { CameraHooks } from './camera'
import { eco, validWalk } from './walk'

const normal = { id: 'normal', check_ms: 3000, min_upload_ms: 6000, auto_per_minute: 10 } as const
const walk = { default_profile: 'normal', manual_reserve: 4, first_delay_ms: 3000, profiles: [eco, normal,
  { id: 'sensitive', check_ms: 1000, min_upload_ms: 4000, auto_per_minute: 15 }] } as const
let hooks: CameraHooks
const start = vi.fn()
vi.mock('./camera', () => ({
  Camera: class {
    active = false
    constructor(_: unknown, events: CameraHooks) { hooks = events }
    start = () => { this.active = true; start() }
    stop = () => { this.active = false }
  },
  compress: async () => new Blob(['jpeg']),
}))
const button = (id: string) => document.getElementById(id) as HTMLButtonElement
const send = () => hooks.send(new Blob(['jpeg']), normal)
let form: FormData
let result: Record<string, unknown>
const confirmMock = vi.fn((_message?: string) => true)
async function enter(mode = 'live', config: unknown = walk) {
  document.documentElement.innerHTML = html
  vi.stubGlobal('isSecureContext', true)
  vi.stubGlobal('setInterval', vi.fn())
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: { getUserMedia: start } })
  vi.stubGlobal('confirm', confirmMock)
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    const request_id = new Headers(init.headers).get('X-Request-Id')
    const base = { request_id, mode, server_now_ms: Date.now(), time_zone: 'Asia/Shanghai' }
    if (url.endsWith('/health')) return Response.json({ ...base, configured: true, walk: config, companion_modes: ['quiet', 'natural'], companion_default: 'natural' })
    if (url.endsWith('/sessions')) return Response.json({ ...base, session_token: 'test' })
    form = init.body as FormData
    if (result.status) return Response.json(result, { status: Number(result.status) })
    return Response.json({ ...base, source: mode, at_ms: Date.now(), pending_wish: null, ...result })
  }))
  await import('./main')
  await vi.waitFor(() => expect(button('mode').textContent).not.toBe('连接中'))
  button('username').value = 'test'
  button('consent').click()
  button('begin').click()
  await vi.waitFor(() => expect(button('room').hidden).toBe(false))
}

afterEach(() => {
  vi.resetModules()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

it('拒绝不启动、锁档、重开重新确认；沉默保留上一句，失败不冒充送达，预留仍能发送文字', async () => {
  await enter()
  expect(button('profile').value).toBe('normal')
  confirmMock.mockReturnValueOnce(false)
  button('walk').click()
  expect(start).not.toHaveBeenCalled()
  expect(confirmMock).toHaveBeenCalledWith(expect.stringContaining('至少间隔 6 秒'))
  button('walk').click()
  expect(button('profile').disabled).toBe(true)
  expect(button('state').textContent).toContain('准备中')
  hooks.status('ready')
  expect(button('state').textContent).toContain('每 3 秒')
  button('walk').click()
  expect(button('profile').disabled).toBe(false)
  button('walk').click()
  expect(confirmMock).toHaveBeenCalledTimes(3)
  result = { version: 1, action: 'speak', line: '杯沿那一点，像月牙。', remaining_calls: 6 }
  await send()
  expect(button('line').textContent).toContain('杯沿那一点，像月牙。')
  expect(form.get('walk_profile')).toBe('normal')
  result = { status: 429, limit_reason: 'window' }
  expect((await send()).kind).toBe('wait')
  expect(button('error').textContent).toBe('')
  result = { status: 502 }
  expect((await send()).kind).toBe('failure')
  expect(button('feedback').textContent).toContain('未确认送达')
  result = { version: 2, action: 'silent', line: null, remaining_calls: 4, auto_paused: true, limit_reason: 'manual_reserve' }
  await send()
  expect(button('feedback').textContent).toContain('留给你手动分享')
  expect(button('walk').disabled).toBe(true)
  expect(button('walk').disabled).toBe(true)
  expect(button('sync').hidden).toBe(true)
  expect(button('text').disabled).toBe(false)
  result = { version: 3, action: 'speak', line: '在呢。', remaining_calls: 3 }
  button('text').value = '在吗'
  button('text').dispatchEvent(new Event('input'))
  button('send').click()
  await vi.waitFor(() => expect(button('line').textContent).toBe('在呢。'))
  expect(form.has('walk_profile')).toBe(false)
  expect(button('previous').hidden).toBe(true)
})

it('错误配置仅使用旧档，拒绝重复档位；收到预留通知后停止', async () => {
  expect(validWalk({ ...walk, profiles: [eco, eco, normal] })).toBe(false)
  await enter('live', { ...walk, first_delay_ms: 0 })
  button('walk').click()
  expect(confirmMock).toHaveBeenCalledWith(expect.stringContaining('每 8 秒'))
  result = { status: 429, limit_reason: 'manual_reserve' }
  await send()
  expect(form.has('walk_profile')).toBe(false)
  expect(button('walk').disabled).toBe(true)
  expect(button('shoot').disabled).toBe(false)
  expect(button('album').disabled).toBe(false)
})

it.each(['capture', 'file'])('%s 只预览，确认后手动发送，耗尽时禁用', async id => {
  await enter()
  vi.stubGlobal('URL', { createObjectURL: () => 'blob:preview', revokeObjectURL: vi.fn() })
  const picker = button(id)
  Object.defineProperty(picker, 'files', { value: [new File(['photo'], 'photo.jpg')] })
  picker.dispatchEvent(new Event('change'))
  await vi.waitFor(() => expect(button('state').textContent).toContain('未发送'))
  expect(fetch).toHaveBeenCalledTimes(2)
  result = { version: 1, action: 'speak', line: '这是什么？', remaining_calls: 0 }
  button('send').click()
  await vi.waitFor(() => expect(button('feedback').textContent).toContain('上限'))
  expect(form.get('kind')).toBe('manual')
  expect(form.has('walk_profile')).toBe(false)
  expect(button('text').disabled).toBe(true)
  expect(button('walk').disabled).toBe(true)
})

it('版本冲突后同步预留，停止同行且不重发', async () => {
  await enter()
  button('walk').click()
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ message: '同步' }, { status: 409 }))
  result = { version: 1, status: undefined, remaining_calls: 4, turns: [] }
  await send()
  expect(fetch).toHaveBeenCalledTimes(4)
  expect(button('walk').disabled).toBe(true)
  expect(button('sync').hidden).toBe(true)
  expect(button('text').disabled).toBe(false)
  expect(button('feedback').textContent).toContain('手动分享')
})

it('Demo 登录后不显示同行，样例可预览发送', async () => {
  await enter('demo')
  expect(button('walk-settings').hidden).toBe(true)
  expect(button('walk').hidden).toBe(true)
  document.querySelector<HTMLButtonElement>('[data-sample="cup"]')?.click()
  result = { version: 1, action: 'speak', line: '杯子。', remaining_calls: 159 }
  button('send').click()
  await vi.waitFor(() => expect(button('line').textContent).toBe('杯子。'))
  expect(form.get('kind')).toBe('sample')
  expect(form.has('walk_profile')).toBe(false)
  expect(form.has('companion_mode')).toBe(false)
  expect(form.has('companion_run')).toBe(false)
})

it('quiet/natural 独立选择、确认提示、每次开启生成固定 32 位 run，停止重开换 run 且重选默认 natural', async () => {
  await enter()
  const companion = button('companion') as unknown as HTMLSelectElement
  expect(companion.value).toBe('natural')
  expect(Array.from(companion.options).map(o => o.value)).toEqual(['quiet', 'natural'])
  expect(companion.options[1].textContent).toContain('不会额外开启镜头或增加调用')

  companion.value = 'quiet'
  confirmMock.mockReturnValueOnce(false)
  button('walk').click()
  expect(start).not.toHaveBeenCalled()
  expect(confirmMock).toHaveBeenCalledWith(expect.stringContaining('安静同行'))
  expect(confirmMock).toHaveBeenCalledWith(expect.stringContaining('自然同行'))
  expect(confirmMock.mock.calls.at(-1)?.[0]).not.toContain('接续有来源的旧话题')

  button('walk').click()
  expect(companion.disabled).toBe(true)
  expect(button('profile').disabled).toBe(true)
  hooks.status('ready')
  result = { version: 1, action: 'speak', line: '杯影。', remaining_calls: 12 }
  await send()
  const quietMode = form.get('companion_mode')
  const quietRun = form.get('companion_run')
  expect(quietMode).toBe('quiet')
  expect(quietRun).toMatch(/^[a-f0-9]{32}$/)
  expect(form.get('walk_profile')).toBe('normal')

  // 手动输入说“安静点”不改变客户端本次 run 的原选择
  result = { version: 2, action: 'silent', line: null, remaining_calls: 11 }
  button('text').value = '安静点'
  button('text').dispatchEvent(new Event('input'))
  button('send').click()
  await vi.waitFor(() => expect(button('feedback').textContent).toContain('已送达'))
  expect(form.has('companion_mode')).toBe(false)
  expect(form.has('companion_run')).toBe(false)
  expect(form.has('walk_profile')).toBe(false)

  // 同一 run 仍传原选择（确认服务端自动降档不会改写客户端）
  result = { version: 3, action: 'silent', line: null, remaining_calls: 10 }
  await send()
  expect(form.get('companion_mode')).toBe(quietMode)
  expect(form.get('companion_run')).toBe(quietRun)

  // 停止并重新开启：换 run，重选默认 natural
  button('walk').click()
  expect(confirmMock).toHaveBeenCalledTimes(2)
  expect(button('walk').textContent).toBe('开启前台同行')
  expect(button('quiet').hidden).toBe(true)
  await vi.waitFor(() => expect(companion.disabled).toBe(false))
  expect(button('profile').disabled).toBe(false)
  companion.value = 'natural'
  button('walk').click()
  expect(confirmMock.mock.calls.at(-1)?.[0]).toContain('自然同行')
  expect(confirmMock.mock.calls.at(-1)?.[0]).toContain('不会额外开启镜头或增加调用')
  hooks.status('ready')
  result = { version: 4, action: 'silent', line: null, remaining_calls: 9 }
  await send()
  expect(form.get('companion_mode')).toBe('natural')
  expect(form.get('companion_run')).toMatch(/^[a-f0-9]{32}$/)
  expect(form.get('companion_run')).not.toBe(quietRun)
})
