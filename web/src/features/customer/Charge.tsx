import { useRef, useState, type FormEvent } from 'react'
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from './i18n'
import { Button, ButtonLink } from '../../components/Button'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { FormError } from '../../components/FormError'
import { Split } from '../../components/Split'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock } from '../../components/Skeleton'
import { api, ApiError } from '../../lib/api'
import { reloadUser } from '../../lib/auth'
import { errorMessage } from '../../lib/errors'
import { formatRwf } from '../../lib/format'
import { VerifyBanner } from './AccountBanners'
import { BackLink } from './BackLink'
import { chargingErrorMessage } from './chargeErrors'
import type { SessionDto } from './chargingTypes'
import { connectorTitle } from './connectorTitle'
import { IntentKey, isDefinitiveRefusal } from './idempotency'
import { isPin } from './inputs'
import { sessionPath, stationChargePath, stationPath, topupPath } from './paths'
import { PinField } from './PinField'
import { sessionKey } from './useSession'
import { formatKw, formatPricePerKwh, isStartable } from './stationFormat'
import { StatusBadge } from './StatusBadge'
import { useQrTarget } from './useQrTarget'
import { useStation } from './useStation'
import { useWallet, walletKey } from './useWallet'
import type { ConnectorDto, StationDto } from './stationTypes'

/** What goes wrong at start, by API error code, and what the person can do next. */
const NEEDS_TOP_UP = new Set(['balance_too_low', 'phone_unverified'])
const NEEDS_OTHER_CONNECTOR = new Set(['connector_busy', 'connector_unavailable', 'connector_reserved', 'charger_offline', 'tariff_unavailable', 'qr_mismatch'])

type Target =
  | { status: 'loading' }
  | { status: 'error'; retry: () => void; error: unknown }
  | { status: 'none' }
  | { status: 'not-active' }
  | { status: 'station-gone' }
  | { status: 'wrong-connector' }
  | { status: 'ready'; station: StationDto; connector: ConnectorDto; qrKind: 'connector' | 'station' | null }

/** Which connector this page is about, learned from the sticker's token or, from the map, from the station. */
function useTarget(connectorId: string, qr: string | null, stationParam: string | null): Target {
  const sticker = useQrTarget(qr ?? '', !!qr)
  const station = useStation(stationParam ?? '', !qr && !!stationParam)

  if (qr) {
    if (sticker.isPending) return { status: 'loading' }
    if (sticker.isError) {
      return sticker.error instanceof ApiError && sticker.error.status === 404
        ? { status: 'not-active' }
        : { status: 'error', error: sticker.error, retry: () => void sticker.refetch() }
    }
    const t = sticker.data
    if (t.kind === 'connector' && t.connector.id !== connectorId) return { status: 'wrong-connector' }
    const connector = t.station.connectors.find((c) => c.id === connectorId) ?? (t.kind === 'connector' ? t.connector : undefined)
    return connector ? { status: 'ready', station: t.station, connector, qrKind: t.kind } : { status: 'wrong-connector' }
  }
  if (stationParam) {
    if (station.isPending) return { status: 'loading' }
    if (station.isError && !station.data) {
      return station.error instanceof ApiError && station.error.status === 404
        ? { status: 'station-gone' }
        : { status: 'error', error: station.error, retry: () => void station.refetch() }
    }
    const connector = station.data?.connectors.find((c) => c.id === connectorId)
    return station.data && connector ? { status: 'ready', station: station.data, connector, qrKind: null } : { status: 'wrong-connector' }
  }
  return { status: 'none' }
}

