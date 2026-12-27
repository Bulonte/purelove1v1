// §3-4: 图片压缩与前台自动采集。外部负责权限同意、fetch 取消与会话状态。

import type { WalkProfile } from './api'
import { eco, legacy, type CameraEvent, type SendOutcome } from './walk'

export const MAX_EDGE = 960
export const JPEG_QUALITY = 0.78
export const TARGET_BYTES = 300 * 1024
export const HARD_LIMIT_BYTES = 1024 * 1024
const MIN_DIMENSION = 1
const MAX_DIMENSION = 16384

const THUMB_W = 32
const THUMB_H = 24
const THUMB_PIXELS = THUMB_W * THUMB_H

const MIN_VISUAL_DIFF = 10
const CAPTURE_TIMEOUT_MS = 12_000

export class CameraError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'CameraError'
  }
}

export type CameraHooks = {
  busy: () => boolean
  send: (blob: Blob, profile: WalkProfile) => Promise<SendOutcome>
  status: (event: CameraEvent) => void
  stopped: (reason: string) => void
}

type Frame = { blob: Blob; gray: Uint8ClampedArray }

type CanvasLike = {
  width: number
  height: number
  getContext(id: '2d', options?: { willReadFrequently?: boolean }): unknown
  toBlob(cb: (blob: Blob | null) => void, type?: string, quality?: number): void
}

type ImageSource = CanvasImageSource & { width?: number; height?: number }

const clampQuality = (q: number) => Math.min(1, Math.max(0, q))

function get2D(canvas: CanvasLike): CanvasRenderingContext2D | null {
  return canvas.getContext('2d', { willReadFrequently: true }) as CanvasRenderingContext2D | null
}

function createCanvas(width: number, height: number, doc?: Document): CanvasLike {
  const target = doc ?? (typeof document !== 'undefined' ? document : undefined)
  if (!target) throw new CameraError('无法创建画布')
  const canvas = target.createElement('canvas') as HTMLCanvasElement & CanvasLike
  canvas.width = width
  canvas.height = height
  return canvas
}

async function toJpeg(canvas: CanvasLike, quality: number): Promise<Blob> {
  const blob = await new Promise<Blob | null>((resolve) => {
    canvas.toBlob(resolve, 'image/jpeg', clampQuality(quality))
  })
  if (blob?.type !== 'image/jpeg' || blob.size === 0) {
    throw new CameraError('图片编码失败')
  }
  return blob
}

function createImageElement(url: string): HTMLImageElement {
  const element = new Image()
  element.onload = null
  element.onerror = null
  element.src = url
  return element
}

async function decodeImage(file: File): Promise<ImageSource> {
  if (typeof createImageBitmap === 'function') {
    try {
      return await createImageBitmap(file)
    } catch {
      // HEIC/不支持的格式或解码失败：尝试 <img>，避免直接透传原件。
    }
  }
  const url = URL.createObjectURL(file)
  try {
    return await new Promise<HTMLImageElement>((resolve, reject) => {
      const element = createImageElement(url)
      element.onload = () => resolve(element)
      element.onerror = () => reject(new CameraError('无法解码图片，请换 JPEG 或截图'))
      element.src = url
    })
  } finally {
    URL.revokeObjectURL(url)
  }
}

function closeSource(source: ImageSource): void {
  const maybe = source as { close?: () => void }
  if (typeof maybe.close === 'function') maybe.close()
}

function sourceSize(source: ImageSource): { width: number; height: number } {
  const width = (source as HTMLVideoElement).videoWidth ?? source.width ?? 0
  const height = (source as HTMLVideoElement).videoHeight ?? source.height ?? 0
  return { width, height }
}

function scaledSize(width: number, height: number, maxEdge: number): { width: number; height: number } {
  const scale = Math.min(1, maxEdge / Math.max(width, height))
  return {
    width: Math.max(1, Math.round(width * scale)),
    height: Math.max(1, Math.round(height * scale)),
  }
}

function meanAbsoluteDiff(a: Uint8ClampedArray, b: Uint8ClampedArray): number {
  let total = 0
  for (let i = 0; i < THUMB_PIXELS; i++) total += Math.abs(a[i] - b[i])
  return total / THUMB_PIXELS
}

function drawCover(
  ctx: CanvasRenderingContext2D,
  source: ImageSource,
  width: number,
  height: number,
): void {
  const src = sourceSize(source)
  const targetRatio = width / height
  const sourceRatio = src.width / src.height
  let sx = 0
  let sy = 0
  let sw = src.width
  let sh = src.height
  if (sourceRatio > targetRatio) {
    sw = src.height * targetRatio
    sx = (src.width - sw) / 2
  } else {
    sh = src.width / targetRatio
    sy = (src.height - sh) / 2
  }
  ctx.drawImage(source, sx, sy, sw, sh, 0, 0, width, height)
}

