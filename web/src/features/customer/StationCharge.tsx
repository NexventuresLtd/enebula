import { useState } from 'react'
import { Navigate, useParams, useSearchParams } from 'react-router'
import { useTranslation } from './i18n'
import { ButtonLink } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { HowPanel, Split } from '../../components/Split'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock } from '../../components/Skeleton'
import { ApiError } from '../../lib/api'
import { errorMessage } from '../../lib/errors'
import { BackLink } from './BackLink'
import { ConnectorChoice } from './ConnectorChoice'
import { chargePath, stationPath } from './paths'
import { StaleNote } from './StaleNote'
import { isStartable } from './stationFormat'
import type { StationDto } from './stationTypes'
import { useStation } from './useStation'

/** The connectors a customer can start on right now. */
const startable = (s: StationDto) => s.connectors.filter((c) => isStartable(c.status))

/**
 * /stations/:id/charge: what a pin or a list row on the map opens (R107). Choose
 * the connector, then the PIN. With exactly one connector to start on, the
 * choice is skipped. That is decided once, when the station first arrives: a
 * connector freeing up or filling later never moves the page under the person.
 * `?qr=` (a station sticker's token) is carried on to the charge page.
 */
export default function StationCharge() {
  const { t } = useTranslation()
  const { id = '' } = useParams()
  const [params] = useSearchParams()
  const qr = params.get('qr')
  const q = useStation(id)
  const [skipped, setSkipped] = useState<string | null | undefined>(undefined)

  // Decided once, on the first answer (derived during render, not in an effect).
  if (skipped === undefined && q.data) {
    const open = startable(q.data)
    setSkipped(open.length === 1 ? open[0]!.id : null)
  }
  if (skipped) return <Navigate to={chargePath(skipped, qr ? { qr } : { station: id })} replace />

  const station = q.data
  let body
  if (q.isPending) body = <LoadingBlock lines={5} />
  else if (q.isError && q.error instanceof ApiError && q.error.status === 404) {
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
  } else if (!station) body = <ErrorState title={t('station.loadFailed')} message={errorMessage(t, q.error)} onRetry={() => void q.refetch()} />
  else {
    body = (
      <>
        <div className={q.isRefetchError ? 'mb-4' : undefined}>
          <StaleNote updatedAt={q.isRefetchError ? q.dataUpdatedAt : null} />
        </div>
        <p className="mb-3 text-sm text-slate-700">{t('qr.stationHint')}</p>
        <SectionHeader count={station.connectors.length}>{t('station.connectors')}</SectionHeader>
        <Card className="py-2">
          <ConnectorChoice connectors={station.connectors} hrefFor={(c) => chargePath(c.id, qr ? { qr } : { station: station.id })} />
          {startable(station).length === 0 && <p className="border-t border-slate-200/70 pt-3 pb-1 text-sm text-slate-700">{t('qr.nothingFree')}</p>}
        </Card>
        <div className="mt-4">
          <ButtonLink to={stationPath(station.id)} variant="outline" block>
            {t('station.details')}
          </ButtonLink>
        </div>
      </>
    )
  }

  return (
    <>
      <BackLink />
      <PageHeader title={station?.name ?? t('pages.charge')} subtitle={station?.address} />
      <Split aside={<HowPanel />}>{body}</Split>
    </>
  )
}
