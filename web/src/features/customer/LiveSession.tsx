import { useRef, useState } from 'react'
import { useParams } from 'react-router'
import { useTranslation } from './i18n'
import { Badge } from '../../components/Badge'
import { Button, ButtonLink } from '../../components/Button'
import { Cable } from '../../components/Cable'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { Split } from '../../components/Split'
import { LoadingBlock } from '../../components/Skeleton'
import { api, ApiError } from '../../lib/api'
import { errorMessage } from '../../lib/errors'
import { formatDuration, formatKwhParts, formatPowerW, formatRwf, formatRwfParts } from '../../lib/format'
import { connectorTitle } from './connectorTitle'
import { BoltIcon, CheckCircleIcon, ClockIcon, AlertIcon } from './icons'
import type { SessionDto } from './chargingTypes'
import { receiptPath, stationChargePath } from './paths'
import { phaseOf, stopReasonKey, type SessionPhase } from './sessionState'
import { StaleNote } from './StaleNote'
import { formatPricePerKwh } from './stationFormat'
import { useSession } from './useSession'
import { useNow } from './useNow'

const PHASE_ICON = { starting: ClockIcon, charging: BoltIcon, stopping: ClockIcon, interrupted: AlertIcon, finalising: ClockIcon, completed: CheckCircleIcon, failed: AlertIcon, unknown: ClockIcon } as const
const PHASE_TONE = { starting: 'warning', charging: 'brand', stopping: 'warning', interrupted: 'warning', finalising: 'warning', completed: 'success', failed: 'danger', unknown: 'neutral' } as const