function makeGray(
  ctx: CanvasRenderingContext2D,
  source: ImageSource,
  width: number,
  height: number,
): { gray: Uint8ClampedArray } {
  void width
  void height
  drawCover(ctx, source, THUMB_W, THUMB_H)
  const { data } = ctx.getImageData(0, 0, THUMB_W, THUMB_H)
  const gray = new Uint8ClampedArray(THUMB_PIXELS)
  for (let i = 0; i < THUMB_PIXELS; i++) {
    const o = i * 4
    gray[i] = Math.round(0.299 * data[o] + 0.587 * data[o + 1] + 0.114 * data[o + 2])
  }
  return { gray }
}

/** §3: 按方向解码、等比缩至最长边 960px、JPEG 0.78 重编码去 EXIF，目标 300 KiB，超 1 MiB 再降分辨率，仍过大则抛错。 */
export async function compress(file: File): Promise<Blob> {
  const source = await decodeImage(file)
  try {
    const { width: srcW, height: srcH } = sourceSize(source)
    if (
      !Number.isFinite(srcW) ||
      !Number.isFinite(srcH) ||
      srcW < MIN_DIMENSION ||
      srcH < MIN_DIMENSION ||
      srcW > MAX_DIMENSION ||
      srcH > MAX_DIMENSION
    ) {
      throw new CameraError('图片尺寸无效，请换一张')
    }

    let maxEdge = MAX_EDGE
    for (;;) {
      const { width, height } = scaledSize(srcW, srcH, maxEdge)
      const canvas = createCanvas(width, height)
      const ctx = get2D(canvas)
      if (!ctx) throw new CameraError('无法处理图片')
      ctx.drawImage(source, 0, 0, width, height)
      const blob = await toJpeg(canvas, JPEG_QUALITY)
      if (blob.size <= HARD_LIMIT_BYTES) return blob
      if (maxEdge <= 1) throw new CameraError('图片过大，请重拍')
      maxEdge = Math.floor(maxEdge * 0.75)
    }
  } finally {
    closeSource(source)
  }
}

function get2DContext(canvas: HTMLCanvasElement): CanvasRenderingContext2D | null {
  return canvas.getContext('2d', { willReadFrequently: true })
}

function grabFrame(video: HTMLVideoElement, doc?: Document): Promise<Frame> {
  const target = doc ?? (typeof document !== 'undefined' ? document : undefined)
  if (!target) throw new CameraError('无法创建画布')
  if (video.readyState < 2 || video.videoWidth <= 0 || video.videoHeight <= 0) {
    throw new CameraError('取景未就绪')
  }
  const { width, height } = scaledSize(video.videoWidth, video.videoHeight, MAX_EDGE)
  const canvas = target.createElement('canvas')
  canvas.width = width
  canvas.height = height
  const ctx = get2DContext(canvas)
  if (!ctx) throw new CameraError('无法读取取景画面')
  ctx.drawImage(video, 0, 0, width, height)

  const thumb = target.createElement('canvas')
  thumb.width = THUMB_W
  thumb.height = THUMB_H
  const thumbCtx = get2DContext(thumb)
  if (!thumbCtx) throw new CameraError('无法读取取景画面')
  const { gray } = makeGray(thumbCtx, canvas, THUMB_W, THUMB_H)
  return toJpeg(canvas as unknown as CanvasLike, JPEG_QUALITY).then((blob) => ({ blob, gray }))
}

/** §3-4: 前台手动权限获取、单在途自动采样、去重、倒计时与停止释放。 */
export class Camera {
  private readonly video: HTMLVideoElement
  private readonly hooks: CameraHooks
  private readonly timer: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>
  private readonly clearTimer: (id: ReturnType<typeof setTimeout>) => void
  private readonly now: () => number
  private readonly wait: (ms: number, signal?: AbortSignal) => Promise<void>

  private generation = 0
  private started = false
  private startPromise?: Promise<void>
  private accessPending = false
  private stream: MediaStream | null = null
  private timerId: ReturnType<typeof setTimeout> | null = null
  private lastSentGray: Uint8ClampedArray | null = null
  private consecutiveFailures = 0
  private abortHook: (() => void) | null = null
  private pendingAbort: AbortController | null = null

