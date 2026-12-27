import type { SendOutcome } from './walk'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Camera, HARD_LIMIT_BYTES, JPEG_QUALITY, MAX_EDGE, compress } from './camera'

type Timer = ReturnType<typeof setTimeout>

class FakeClock {
  now = 1_000_000
  private nextId = 1
  private readonly jobs = new Map<number, { at: number; fn: () => void }>()

  timer = (fn: () => void, ms: number): Timer => {
    const id = this.nextId++
    this.jobs.set(id, { at: this.now + Math.max(0, ms), fn })
    return id as unknown as Timer
  }

  clearTimer = (id: Timer): void => {
    this.jobs.delete(id as unknown as number)
  }

  wait = (ms: number): Promise<void> => {
    return new Promise((resolve) => {
      this.timer(resolve, ms)
    })
  }

  advance(ms: number): void {
    const target = this.now + ms
    for (;;) {
      let earliest: { id: number; at: number; fn: () => void } | undefined
      for (const [id, job] of this.jobs) {
        if (job.at <= target && (!earliest || job.at < earliest.at || (job.at === earliest.at && id < earliest.id))) {
          earliest = { id, ...job }
        }
      }
      if (!earliest) break
      this.jobs.delete(earliest.id)
      this.now = Math.max(this.now, earliest.at)
      earliest.fn()
    }
    this.now = target
  }

  jump(ms: number): void {
    this.now += ms
    this.advance(0)
  }

  get pending(): number {
    return this.jobs.size
  }
}

type HookLog = {
  busy: () => boolean
  send: ReturnType<typeof vi.fn<(blob: Blob) => Promise<SendOutcome>>>
  status: ReturnType<typeof vi.fn<(text: string) => void>>
  stopped: ReturnType<typeof vi.fn<(reason: string) => void>>
}

function makeHooks(busy = false): HookLog {
  return {
    busy: () => busy,
    send: vi.fn<(blob: Blob) => Promise<SendOutcome>>().mockResolvedValue({ kind: 'success' }),
    status: vi.fn<(text: string) => void>(),
    stopped: vi.fn<(reason: string) => void>(),
  }
}

class FakeTrack extends EventTarget {
  stopped = false
  stop = () => {
    this.stopped = true
  }
}

class FakeStream {
  readonly tracks: FakeTrack[]
  constructor(count = 1) {
    this.tracks = Array.from({ length: count }, () => new FakeTrack())
  }
  getTracks = () => this.tracks
  getVideoTracks = () => this.tracks
}

class FakeVideo extends EventTarget {
  muted = false
  playsInline = false
  srcObject: unknown = null
  readyState = 0
  videoWidth = 640
  videoHeight = 480
  paused = true
  play = vi.fn<() => Promise<void>>(() => {
    this.readyState = 2
    this.paused = false
    return Promise.resolve()
  })
  pause = () => {
    this.paused = true
  }
  emitLoaded(): void {
    this.readyState = 2
    this.dispatchEvent(new Event('loadedmetadata'))
  }
}

const flushed = () => new Promise<void>((resolve) => setTimeout(resolve, 0))

/** 直接构造合法 JPEG 字节（SOI / EOI）以模拟 canvas.toBlob 输出。 */
function jpeg(size: number): Blob {
  const bytes = new Uint8Array(size)
  bytes[0] = 0xff
  bytes[1] = 0xd8
  bytes[size - 2] = 0xff
  bytes[size - 1] = 0xd9
  return new Blob([bytes], { type: 'image/jpeg' })
}

type BlobInfo = { type: string; quality: number; width: number; height: number; size: number }
type CanvasOptions = {
  blobSize?: (width: number, height: number) => number
  gray?: (width: number, height: number) => number
}

type MockCanvas = {
  width: number
  height: number
  getContext: () => CanvasRenderingContext2D
  toBlob: (cb: (blob: Blob | null) => void, type?: string, quality?: number) => void
}

type DocMock = EventTarget & {
  visibilityState: DocumentVisibilityState
  createElement: (tag: string) => unknown
}