/** The screen of one charging session, kept live (see useSession). */
function SessionView({ session, dataUpdatedAt, live, refreshFailed, refetch, begin, applyResponse }: { session: SessionDto; dataUpdatedAt: number; live: string; refreshFailed: boolean; refetch: () => void; begin: () => number; applyResponse: (startedAt: number, data: SessionDto) => void }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const serverPhase = phaseOf(session.state)

  // Stop: what the person asked for, and what the server has said about it.
  const [stopTapped, setStopTapped] = useState(false)
  const [stopBusy, setStopBusy] = useState(false)
  const [stopError, setStopError] = useState<string | null>(null)
  const [sawStopping, setSawStopping] = useState(false)
  const [refused, setRefused] = useState(false)
  const inFlight = useRef(false)

  // Derived while rendering: the server went through "stopping" and is charging again, so the charger refused.
  if (serverPhase === 'stopping' && !sawStopping) setSawStopping(true)
  if (serverPhase !== 'stopping' && sawStopping) {
    setSawStopping(false)
    if (serverPhase === 'charging') {
      setStopTapped(false)
      setRefused(true)
    }
  }

  // "Stopping…" is shown from the tap until the server says the session has ended (or the charger refused).
  const showStopping = serverPhase === 'stopping' || (serverPhase === 'charging' && (stopTapped || stopBusy))
  const phase: SessionPhase = showStopping ? 'stopping' : serverPhase
  const charging = phase === 'charging'
  const Icon = PHASE_ICON[phase]

  // Between updates the duration keeps running, from the last duration the server reported.
  const now = useNow(serverPhase === 'charging')
  const elapsed = serverPhase === 'charging' ? Math.max(0, Math.floor((now - dataUpdatedAt) / 1000)) : 0

  async function stop() {
    if (inFlight.current || showStopping) return
    inFlight.current = true
    setStopBusy(true)
    setStopError(null)
    setRefused(false)
    const startedAt = begin()
    try {
      const updated = await api.post<SessionDto>(`/charging/sessions/${encodeURIComponent(session.id)}/stop`)
      applyResponse(startedAt, updated)
      setStopTapped(true)
    } catch (err) {
      if (err instanceof ApiError && err.code === 'not_stoppable') {
        // Already stopping (or just ended): not an error. The server's next answer decides what is shown.
        setStopTapped(true)
        refetch()
      } else {
        setStopTapped(false)
        setStopError(errorMessage(t, err))
      }
    } finally {
      inFlight.current = false
      setStopBusy(false)
    }
  }

  const reason = stopReasonKey(session.stop_reason)
  const energy = formatKwhParts(session.energy_wh, lng)
  const cost = formatRwfParts(session.cost_rwf, lng)
  const ended = serverPhase === 'completed' || serverPhase === 'failed'
  const rows: [string, string][] = [
    [t('session.station'), session.station.name],
    [t('session.connector'), connectorTitle(t, session.connector)],
    [t('session.price'), formatPricePerKwh(session.price_per_kwh_rwf, lng)],
    [t('session.wallet'), formatRwf(session.wallet.available_rwf, lng)],
  ]
  if (ended && reason) rows.push([t('session.endedBecause'), t(`session.stopReason.${reason}`)])

  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-2">
        {/* The state as the server reports it: announced politely when it changes. */}
        <div data-session-state={serverPhase} aria-live="polite" className="inline-flex">
          <Badge tone={PHASE_TONE[phase]} className="gap-1.5 text-sm">
            <Icon className="size-4" />
            <span>{t(`session.state.${phase}`)}</span>
          </Badge>
        </div>
        {session.simulated && (
          <Badge tone="info" title={t('station.simulatedNote')}>
            {t('station.simulated')}
          </Badge>
        )}
      </div>

      <StaleNote updatedAt={refreshFailed ? dataUpdatedAt : null} />
      {!ended && live !== 'open' && live !== 'connecting' && (
        <p role="status" className="mb-4 text-sm text-slate-600">
          {t('session.liveOff')}
        </p>
      )}

      <Split
        aside={
          <>
      <Card className="py-2">
        <dl className="divide-y divide-slate-200/70">
          {rows.map(([k, v]) => (
            <div key={k} className="flex items-baseline justify-between gap-4 py-2">
              <dt className="text-sm text-slate-600">{k}</dt>
              <dd className="tabular text-right text-sm font-semibold text-slate-900">{v}</dd>
            </div>
          ))}
        </dl>
      </Card>

      {serverPhase === 'interrupted' && (
        <p role="status" className="mt-4 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
          {t('session.interruptedNote')}
        </p>
      )}
      {serverPhase === 'failed' && (
        <p role="alert" className="mt-4 rounded-xl bg-danger-50 px-3 py-2.5 text-sm text-danger-700">
          {t('session.failedNote')}
        </p>
      )}
      {refused && !showStopping && serverPhase === 'charging' && (
        <p role="status" className="mt-4 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
          {t('session.stopRefused')}
        </p>
      )}
      {stopError && (
        <p role="alert" className="mt-4 rounded-xl bg-danger-50 px-3 py-2.5 text-sm text-danger-700">
          {stopError}
        </p>
      )}

      <div className="mt-5 space-y-2">
        {(session.stoppable || showStopping) && !ended && (
          <Button variant="danger" block busy={stopBusy} disabled={showStopping} onClick={() => void stop()}>
            {showStopping || stopBusy ? t('session.stopping') : t('session.stop')}
          </Button>
        )}
        {serverPhase === 'completed' &&
          (session.receipt_id ? (
            <ButtonLink to={receiptPath(session.receipt_id)} block>
              {t('session.viewReceipt')}
            </ButtonLink>
          ) : (
            <p role="status" className="text-center text-sm text-slate-600">
              {t('session.receiptPreparing')}
            </p>
          ))}
        {serverPhase === 'completed' && (
          <ButtonLink to={stationChargePath(session.station.id)} variant="outline" block>
            {t('session.chargeAgain')}
          </ButtonLink>
        )}
        {serverPhase === 'failed' && (
          <ButtonLink to="/" variant="outline" block>
            {t('station.backToMap')}
          </ButtonLink>
        )}
      </div>
          </>
        }
      >
      <section className="brand-panel relative overflow-hidden rounded-tile p-6 text-white md:p-10">
        {/* Energy moves along the cable only while the server says the session is charging. */}
        <Cable flowing={charging} className="mb-6 max-h-56 w-full" />
        <div className="grid grid-cols-2 gap-x-5 gap-y-8 max-sm:grid-cols-1 max-sm:gap-y-5">
          <Kpi inverse big label={t('session.energy')} {...energy} />
          <Kpi inverse big label={t('session.cost')} {...cost} />
          <Kpi inverse label={t('session.duration')} value={formatDuration(session.duration_s + elapsed)} />
          <Kpi inverse label={t('session.power')} value={charging || serverPhase === 'charging' ? formatPowerW(session.power_w, lng) : '—'} />
        </div>
      </section>
      </Split>
    </>
  )
}

/** /session/:id: the live charging session. The server's state is the only source of "completed". */
export default function LiveSession() {
  const { t } = useTranslation()
  const { id = '' } = useParams()
  const { query, live, notFound, begin, applyResponse } = useSession(id)

  let body
  if (query.isPending) body = <LoadingBlock lines={6} />
  else if (notFound)
    body = (
      <EmptyState
        title={t('errors.session_not_found')}
        action={
          <ButtonLink to="/history" variant="outline">
            {t('session.history')}
          </ButtonLink>
        }
      />
    )
  else if (!query.data) body = <ErrorState title={t('session.loadFailed')} message={errorMessage(t, query.error)} onRetry={() => void query.refetch()} />
  else {
    body = <SessionView session={query.data} dataUpdatedAt={query.dataUpdatedAt} live={live} refreshFailed={query.isRefetchError} refetch={() => void query.refetch()} begin={begin} applyResponse={applyResponse} />
  }

  return (
    <>
      <PageHeader title={t('pages.session')} />
      {body}
    </>
  )
}