  constructor(
    video: HTMLVideoElement,
    hooks: CameraHooks,
    deps: {
      timer?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>
      clearTimer?: (id: ReturnType<typeof setTimeout>) => void
      now?: () => number
      wait?: (ms: number, signal?: AbortSignal) => Promise<void>
    } = {},
  ) {
    this.video = video
    this.hooks = hooks
    this.timer = deps.timer ?? ((fn, ms) => setTimeout(fn, ms))
    this.clearTimer = deps.clearTimer ?? ((id) => clearTimeout(id))
    this.now = deps.now ?? (() => Date.now())
    this.wait =
      deps.wait ??
      ((ms, signal) =>
        new Promise<void>((resolve, reject) => {
          const id = setTimeout(() => {
            signal?.removeEventListener('abort', onAbort)
            resolve()
          }, ms)
          const onAbort = () => {
            clearTimeout(id)
            reject(new DOMException('Aborted', 'AbortError'))
          }
          if (signal?.aborted) {
            onAbort()
            return
          }
          signal?.addEventListener('abort', onAbort, { once: true })
        }))
  }

  get active(): boolean {
    return this.started || this.accessPending
  }

  // One Camera per session: stop/restart must not reset the upload window.
  private attempts: number[] = []
  private retryAt = 0
  private profile = eco

  start(profile = eco, firstDelay = legacy.first_delay_ms): Promise<void> {
    if (this.started) return this.startPromise ?? Promise.resolve()
    if (!isSecureContext || typeof navigator === 'undefined' || !navigator.mediaDevices?.getUserMedia) {
      this.hooks.status('unavailable')
      return Promise.resolve()
    }
    this.profile = Object.freeze({ ...profile })
    const task = this.startAsync(firstDelay)
    this.startPromise = task
    return task.finally(() => {
      if (this.startPromise === task) this.startPromise = undefined
    })
  }

  private async startAsync(firstDelay: number): Promise<void> {
    const generation = ++this.generation
    this.reset()
    this.started = true
    this.accessPending = true

    let stream: MediaStream
    try {
      stream = await navigator.mediaDevices.getUserMedia({
        video: { facingMode: { ideal: 'environment' } },
        audio: false,
      })
    } catch (error) {
      if (generation !== this.generation) { stopTracks(streamFromError(error)); return }
      this.accessPending = false
      this.started = false
      stopTracks(streamFromError(error))
      this.hooks.status('unavailable')
      return
    }
    if (generation !== this.generation) {
      stopTracks(stream)
      return
    }
    this.accessPending = false
    this.stream = stream
    const track = stream.getVideoTracks()[0]
    if (!track) {
      this.hooks.status('unavailable')
      this.stopInternal('track-ended', false)
      return
    }
    track.addEventListener('ended', () => {
      if (generation === this.generation && this.started) {
        this.stopInternal('track-ended', true)
      }
    })

    this.video.muted = true
    this.video.playsInline = true
    this.video.srcObject = stream
    const doc = typeof document === 'undefined' ? null : document
    const win = typeof window === 'undefined' ? null : window
    const abort = new AbortController()
    this.pendingAbort = abort
    try {
      if (doc && win) {
        const onStop = () => this.stopInternal('page-hidden', false)
        const onVisibility = () => {
          if (doc.visibilityState === 'hidden') this.stopInternal('page-hidden', false)
        }
        if (doc.visibilityState === 'hidden') return onStop()
        win.addEventListener('pagehide', onStop)
        doc.addEventListener('visibilitychange', onVisibility)
        this.abortHook = () => { win.removeEventListener('pagehide', onStop); doc.removeEventListener('visibilitychange', onVisibility) }
      }
      await this.waitForVideo(generation, abort.signal)
    } catch {
      if (generation === this.generation) {
        this.stopInternal(abort.signal.aborted ? 'page-hidden' : 'play-failed', false)
        this.hooks.status('unavailable')
      }
      return
    }
    if (generation !== this.generation || abort.signal.aborted) {
      if (generation === this.generation) this.stopInternal('page-hidden', false)
      return
    }

    this.hooks.status('ready')
    this.scheduleNext(firstDelay)
  }

  stop(): void {
    // 手动停止同步释放，不通知外部。
    this.stopInternal('manual', false)
  }

  private stopInternal(reason: string, notify: boolean): void {
    ++this.generation
    this.pendingAbort?.abort()
    this.pendingAbort = null
    this.started = false
    this.accessPending = false
    this.reset()
    this.releaseStream(this.stream)
    if (notify) this.hooks.stopped(reason)
  }

  private reset(): void {
    if (this.timerId !== null) {
      this.clearTimer(this.timerId)
      this.timerId = null
    }
    this.abortHook?.()
    this.abortHook = null
    this.consecutiveFailures = 0
    this.lastSentGray = null
  }

  private releaseStream(stream: MediaStream | null): void {
    this.stream = null
    if (stream) stopTracks(stream)
    const video = this.video
    if (video.srcObject) video.srcObject = null
    video.pause()
  }

