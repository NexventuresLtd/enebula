import { useCallback, useEffect, useRef, useState } from 'react'

export type ScannerState = 'idle' | 'starting' | 'running' | 'denied' | 'none' | 'busy'

/** The browser's own reader (Chrome on Android and some desktops); not in TypeScript's DOM types yet. */
interface Detector {
  detect(source: HTMLVideoElement): Promise<{ rawValue: string }[]>
}
interface DetectorClass {
  new (options: { formats: string[] }): Detector
  getSupportedFormats(): Promise<string[]>
}

type Read = (video: HTMLVideoElement) => Promise<string | null>

/** Longest side of the picture given to the fallback reader: enough for a sticker, light for a phone. */
const MAX_SIDE = 640
const INTERVAL_MS = 180

/** The browser's reader when it knows QR codes, else jsQR (downloaded only then). */
async function makeReader(): Promise<Read> {
  const Native = (globalThis as { BarcodeDetector?: DetectorClass }).BarcodeDetector
  if (Native) {
    try {
      if ((await Native.getSupportedFormats()).includes('qr_code')) {
        const detector = new Native({ formats: ['qr_code'] })
        return async (video) => (await detector.detect(video))[0]?.rawValue ?? null
      }
    } catch {
      // Present but unusable: take the fallback.
    }
  }
  const { default: jsQR } = await import('jsqr')
  const canvas = document.createElement('canvas')
  const ctx = canvas.getContext('2d', { willReadFrequently: true })
  return async (video) => {
    if (!ctx || !video.videoWidth) return null
    const scale = Math.min(1, MAX_SIDE / Math.max(video.videoWidth, video.videoHeight))
    canvas.width = Math.round(video.videoWidth * scale)
    canvas.height = Math.round(video.videoHeight * scale)
    ctx.drawImage(video, 0, 0, canvas.width, canvas.height)
    const { data } = ctx.getImageData(0, 0, canvas.width, canvas.height)
    return jsQR(data, canvas.width, canvas.height)?.data || null
  }
}

function failureState(err: unknown): ScannerState {
  const name = err instanceof DOMException ? err.name : ''
  if (name === 'NotAllowedError' || name === 'SecurityError') return 'denied'
  if (name === 'NotFoundError' || name === 'OverconstrainedError') return 'none'
  return 'busy'
}

/**
 * Reads QR codes from the device camera into `onText`. The picture stays in
 * this page: no frame is stored or sent. The camera is released on stop, when
 * the page is hidden, and when the screen is left, even while it is starting.
 */
export function useQrScanner(onText: (text: string) => void) {
  const video = useRef<HTMLVideoElement>(null)
  const stream = useRef<MediaStream | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const active = useRef(false) // starting or running
  const run = useRef(0) // a stopped or replaced run never comes back
  const handler = useRef(onText)
  const [state, setState] = useState<ScannerState>('idle')

  useEffect(() => {
    handler.current = onText
  }, [onText])

  const release = useCallback(() => {
    run.current++
    active.current = false
    clearTimeout(timer.current)
    stream.current?.getTracks().forEach((t) => t.stop())
    stream.current = null
  }, [])

  const stop = useCallback(() => {
    release()
    setState('idle')
  }, [release])

  const start = useCallback(async () => {
    release()
    const id = run.current
    // No mediaDevices: an old browser, or a page not served over HTTPS.
    if (!navigator.mediaDevices?.getUserMedia) {
      setState('none')
      return
    }
    active.current = true
    setState('starting')
    try {
      const media = await navigator.mediaDevices.getUserMedia({ audio: false, video: { facingMode: { ideal: 'environment' } } })
      if (id !== run.current) {
        media.getTracks().forEach((t) => t.stop())
        return
      }
      stream.current = media
      // Unplugged, or permission taken back (our own stop() does not fire this).
      media.getTracks().forEach((t) => {
        t.onended = () => {
          if (id !== run.current) return
          release()
          setState('busy')
        }
      })
      const el = video.current
      if (!el) return
      el.srcObject = media
      const [read] = await Promise.all([makeReader(), el.play()])
      if (id !== run.current) return
      setState('running')
      const tick = async () => {
        let text: string | null = null
        try {
          text = await read(el)
        } catch {
          // One unreadable frame: the next may be fine.
        }
        if (id !== run.current) return
        if (text) handler.current(text)
        if (id === run.current) timer.current = setTimeout(() => void tick(), INTERVAL_MS)
      }
      void tick()
    } catch (err) {
      if (id !== run.current) return
      release()
      setState(failureState(err))
    }
  }, [release])

  // Permission given on an earlier visit: no need to ask for a tap again.
  useEffect(() => {
    let gone = false
    void navigator.permissions
      ?.query({ name: 'camera' as PermissionName })
      .then((p) => {
        if (!gone && p.state === 'granted') void start()
      })
      .catch(() => undefined)
    return () => {
      gone = true
      release()
    }
  }, [start, release])

  useEffect(() => {
    const onHide = () => {
      if (document.hidden && active.current) stop()
    }
    document.addEventListener('visibilitychange', onHide)
    return () => document.removeEventListener('visibilitychange', onHide)
  }, [stop])

  return { video, state, start, stop }
}
