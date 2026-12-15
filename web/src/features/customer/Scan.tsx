import { useCallback, useEffect, useRef, useState, type CSSProperties, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import { Camera, CameraOff, Keyboard, ShieldCheck, VideoOff } from 'lucide-react'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Field, TextInput } from '../../components/Field'
import { IconTile } from '../../components/IconTile'
import { PageHeader } from '../../components/PageHeader'
import { HowPanel, Split } from '../../components/Split'
import { Spinner } from '../../components/Spinner'
import { cn } from '../../lib/cn'
import { useTranslation } from './i18n'
import { tokenFromScan } from './scanCode'
import { useQrScanner } from './useQrScanner'

const CORNERS = ['top-0 left-0 rounded-tl-2xl border-t-4 border-l-4', 'top-0 right-0 rounded-tr-2xl border-t-4 border-r-4', 'bottom-0 left-0 rounded-bl-2xl border-b-4 border-l-4', 'right-0 bottom-0 rounded-br-2xl border-r-4 border-b-4']

/**
 * /scan (public, like the sticker's own link): reads a charger's QR sticker
 * with the camera, or takes the code by hand, and opens `/c/:token`. The camera
 * starts only on a tap (or at once when it was allowed before).
 */
export default function Scan() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [foreign, setForeign] = useState(false)
  const [code, setCode] = useState('')
  const [invalid, setInvalid] = useState(false)

  const open = useCallback((token: string) => void navigate(`/c/${token}`), [navigate])
  const onText = useCallback(
    (text: string) => {
      const token = tokenFromScan(text)
      setForeign(!token)
      if (token) open(token)
    },
    [open],
  )
  const { video, state, start, stop } = useQrScanner(onText)

  // The pressed button goes away when the camera opens or closes: take the keyboard to its replacement.
  const moveFocus = useRef(false)
  const openButton = useRef<HTMLButtonElement>(null)
  const closeButton = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!moveFocus.current || state === 'starting') return
    moveFocus.current = false
    ;(state === 'running' ? closeButton : openButton).current?.focus({ preventScroll: true })
  }, [state])

  function submit(e: FormEvent) {
    e.preventDefault()
    const token = tokenFromScan(code)
    setInvalid(!token)
    if (token) {
      stop()
      open(token)
    }
  }

  const live = state === 'running' || state === 'starting'
  const problem = state === 'denied' || state === 'none' || state === 'busy' ? state : null

  return (
    <>
      <PageHeader title={t('pages.scan')} subtitle={t('scan.intro')} />
      <Split
        aside={
          <>
      <Card>
        <h2 className="mb-3 flex items-center gap-3 font-semibold text-navy-900">
          <IconTile icon={Keyboard} tone="navy" size="sm" />
          {t('scan.manualTitle')}
        </h2>
        <form onSubmit={submit} noValidate>
          <Field label={t('scan.manualLabel')} error={invalid ? t('scan.manualInvalid') : undefined}>
            {(c) => <TextInput {...c} value={code} autoComplete="off" autoCapitalize="off" autoCorrect="off" spellCheck={false} onChange={(e) => setCode(e.target.value)} />}
          </Field>
          <Button type="submit" block disabled={code.trim() === ''}>
            {t('scan.go')}
          </Button>
        </form>
      </Card>
            <div className="mt-5">
              <HowPanel />
            </div>
          </>
        }
      >
      <div className="brand-panel relative aspect-square max-h-[60dvh] w-full overflow-hidden rounded-tile xl:aspect-4/3 xl:max-h-[70dvh]">
        {/* Always mounted: the stream needs the element before the picture shows. */}
        <video ref={video} muted playsInline aria-hidden="true" className={cn('absolute inset-0 size-full object-cover transition-opacity duration-300', state === 'running' ? 'opacity-100' : 'opacity-0')} />
        {live && (
          <div aria-hidden="true" className="absolute inset-0 m-auto size-56 rounded-2xl shadow-[0_0_0_100vmax_rgb(7_20_42/0.45)]" style={{ '--scan-travel': '13rem' } as CSSProperties}>
            {CORNERS.map((c) => (
              <span key={c} className={cn('absolute size-9 border-brand-400', c)} />
            ))}
            {state === 'running' && <span className="absolute inset-x-3 top-2 h-0.5 animate-scan rounded-full bg-brand-400 shadow-[0_0_14px_2px_rgb(74_222_128/0.7)]" />}
          </div>
        )}
        {state === 'starting' && (
          <p role="status" className="absolute inset-0 flex items-center justify-center gap-2 text-sm font-medium text-white">
            <Spinner className="size-5" />
            {t('scan.starting')}
          </p>
        )}
        {!live && (
          <div role={problem ? 'alert' : undefined} className="absolute inset-0 flex flex-col items-center justify-center gap-3 p-6 text-center text-white">
            <IconTile icon={problem === 'denied' ? CameraOff : problem ? VideoOff : Camera} tone="inverse" size="lg" />
            {problem && (
              <div className="max-w-xs">
                <p className="font-semibold">{t(`scan.${problem}Title`)}</p>
                <p className="mt-1 text-sm text-slate-200">{t(`scan.${problem}Body`)}</p>
              </div>
            )}
            {problem !== 'none' && (
              <Button
                ref={openButton}
                variant="secondary"
                onClick={() => {
                  moveFocus.current = true
                  void start()
                }}
              >
                {problem ? t('common.tryAgain') : t('scan.open')}
              </Button>
            )}
          </div>
        )}
      </div>

      {state === 'running' && (
        <div className="mt-3 flex items-center justify-between gap-3">
          <p role="status" className={cn('text-sm', foreign ? 'font-semibold text-danger-700' : 'text-slate-700')}>
            {foreign ? t('scan.notOurs') : t('scan.aim')}
          </p>
          <Button
            ref={closeButton}
            variant="outline"
            size="sm"
            onClick={() => {
              moveFocus.current = true
              stop()
            }}
            className="shrink-0"
          >
            {t('scan.stop')}
          </Button>
        </div>
      )}
      <p className="mt-3 flex items-start gap-2 text-xs text-slate-600">
        <ShieldCheck aria-hidden="true" className="size-4 shrink-0 text-brand-800" />
        {t('scan.privacy')}
      </p>

      </Split>
    </>
  )
}