  private async waitForVideo(generation: number, signal: AbortSignal): Promise<void> {
    const video = this.video
    if (video.readyState < 2 || video.videoWidth <= 0 || video.videoHeight <= 0) {
      await this.waitForEvent(video, 'loadedmetadata', signal, generation)
      if (video.videoWidth <= 0 || video.videoHeight <= 0) {
        await this.waitForEvent(video, 'resize', signal, generation)
      }
    }
    if (signal.aborted) throw new DOMException('Aborted', 'AbortError')
    try {
      await video.play()
    } catch {
      throw new CameraError('播放失败')
    }
  }

  private waitForEvent(
    video: HTMLVideoElement,
    type: string,
    signal: AbortSignal,
    generation: number,
  ): Promise<void> {
    if (video.readyState >= 2 && video.videoWidth > 0 && video.videoHeight > 0) {
      return Promise.resolve()
    }
    return new Promise<void>((resolve, reject) => {
      const cleanup = () => {
        video.removeEventListener(type, onEvent)
        video.removeEventListener('error', onError)
        signal.removeEventListener('abort', onAbort)
        this.clearTimer(timeoutId)
      }
      const onEvent = () => {
        if (video.videoWidth > 0 && video.videoHeight > 0) {
          cleanup()
          resolve()
        }
      }
      const onError = () => {
        cleanup()
        reject(new CameraError('播放失败'))
      }
      const onAbort = () => {
        cleanup()
        reject(new DOMException('Aborted', 'AbortError'))
      }
      const timeoutId = this.timer(() => {
        cleanup()
        if (generation === this.generation) reject(new CameraError('取景等待超时'))
      }, CAPTURE_TIMEOUT_MS)
      video.addEventListener(type, onEvent)
      video.addEventListener('error', onError)
      signal.addEventListener('abort', onAbort, { once: true })
      if (signal.aborted) onAbort()
    })
  }

  private scheduleNext(delay: number): void {
    if (this.timerId !== null) this.clearTimer(this.timerId)
    const generation = this.generation
    this.timerId = this.timer(() => {
      this.timerId = null
      if (generation !== this.generation || !this.started) return
      void this.tick(generation)
    }, Math.max(0, delay))
  }

  private uploadDelay(): number {
    const now = this.now()
    this.attempts = this.attempts.filter(t => t > now - 60000)
    const last = this.attempts.at(-1)
    const boundary = this.attempts[this.attempts.length - this.profile.auto_per_minute]
    return Math.max(0, this.retryAt - now,
      last === undefined ? 0 : last + this.profile.min_upload_ms - now,
      boundary === undefined ? 0 : boundary + 60000 - now)
  }

  private defer(event: CameraEvent, delay = this.profile.check_ms) {
    this.hooks.status(event)
    this.scheduleNext(delay)
  }

  private async tick(generation: number): Promise<void> {
    const delay = this.uploadDelay()
    if (delay > 0) return this.defer('waiting', delay)
    if (this.hooks.busy()) return this.defer('busy')
    let frame: Frame
    try {
      frame = await grabFrame(this.video)
    } catch {
      if (generation === this.generation) this.defer('capture-error')
      return
    }
    if (generation !== this.generation) return
    if (this.hooks.busy()) return this.defer('busy')
    if (this.lastSentGray && meanAbsoluteDiff(this.lastSentGray, frame.gray) < MIN_VISUAL_DIFF) {
      return this.defer('similar')
    }
    // Record before awaiting: even a cancelled request may have reached the provider.
    this.attempts.push(this.now())
    let result: SendOutcome
    try {
      result = await this.hooks.send(frame.blob, this.profile)
    } catch {
      result = { kind: 'failure' }
    }
    if (generation !== this.generation) return
    if (result.kind === 'stop') return this.stop()
    if (result.kind === 'skip' || result.kind === 'wait') this.attempts.pop()
    if (result.kind === 'wait' || result.kind === 'failure') this.retryAt = result.until ?? 0
    if (result.kind === 'success') {
      this.consecutiveFailures = 0
      this.lastSentGray = frame.gray
    } else if (result.kind === 'failure' && ++this.consecutiveFailures >= 2) {
      return this.stopInternal('send-failed', true)
    }
    const next = Math.max(this.profile.check_ms, this.uploadDelay())
    if (result.kind === 'wait' || next > this.profile.check_ms) this.hooks.status('waiting')
    this.scheduleNext(next)
  }
}

function streamFromError(error: unknown): MediaStream | null { const stream=(error as {stream?:unknown})?.stream; return stream&&typeof (stream as MediaStream).getTracks==='function'?stream as MediaStream:null }

function stopTracks(stream: MediaStream | null): void {
  if (!stream) return
  for (const track of stream.getTracks()) track.stop()
}