function ChargeForm({ station, connector, qr, qrKind }: { station: StationDto; connector: ConnectorDto; qr: string | null; qrKind: 'connector' | 'station' | null }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const navigate = useNavigate()
  const here = useLocation()
  const qc = useQueryClient()
  const wallet = useWallet()
  const w = wallet.data
  const [pin, setPin] = useState('')
  const [pinError, setPinError] = useState<string | undefined>()
  const [failure, setFailure] = useState<{ code: string; message: string; pinLocked: boolean } | null>(null)
  const [busy, setBusy] = useState(false)
  const intent = useRef(new IntentKey())
  const inFlight = useRef(false)
  const pinRef = useRef<HTMLInputElement>(null)

  const noPin = w !== undefined && !w.has_pin
  const locked = w !== undefined && w.pin_locked
  const occupied = station.status_verified && !isStartable(connector.status)
  const blocked = noPin || locked || occupied
  // An empty wallet cannot start a session: say so before the PIN, with the way to fix it and the way back.
  const empty = w !== undefined && w.balance.available <= 0
  const topUpHref = topupPath(here.pathname + here.search)

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (inFlight.current || blocked) return
    setFailure(null)
    if (!isPin(pin)) {
      setPinError(t('errors.invalid_pin'))
      return
    }
    setPinError(undefined)
    inFlight.current = true
    setBusy(true)
    try {
      const session = await api.post<SessionDto>(
        '/charging/sessions',
        { connector_id: connector.id, pin, ...(qr ? { qr_token: qr } : {}) },
        // The PIN is part of the intent: an edited PIN is a new request and gets a new key.
        { idempotencyKey: intent.current.get(`${connector.id}|${pin}`) },
      )
      intent.current.settle()
      qc.setQueryData(sessionKey(session.id), session)
      void qc.invalidateQueries({ queryKey: walletKey })
      navigate(sessionPath(session.id), { replace: true })
    } catch (err) {
      if (isDefinitiveRefusal(err)) {
        intent.current.settle()
        setPin('') // kept only for a retry after no answer
      }
      const code = err instanceof ApiError ? err.code : 'network_error'
      const pinLocked = code === 'pin_locked' || (err instanceof ApiError && code === 'wrong_pin' && err.details.attempts_left === 0)
      setFailure({ code, message: chargingErrorMessage(t, err), pinLocked })
      if (code === 'wrong_pin') pinRef.current?.focus()
      // The API says the number is not verified: make the app agree (banner, top-up explanation).
      if (code === 'phone_unverified') void reloadUser().catch(() => {})
    } finally {
      inFlight.current = false
      setBusy(false)
    }
  }

  const price = connector.price_per_kwh
  const chooseAnother = stationChargePath(station.id) + (qrKind === 'station' && qr ? `?qr=${encodeURIComponent(qr)}` : '')

  return (
    <Split
      asideFirst
      aside={
        <>
      <Card>
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <p className="text-base font-semibold text-navy-900">{station.name}</p>
            <p className="text-sm text-slate-600">{station.address}</p>
          </div>
          <StatusBadge status={connector.status} />
        </div>
        <p className="mt-3 font-semibold text-slate-900">{connectorTitle(t, connector)}</p>
        <p className="tabular text-sm text-slate-600">
          {t(`connectorType.${connector.type}`, { defaultValue: connector.type })} · {formatKw(connector.max_power_kw, lng)} ·{' '}
          {price === null ? t('station.priceUnknown') : formatPricePerKwh(price, lng)}
        </p>
        {price !== null && <p className="text-xs text-slate-600">{t('charge.vatIncluded')}</p>}
        <div className="mt-3">
          <ButtonLink to={stationPath(station.id)} variant="outline" size="sm">
            {t('station.details')}
          </ButtonLink>
        </div>
      </Card>

        </>
      }
    >
      {/* The refusal itself carries this message (with the top-up link) once the API has said it. */}
      {failure?.code !== 'phone_unverified' && (
        <div className="mt-4">
          <VerifyBanner />
        </div>
      )}

      <div className="mt-4 flex items-baseline justify-between gap-3 px-1">
        <span className="text-sm text-slate-600">{t('charge.balance')}</span>
        <span className="tabular text-sm font-semibold text-slate-900">{w ? formatRwf(w.balance.available, lng) : '…'}</span>
      </div>

      {occupied && (
        <div role="status" className="mt-4 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
          <p>{t('charge.notFree')}</p>
          <ButtonLink to={chooseAnother} variant="outline" size="sm" className="mt-2">
            {t('charge.chooseAnother')}
          </ButtonLink>
        </div>
      )}
      {empty && !noPin && !locked && (
        <div role="status" className="mt-4 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
          <p>{t('charge.walletEmpty')}</p>
          <ButtonLink to={topUpHref} size="sm" className="mt-2">
            {t('wallet.topUp')}
          </ButtonLink>
        </div>
      )}
      {noPin && (
        <div role="status" className="mt-4 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
          <p>{t('wallet.pinNeeded')}</p>
          <ButtonLink to="/wallet/pin" variant="outline" size="sm" className="mt-2">
            {t('wallet.setPin')}
          </ButtonLink>
        </div>
      )}
      {locked && (
        <div role="status" className="mt-4 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
          <p>{t('errors.pin_locked')}</p>
        </div>
      )}

      <Card className="mt-4">
      <form onSubmit={submit} noValidate>
        <PinField label={t('charge.pin')} hint={t('charge.pinHint')} value={pin} onChange={setPin} error={pinError} inputRef={pinRef} autoFocus />
        <FormError>{failure?.message}</FormError>
        {/* The "forgot your PIN" help appears once, whether the wallet was found locked or the start just locked it. */}
        {(locked || failure?.pinLocked) && (
          <p className="mb-3 text-sm text-slate-700">{t('charge.pinLockedHelp')}</p>
        )}
        {failure && NEEDS_TOP_UP.has(failure.code) && (
          <ButtonLink to={topUpHref} variant="outline" block className="mb-3">
            {t('wallet.topUp')}
          </ButtonLink>
        )}
        {failure?.code === 'no_pin' && (
          <ButtonLink to="/wallet/pin" variant="outline" block className="mb-3">
            {t('wallet.setPin')}
          </ButtonLink>
        )}
        {failure && NEEDS_OTHER_CONNECTOR.has(failure.code) && (
          <ButtonLink to={chooseAnother} variant="outline" block className="mb-3">
            {t('charge.chooseAnother')}
          </ButtonLink>
        )}
        <Button type="submit" block busy={busy} disabled={blocked}>
          {busy ? t('charge.starting') : t('charge.start')}
        </Button>
        <p className="mt-3 text-xs leading-5 text-slate-600">{t('charge.holdNote')}</p>
      </form>
      </Card>
    </Split>
  )
}