/** 一个文档同时支持 canvas 创建与 visibilitychange 监听。 */
function installDocument(options: CanvasOptions = {}) {
  const created: MockCanvas[] = []
  let lastBlob: BlobInfo | undefined
  const blobSize = options.blobSize ?? (() => 1024)
  let grayFn = options.gray ?? (() => 128)

  const doc = new EventTarget() as DocMock
  doc.visibilityState = 'visible'
  doc.createElement = (tag: string): unknown => {
    if (tag !== 'canvas') return {}
    const canvas: MockCanvas = {
      width: 0,
      height: 0,
      getContext() {
        return {
          drawImage: vi.fn((source) => {
            if (source === canvas) throw new Error('缩略图不能从自身取样')
          }),
          getImageData(_x: number, _y: number, w: number, h: number) {
            const data = new Uint8ClampedArray(w * h * 4)
            const value = grayFn(canvas.width, canvas.height)
            for (let i = 0; i < w * h; i++) {
              data[i * 4] = value
              data[i * 4 + 1] = value
              data[i * 4 + 2] = value
            }
            return { data }
          },
        } as unknown as CanvasRenderingContext2D
      },
      toBlob(cb, type, quality) {
        const size = blobSize(canvas.width, canvas.height)
        lastBlob = { type: type ?? '', quality: quality ?? 0, width: canvas.width, height: canvas.height, size }
        cb(jpeg(size))
      },
    }
    created.push(canvas)
    return canvas
  }
  vi.stubGlobal('document', doc)
  return {
    doc,
    created,
    get lastBlob() {
      return lastBlob
    },
    setGray(fn: (width: number, height: number) => number) {
      grayFn = fn
    },
  }
}

type StubEnv = {
  getUserMedia: ReturnType<typeof vi.fn>
  streams: FakeStream[]
  win: EventTarget
}

function installEnvironment(): StubEnv {
  const streams: FakeStream[] = []
  const getUserMedia = vi.fn<() => Promise<MediaStream>>(() => {
    const stream = new FakeStream() as unknown as MediaStream
    streams.push(stream as unknown as FakeStream)
    return Promise.resolve(stream)
  })
  const win = new EventTarget()
  vi.stubGlobal('isSecureContext', true)
  vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } })
  vi.stubGlobal('window', win)
  return { getUserMedia, streams, win }
}

function makeCamera(hooks: HookLog, clock: FakeClock, video: FakeVideo): Camera {
  return new Camera(
    video as unknown as HTMLVideoElement,
    hooks,
    { timer: clock.timer, clearTimer: clock.clearTimer, now: () => clock.now, wait: clock.wait },
  )
}

async function installCamera(hooks: HookLog, clock: FakeClock, video: FakeVideo): Promise<Camera> {
  const camera = makeCamera(hooks, clock, video)
  const started = camera.start()
  await flushed()
  video.emitLoaded()
  await started
  return camera
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('compress (§3)', () => {
  it('按方向等比缩放至最长边 960px、不放大，JPEG 0.78 重编码并关闭 ImageBitmap', async () => {
    const close = vi.fn()
    const bitmap = { width: 1920, height: 1080, close }
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue(bitmap))
    const canvas = installDocument()

    const blob = await compress(new File(['x'], 'shot.heic', { type: 'image/heic' }))
    expect(blob.type).toBe('image/jpeg')
    expect(canvas.lastBlob).toEqual({ type: 'image/jpeg', quality: JPEG_QUALITY, width: MAX_EDGE, height: 540, size: 1024 })
    expect(close).toHaveBeenCalledTimes(1)
    expect(vi.mocked(createImageBitmap)).toHaveBeenCalledTimes(1)

    const smallBitmap = { width: 800, height: 600, close }
    vi.mocked(createImageBitmap).mockResolvedValueOnce(smallBitmap)
    const small = await compress(new File(['x'], 'small.jpg', { type: 'image/jpeg' }))
    expect(small.type).toBe('image/jpeg')
    expect(canvas.lastBlob?.width).toBe(800)
    expect(canvas.lastBlob?.height).toBe(600)
    expect(close).toHaveBeenCalledTimes(2)
  })

  it('超过 1 MiB 时逐步降低分辨率，仍过大则报错并释放解码资源', async () => {
    const close = vi.fn()
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue({ width: 4000, height: 3000, close }))
    const sizes: number[] = []
    const canvas = installDocument({
      blobSize: (w) => {
        const size = sizes.length === 0 ? HARD_LIMIT_BYTES + 1 : 512
        sizes.push(w)
        return size
      },
    })

    const blob = await compress(new File(['x'], 'big.jpg', { type: 'image/jpeg' }))
    expect(blob.size).toBe(512)
    expect(sizes).toEqual([960, 720])
    expect(canvas.created.length).toBe(2)
    expect(close).toHaveBeenCalledTimes(1)
  })

  it('始终过大时抛错提示重拍并释放解码资源', async () => {
    const close = vi.fn()
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue({ width: 4000, height: 3000, close }))
    installDocument({ blobSize: () => HARD_LIMIT_BYTES + 1 })

    await expect(compress(new File(['x'], 'huge.jpg', { type: 'image/jpeg' }))).rejects.toThrow(/重拍/)
    expect(close).toHaveBeenCalledTimes(1)
  })

  it('无法解码时不透传原件，抛错提示换 JPEG 或截图并 revokeObjectURL', async () => {
    vi.stubGlobal('createImageBitmap', vi.fn().mockRejectedValue(new Error('unsupported')))
    const revoke = vi.fn()
    vi.stubGlobal('URL', { createObjectURL: vi.fn(() => 'blob:test'), revokeObjectURL: revoke })
    class FailingImage {
      onerror: (() => void) | null = null
      onload: (() => void) | null = null
      private _src = ''
      get src() {
        return this._src
      }
      set src(value: string) {
        this._src = value
        queueMicrotask(() => this.onerror?.())
      }
    }
    vi.stubGlobal('Image', FailingImage)

    await expect(compress(new File(['x'], 'bad.heic', { type: 'image/heic' }))).rejects.toThrow(/JPEG/)
    expect(revoke).toHaveBeenCalledWith('blob:test')
  })
})

