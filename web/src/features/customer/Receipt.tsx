import { useRef, useState } from 'react'
import { useParams } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { Download } from 'lucide-react'
import { useTranslation } from './i18n'
import { Badge } from '../../components/Badge'
import { Button, ButtonLink } from '../../components/Button'
import { Cable } from '../../components/Cable'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { FormError } from '../../components/FormError'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { Split } from '../../components/Split'
import { LoadingBlock } from '../../components/Skeleton'
import { api, ApiError } from '../../lib/api'
import { saveBlob } from '../../lib/download'
import { errorMessage } from '../../lib/errors'
import { formatBpsPercent, formatDateTime, formatDuration, formatKwh, formatRwf, formatRwfParts } from '../../lib/format'
import { BackLink } from './BackLink'
import type { ReceiptDto } from './chargingTypes'
import { formatPricePerKwh } from './stationFormat'

const receiptKey = (id: string) => ['receipt', id] as const

/** The only payment method the API names today; others are shown as the API wrote them. */
const KNOWN_METHODS: Record<string, string> = { 'Prepaid wallet': 'receipt.prepaidWallet' }

function Content({ receipt }: { receipt: ReceiptDto }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const inFlight = useRef(false)

  async function download() {
    if (inFlight.current) return
    inFlight.current = true
    setBusy(true)
    setError(null)
    try {
      // An authenticated request, so the file is only ever the signed-in customer's own.
      const pdf = await api.blob(`/receipts/${encodeURIComponent(receipt.id)}/pdf`)
      saveBlob(pdf, `receipt-${receipt.number}.pdf`)
    } catch (err) {
      setError(err instanceof ApiError && err.code === 'temporarily_unavailable' ? t('receipt.pdfUnavailable') : errorMessage(t, err))
    } finally {
      inFlight.current = false
      setBusy(false)
    }
  }

  const method = KNOWN_METHODS[receipt.payment_method]
  const rows: [string, React.ReactNode][] = [
    [
      t('receipt.station'),
      <span key="s" className="block">
        <span className="block">{receipt.station.name}</span>
        <span className="block text-xs font-normal text-slate-600">{receipt.station.address}</span>
      </span>,
    ],
    [t('receipt.connector'), String(receipt.connector.number)],
    [t('receipt.customer'), receipt.customer.phone_masked],
    [t('receipt.started'), formatDateTime(receipt.started_at, lng)],
    [t('receipt.ended'), formatDateTime(receipt.ended_at, lng)],
    [t('receipt.duration'), formatDuration(receipt.duration_s)],
    [t('receipt.energy'), formatKwh(receipt.energy_wh, lng)],
    [t('receipt.unitPrice'), formatPricePerKwh(receipt.unit_price_rwf_kwh, lng)],
    [t('receipt.subtotal'), formatRwf(receipt.subtotal_rwf, lng)],
    [t('receipt.vat', { rate: formatBpsPercent(receipt.vat_bps, lng) }), formatRwf(receipt.vat_rwf, lng)],
    [t('receipt.method'), method ? t(method) : receipt.payment_method],
    [t('receipt.reference'), receipt.payment_reference],
  ]

  return (
    <>
      <PageHeader title={t('pages.receipt')} subtitle={receipt.number} />
      {receipt.simulated && (
        <div className="mb-3">
          <Badge tone="info" title={t('station.simulatedNote')}>
            {t('station.simulated')}
          </Badge>
        </div>
      )}
      <Split
        asideFirst
        aside={
          <>
            <section className="brand-panel relative animate-rise overflow-hidden rounded-tile p-6 text-white md:p-8">
              <Cable flowing={false} className="pointer-events-none absolute -right-16 -bottom-4 w-96 opacity-45" />
              <Kpi inverse big label={t('receipt.total')} {...formatRwfParts(receipt.total_rwf, lng)} className="relative pb-16" />
            </section>
      {receipt.fiscal_status === 'not_ebm' && <p className="mt-3 text-sm text-slate-600">{t('receipt.notEbm')}</p>}
      <div className="mt-5">
        <FormError>{error}</FormError>
        <Button block busy={busy} onClick={() => void download()}>
          {!busy && <Download aria-hidden="true" />}
          {busy ? t('receipt.preparingPdf') : t('receipt.downloadPdf')}
        </Button>
      </div>
          </>
        }
      >
        <Card>
        <dl className="mt-3 divide-y divide-slate-200/70">
          {rows.map(([k, v]) => (
            <div key={k} className="flex items-baseline justify-between gap-4 py-2">
              <dt className="text-sm text-slate-600">{k}</dt>
              <dd className="tabular text-right text-sm font-semibold break-words text-slate-900">{v}</dd>
            </div>
          ))}
        </dl>
      </Card>
      </Split>
    </>
  )
}

/** /receipts/:id: a receipt for a completed session, with its PDF. */
export default function Receipt() {
  const { t } = useTranslation()
  const { id = '' } = useParams()
  const q = useQuery({ queryKey: receiptKey(id), queryFn: ({ signal }) => api.get<ReceiptDto>(`/receipts/${encodeURIComponent(id)}`, { signal }) })

  let body
  if (q.isPending) body = <LoadingBlock lines={6} />
  else if (q.isError && q.error instanceof ApiError && q.error.status === 404) {
    body = (
      <EmptyState
        title={t('receipt.notFound')}
        action={
          <ButtonLink to="/history" variant="outline">
            {t('session.history')}
          </ButtonLink>
        }
      />
    )
  } else if (!q.data) body = <ErrorState title={t('receipt.loadFailed')} message={errorMessage(t, q.error)} onRetry={() => void q.refetch()} />
  else body = <Content receipt={q.data} />

  return (
    <>
      <BackLink to="/history" label={t('session.history')} />
      {body}
    </>
  )
}