/**
 * /charge/:connectorId: the PIN step of the charge flow. The context comes from
 * the sticker (`?qr=` token) or, from the map, from the station (`?station=`).
 * One Idempotency-Key per start (kept for a retry after no answer), one request
 * at a time, and every refusal is a translated message by `error.code`.
 */
export default function Charge() {
  const { t } = useTranslation()
  const { connectorId = '' } = useParams()
  const [params] = useSearchParams()
  const qr = params.get('qr')
  const target = useTarget(connectorId, qr, params.get('station'))

  let body
  switch (target.status) {
    case 'loading':
      body = <LoadingBlock lines={5} />
      break
    case 'error':
      body = <ErrorState title={t('charge.loadFailed')} message={errorMessage(t, target.error)} onRetry={target.retry} />
      break
    case 'not-active':
      body = (
        <EmptyState
          title={t('qr.notFoundTitle')}
          description={t('qr.notFoundBody')}
          action={
            <ButtonLink to="/" variant="outline">
              {t('qr.toMap')}
            </ButtonLink>
          }
        />
      )
      break
    case 'station-gone':
      body = (
        <EmptyState
          title={t('station.notFoundTitle')}
          description={t('station.notFoundBody')}
          action={
            <ButtonLink to="/" variant="outline">
              {t('station.backToMap')}
            </ButtonLink>
          }
        />
      )
      break
    case 'wrong-connector':
      body = (
        <EmptyState
          title={qr ? t('charge.wrongConnectorTitle') : t('charge.connectorGoneTitle')}
          description={qr ? t('charge.wrongConnectorBody') : t('charge.connectorGoneBody')}
          action={
            qr ? (
              <ButtonLink to={`/c/${encodeURIComponent(qr)}`} variant="outline">
                {t('charge.backToQr')}
              </ButtonLink>
            ) : (
              <ButtonLink to="/" variant="outline">
                {t('qr.toMap')}
              </ButtonLink>
            )
          }
        />
      )
      break
    case 'none':
      body = (
        <EmptyState
          title={t('charge.whichChargerTitle')}
          description={t('charge.whichChargerBody')}
          action={
            <ButtonLink to="/" variant="outline">
              {t('qr.toMap')}
            </ButtonLink>
          }
        />
      )
      break
    case 'ready':
      body = <ChargeForm key={connectorId} station={target.station} connector={target.connector} qr={qr} qrKind={target.qrKind} />
      break
  }

  return (
    <>
      <BackLink />
      <PageHeader title={t('pages.charge')} />
      {body}
    </>
  )
}