describe('Camera (§3-4)', () => {
  const normal = { id: 'normal', check_ms: 3000, min_upload_ms: 6000, auto_per_minute: 10 } as const
  const sensitive = { id: 'sensitive', check_ms: 1000, min_upload_ms: 4000, auto_per_minute: 15 } as const

  it('自然档慢请求不并发，完成后等一个检查周期；相近跳过，忙时不压图', async () => {
    const clock = new FakeClock(), hooks = makeHooks(), video = new FakeVideo()
    installEnvironment()
    const canvas = installDocument()
    video.readyState = 2
    const camera = makeCamera(hooks, clock, video)
    let finish!: (v: SendOutcome) => void
    hooks.send.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await camera.start(normal)
    clock.advance(3000)
    await flushed()
    clock.advance(9000)
    expect(clock.pending).toBe(0)
    finish({ kind: 'success' })
    await flushed()
    clock.advance(2999)
    expect(canvas.created).toHaveLength(2)
    clock.advance(1)
    await flushed()
    expect(hooks.status).toHaveBeenLastCalledWith('similar')
    hooks.busy = () => true
    clock.advance(3000)
    expect(canvas.created).toHaveLength(4)
    expect(hooks.send).toHaveBeenCalledTimes(1)
    camera.stop()
  })

  it('两次本地限流不累计失败、不更新灰度，按服务端等待重取', async () => {
    const clock = new FakeClock(), hooks = makeHooks(), video = new FakeVideo()
    installEnvironment()
    installDocument()
    video.readyState = 2
    const camera = makeCamera(hooks, clock, video)
    const limited = async (): Promise<SendOutcome> => ({ kind: 'wait', until: clock.now + 7000 })
    hooks.send.mockImplementationOnce(limited).mockImplementationOnce(limited)
    await camera.start(sensitive)
    clock.advance(3000)
    await flushed()
    for (let i = 1; i <= 2; i++) {
      clock.advance(6999)
      expect(hooks.send).toHaveBeenCalledTimes(i)
      clock.advance(1)
      await flushed()
    }
    expect(hooks.send).toHaveBeenCalledTimes(3)
    expect(camera.active).toBe(true)
    camera.stop()
  })

  it('灵敏转省流保留整个窗口，等到倒数第四次到期后才取帧', async () => {
    const clock = new FakeClock(), hooks = makeHooks(), video = new FakeVideo()
    installEnvironment()
    let gray = 0
    const canvas = installDocument({ gray: () => gray })
    video.readyState = 2
    const camera = makeCamera(hooks, clock, video)
    await camera.start(sensitive)
    for (let i = 0; i < 5; i++) {
      gray += 30
      clock.advance(i ? 4000 : 3000)
      await flushed()
    }
    expect(hooks.send).toHaveBeenCalledTimes(5)
    camera.stop()
    await camera.start()
    clock.advance(47999)
    expect(canvas.created).toHaveLength(10)
    clock.advance(1)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(6)
    camera.stop()
  })

  it('active 含权限等待；拒绝权限释放轨道并显示手动入口，不通知 stopped', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const video = new FakeVideo()
    installDocument()
    let rejectPermission!: (err: unknown) => void
    env.getUserMedia.mockImplementation(
      () =>
        new Promise<MediaStream>((_resolve, reject) => {
          rejectPermission = reject
        }),
    )
    const hooks = makeHooks()
    const camera = makeCamera(hooks, clock, video)
    const pending = camera.start()
    expect(camera.active).toBe(true)
    const stream = new FakeStream(2)
    rejectPermission(Object.assign(new Error('NotAllowedError'), { stream }))
    await pending

    expect(camera.active).toBe(false)
    expect(stream.tracks.every((t) => t.stopped)).toBe(true)
    expect(video.srcObject).toBeNull()
    expect(hooks.status).toHaveBeenCalled()
    expect(hooks.stopped).not.toHaveBeenCalled()
  })

  it('晚到权限返回时 generation 已变，立即关闭旧流且不启动计时器', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const video = new FakeVideo()
    installDocument()
    let resolvePermission!: (stream: MediaStream) => void
    env.getUserMedia.mockImplementation(
      () =>
        new Promise<MediaStream>((resolve) => {
          resolvePermission = resolve
        }),
    )
    const hooks = makeHooks()
    const camera = makeCamera(hooks, clock, video)

    const started = camera.start()
    expect(camera.active).toBe(true)
    camera.stop()
    expect(camera.active).toBe(false)
    expect(hooks.stopped).not.toHaveBeenCalled()

    const late = new FakeStream(2)
    resolvePermission(late as unknown as MediaStream)
    await started

    expect(late.tracks.every((t) => t.stopped)).toBe(true)
    expect(video.srcObject).toBeNull()
    expect(clock.pending).toBe(0)
    expect(hooks.send).not.toHaveBeenCalled()
  })

  it('倒计时 3 秒后上传动态画面，相同静帧去重且递归计时不积压', async () => {
    const clock = new FakeClock()
    installEnvironment()
    const video = new FakeVideo()
    const canvas = installDocument({ gray: () => 120 })
    const hooks = makeHooks()
    const camera = await installCamera(hooks, clock, video)

    expect(clock.pending).toBe(1)
    expect(canvas.created.length).toBe(0)

    clock.advance(2_999)
    await flushed()
    expect(hooks.send).not.toHaveBeenCalled()

    clock.advance(1)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)
    expect(hooks.send.mock.calls[0][0].type).toBe('image/jpeg')

    clock.advance(8_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)
    expect(clock.pending).toBe(1)

    camera.stop()
    expect(clock.pending).toBe(0)
  })

  it('暗画面仍会发送给模型判断，不能识别时留给模型静默决定', async () => {
    const clock = new FakeClock()
    installEnvironment()
    const video = new FakeVideo()
    installDocument({ gray: () => 5 })
    const hooks = makeHooks()
    const camera = await installCamera(hooks, clock, video)

    clock.advance(3_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)
    camera.stop()
  })

  it('过亮画面仍会继续采集并上传，后续帧不等画面稳定', async () => {
    const clock = new FakeClock()
    installEnvironment()
    const video = new FakeVideo()
    let value = 250
    installDocument({ gray: () => value })
    const hooks = makeHooks()
    const camera = await installCamera(hooks, clock, video)

    clock.advance(3_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)

    value = 80
    clock.advance(12_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(2)
    camera.stop()
  })

  it('移动中的新画面按上传间隔继续发送，不等待画面稳定', async () => {
    const clock = new FakeClock()
    installEnvironment()
    const video = new FakeVideo()
    let value = 100
    installDocument({ gray: () => value })
    const hooks = makeHooks()
    const camera = await installCamera(hooks, clock, video)

    clock.advance(3_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)

    value = 200
    clock.advance(12_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(2)

    value = 100
    clock.advance(12_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(3)
    camera.stop()
  })

  it('busy 时跳过自动帧，单在途槽不积压', async () => {
    const clock = new FakeClock()
    installEnvironment()
    const video = new FakeVideo()
    installDocument({ gray: () => 120 })
    let busy = true
    let resolveSend!: (ok: SendOutcome) => void
    const hooks = makeHooks()
    hooks.busy = () => busy
    hooks.send.mockImplementation(() => new Promise<SendOutcome>((resolve) => { resolveSend = resolve }))
    const camera = await installCamera(hooks, clock, video)

    clock.advance(3_300)
    await flushed()
    expect(hooks.send).not.toHaveBeenCalled()

    busy = false
    clock.advance(8_300)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)

    clock.advance(8_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)

    resolveSend({ kind: 'success' })
    await flushed()
    clock.advance(60_000)
    await flushed()
    expect(hooks.send.mock.calls.length).toBeLessThanOrEqual(6)
    camera.stop()
  })

  it('取帧期间变忙不上传；切后台后迟到成功不启动计时', async () => {
    const clock = new FakeClock(), hooks = makeHooks(), video = new FakeVideo()
    installEnvironment()
    const { doc } = installDocument()
    const camera = await installCamera(hooks, clock, video)
    clock.advance(3000)
    hooks.busy = () => true
    await flushed()
    expect(hooks.send).not.toHaveBeenCalled()
    hooks.busy = () => false
    let finish!: (v: SendOutcome) => void
    hooks.send.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    clock.advance(8000)
    await flushed()
    doc.visibilityState = 'hidden'
    doc.dispatchEvent(new Event('visibilitychange'))
    finish({ kind: 'success' })
    await flushed()
    expect(camera.active).toBe(false)
    expect(clock.pending).toBe(0)
    expect(hooks.status).toHaveBeenLastCalledWith('busy')
  })

  it('后台隐藏立即停止并释放轨道与 srcObject，不通知 stopped', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const video = new FakeVideo()
    const doc = installDocument({ gray: () => 120 })
    const hooks = makeHooks()
    const camera = await installCamera(hooks, clock, video)

    doc.doc.visibilityState = 'hidden'
    doc.doc.dispatchEvent(new Event('visibilitychange'))
    await flushed()

    expect(camera.active).toBe(false)
    expect(env.streams[0].tracks.every((t) => t.stopped)).toBe(true)
    expect(video.srcObject).toBeNull()
    expect(clock.pending).toBe(0)
    expect(hooks.stopped).not.toHaveBeenCalled()
    expect(hooks.send).not.toHaveBeenCalled()
  })

  it('pagehide 立即停止且不通知 stopped', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const video = new FakeVideo()
    installDocument({ gray: () => 120 })
    const hooks = makeHooks()
    const camera = await installCamera(hooks, clock, video)

    env.win.dispatchEvent(new Event('pagehide'))
    await flushed()

    expect(camera.active).toBe(false)
    expect(env.streams[0].tracks.every((t) => t.stopped)).toBe(true)
    expect(clock.pending).toBe(0)
    expect(hooks.stopped).not.toHaveBeenCalled()
  })

  it('轨道结束通知 stopped，手动 stop 不通知', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const video = new FakeVideo()
    installDocument({ gray: () => 120 })
    const hooks = makeHooks()
    const camera = await installCamera(hooks, clock, video)

    env.streams[0].tracks[0].dispatchEvent(new Event('ended'))
    expect(camera.active).toBe(false)
    expect(hooks.stopped).toHaveBeenCalledTimes(1)
    expect(hooks.stopped.mock.calls[0][0]).toBe('track-ended')
    expect(video.srcObject).toBeNull()

    camera.stop()
    expect(hooks.stopped).toHaveBeenCalledTimes(1)
  })

  it('连续两次自动发送失败内部停并通知 stopped；成功一次重置计数', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const video = new FakeVideo()
    let value = 120
    installDocument({ gray: () => value })
    const hooks = makeHooks()
    hooks.send.mockResolvedValueOnce({ kind: 'failure' }).mockResolvedValueOnce({ kind: 'success' }).mockResolvedValueOnce({ kind: 'failure' }).mockResolvedValue({ kind: 'failure' })
    const camera = await installCamera(hooks, clock, video)

    clock.advance(3_300)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)
    expect(camera.active).toBe(true)

    clock.advance(11_999)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)
    clock.advance(1)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(2)
    expect(camera.active).toBe(true)

    value = 220
    clock.advance(12_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(3)
    expect(camera.active).toBe(true)
    clock.advance(12_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(4)
    expect(camera.active).toBe(false)
    expect(hooks.stopped).toHaveBeenCalledTimes(1)
    expect(hooks.stopped.mock.calls[0][0]).toBe('send-failed')
    expect(env.streams[0].tracks.every((t) => t.stopped)).toBe(true)
    expect(clock.pending).toBe(0)
  })

  it('自动帧间至少 12 秒，失败恢复后也不提前发送', async () => {
    const clock = new FakeClock()
    installEnvironment()
    const video = new FakeVideo()
    let value = 120
    installDocument({ gray: () => value })
    const hooks = makeHooks()
    hooks.send.mockResolvedValueOnce({ kind: 'success' }).mockResolvedValue({ kind: 'failure' })
    const camera = await installCamera(hooks, clock, video)

    clock.advance(3_300)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)

    clock.advance(8_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)

    value = 220
    clock.advance(4_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(2)
    expect(camera.active).toBe(true)
    camera.stop()
  })

  it('停止后晚到的 send 结果被丢弃，旧响应不触发新调度', async () => {
    const clock = new FakeClock()
    installEnvironment()
    const video = new FakeVideo()
    installDocument({ gray: () => 120 })
    let resolveSend!: (ok: SendOutcome) => void
    const hooks = makeHooks()
    hooks.send.mockImplementation(() => new Promise<SendOutcome>((resolve) => { resolveSend = resolve }))
    const camera = await installCamera(hooks, clock, video)

    clock.advance(3_300)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)
    camera.stop()
    resolveSend({ kind: 'failure' })
    await flushed()

    expect(hooks.stopped).not.toHaveBeenCalled()
    expect(clock.pending).toBe(0)
    clock.advance(60_000)
    await flushed()
    expect(hooks.send).toHaveBeenCalledTimes(1)
  })

  it('非安全上下文时不申请权限并显示手动入口', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const hooks = makeHooks()
    const camera = makeCamera(hooks, clock, new FakeVideo())
    vi.stubGlobal('isSecureContext', false)
    await camera.start()
    expect(env.getUserMedia).not.toHaveBeenCalled()
    expect(camera.active).toBe(false)
    expect(hooks.status).toHaveBeenCalled()
    expect(hooks.stopped).not.toHaveBeenCalled()
  })

  it('播放失败时释放轨道并显示手动入口，不通知 stopped', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const video = new FakeVideo()
    video.readyState = 2
    video.play = vi.fn<() => Promise<void>>(() => Promise.reject(new Error('play blocked')))
    const doc = installDocument()
    const hooks = makeHooks()
    const camera = makeCamera(hooks, clock, video)
    const started = camera.start()
    await flushed()
    doc.doc.visibilityState = 'hidden'
    doc.doc.dispatchEvent(new Event('visibilitychange'))
    await started

    expect(camera.active).toBe(false)
    expect(env.streams[0].tracks.every((t) => t.stopped)).toBe(true)
    expect(video.srcObject).toBeNull()
    expect(hooks.status).toHaveBeenCalled()
    expect(hooks.stopped).not.toHaveBeenCalled()
  })

  it('权限等待期间页面隐藏，晚到流被关闭且显示手动入口', async () => {
    const clock = new FakeClock()
    const env = installEnvironment()
    const video = new FakeVideo()
    const doc = installDocument()
    let resolvePermission!: (stream: MediaStream) => void
    env.getUserMedia.mockImplementation(
      () =>
        new Promise<MediaStream>((resolve) => {
          resolvePermission = resolve
        }),
    )
    const hooks = makeHooks()
    const camera = makeCamera(hooks, clock, video)
    const started = camera.start()

    doc.doc.visibilityState = 'hidden'
    doc.doc.dispatchEvent(new Event('visibilitychange'))
    camera.stop()
    const late = new FakeStream()
    resolvePermission(late as unknown as MediaStream)
    await started

    expect(late.tracks[0].stopped).toBe(true)
    expect(camera.active).toBe(false)
    expect(clock.pending).toBe(0)
    expect(hooks.stopped).not.toHaveBeenCalled()
  })
})
