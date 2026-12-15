import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useAuth } from '../../app/auth.store'
import { Button } from '../../components/Button'
import { Field, inputClass, TextInput } from '../../components/Field'
import { useToast } from '../../components/toast-context'
import { api, ApiError } from '../../lib/api'
import { formatKwh, formatRwf } from '../../lib/format'
import { useTranslation } from './i18n'
import { formatScaled, parseScaled } from './numbers'
import type { AdminSession } from './types'
import { ReasonDialog } from './ui'

type Kind = 'start' | 'stop' | 'resolve'
const MAX_FINAL_WH = 1_000_000

/** The charger's own stored reading, when a 409 final_energy_mismatch carries it. */
function chargerReading(err: unknown): number | null {
  return err instanceof ApiError && err.code === 'final_energy_mismatch' && typeof err.details.charger_energy_wh === 'number' ? err.details.charger_energy_wh : null
}

/**
 * What staff can do with one session, by its state: start one the customer has
 * authorized, stop one that is charging, settle or release one whose charger
 * went silent. Each needs a reason. `onResolved` gets a sentence on the outcome.
 */
export function SessionActions({ session: s, size, onResolved }: { session: AdminSession; size?: 'sm'; onResolved?: (message: string) => void }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const qc = useQueryClient()
  const toast = useToast()
  const permissions = useAuth((st) => st.user?.permissions)
  const canControl = permissions?.includes('chargers:control') ?? false
  const canResolve = permissions?.includes('wallet:adjust') ?? false
  const [kind, setKind] = useState<Kind | null>(null)
  const [settle, setSettle] = useState(true)
  const [kwh, setKwh] = useState('')

  const wh = kwh.trim() === '' ? undefined : parseScaled(kwh, 3)
  const whOk = wh === undefined || (wh !== null && wh >= s.energy_wh && wh <= MAX_FINAL_WH)

  const run = useMutation({
    mutationFn: async ({ k, reason }: { k: Kind; reason: string }): Promise<string> => {
      if (k === 'resolve') {
        const res = await api.post<AdminSession>(`/admin/sessions/${encodeURIComponent(s.id)}/resolve`, {
          reason,
          action: settle ? 'settle' : 'release',
          ...(settle && typeof wh === 'number' ? { final_energy_wh: wh } : {}),
        })
        const paid = formatRwf(res.cost_rwf - res.unbilled_rwf, lng)
        if (!settle) return t('admin.session.released', { paid })
        return t(wh === undefined ? 'admin.session.settledCharger' : 'admin.session.settledEntered', { energy: formatKwh(res.energy_wh, lng), paid })
      }
      await api.post(`/admin/chargers/${encodeURIComponent(s.charger_id)}/remote-${k}`, { reason, session_id: s.id })
      return t('admin.charger.sent')
    },
    onSuccess: (message, { k }) => {
      toast.show({ message, tone: 'success' })
      if (k === 'resolve') onResolved?.(message)
      setKind(null)
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })

  const open = (k: Kind) => {
    run.reset()
    setSettle(true)
    setKwh('')
    setKind(k)
  }
  const reading = settle ? chargerReading(run.error) : null

  return (
    <>
      {canControl && s.state === 'authorized' && (
        <Button size={size} variant="outline" onClick={() => open('start')}>
          {t('admin.session.start')}
        </Button>
      )}
      {canControl && s.state === 'charging' && (
        <Button size={size} variant="danger" onClick={() => open('stop')}>
          {t('admin.charger.stop')}
        </Button>
      )}
      {canResolve && s.state === 'reconciliation_pending' && (
        <Button size={size} onClick={() => open('resolve')}>
          {t('admin.session.resolve')}
        </Button>
      )}
      <ReasonDialog
        open={kind !== null}
        title={kind === 'start' ? t('admin.session.startTitle') : kind === 'stop' ? t('admin.charger.stopTitle') : t('admin.session.resolveTitle')}
        description={
          kind === 'start'
            ? t('admin.session.startDesc')
            : kind === 'stop'
              ? t('admin.charger.stopDesc')
              : t('admin.session.resolveDesc', { energy: formatKwh(s.energy_wh, lng), cost: formatRwf(s.cost_rwf, lng) })
        }
        confirmLabel={t('common.confirm')}
        tone={kind === 'stop' ? 'danger' : 'primary'}
        busy={run.isPending}
        error={run.error}
        extraValid={kind !== 'resolve' || !settle || whOk}
        extra={
          kind === 'resolve' ? (
            <>
              <Field label={t('admin.session.action')} hint={settle ? undefined : t('admin.session.releaseHint')}>
                {(c) => (
                  <select {...c} className={inputClass} value={settle ? 'settle' : 'release'} onChange={(e) => setSettle(e.target.value === 'settle')}>
                    <option value="settle">{t('admin.session.settle')}</option>
                    <option value="release">{t('admin.session.release')}</option>
                  </select>
                )}
              </Field>
              {settle && (
                <Field label={t('admin.session.finalKwh')} optional hint={t('admin.session.finalHint')} error={whOk ? undefined : t('admin.session.finalInvalid', { min: formatScaled(s.energy_wh, 3) })}>
                  {(c) => <TextInput {...c} inputMode="decimal" autoComplete="off" value={kwh} onChange={(e) => setKwh(e.target.value)} />}
                </Field>
              )}
              {reading !== null && (
                <div className="mb-4 rounded-lg bg-warning-50 px-3 py-2 text-sm text-warning-800">
                  <p role="status">{t('admin.session.chargerReading', { energy: `${formatScaled(reading, 3)} kWh` })}</p>
                  <Button className="mt-2" size="sm" variant="outline" onClick={() => setKwh(formatScaled(reading, 3))}>
                    {t('admin.session.useReading')}
                  </Button>
                </div>
              )}
            </>
          ) : undefined
        }
        onCancel={() => {
          run.reset()
          setKind(null)
        }}
        onConfirm={(reason) => kind && run.mutate({ k: kind, reason })}
      />
    </>
  )
}
