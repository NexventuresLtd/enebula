import { Navigate, useParams } from 'react-router'
import { useTranslation } from './i18n'
import { ButtonLink } from '../../components/Button'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { HowPanel, Split } from '../../components/Split'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock } from '../../components/Skeleton'
import { ApiError } from '../../lib/api'
import { errorMessage } from '../../lib/errors'
import { ConnectorChoice } from './ConnectorChoice'
import { chargePath } from './paths'
import { useQrTarget } from './useQrTarget'

/**
 * /c/:token: where a charger's QR sticker opens (public: no sign-in needed to
 * look). A connector sticker goes straight to that connector's charge page
 * (signing in first, then coming back); a station sticker lists the station's
 * connectors to choose from. An unknown, replaced or revoked code is one
 * message: "not active".
 */
export default function QrLanding() {
  const { t } = useTranslation()
  const { token = '' } = useParams()
  const q = useQrTarget(token)

  if (q.isPending) return <LoadingBlock lines={4} />
  if (q.isError) {
    if (q.error instanceof ApiError && q.error.status === 404) {
      return (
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
    }
    return <ErrorState title={t('qr.loadFailed')} message={errorMessage(t, q.error)} onRetry={() => void q.refetch()} />
  }

  const target = q.data
  if (target.kind === 'connector') return <Navigate to={chargePath(target.connector.id, { qr: token })} replace />

  const { station } = target
  const free = station.connectors.some((c) => c.status === 'available' || c.status === 'preparing')
  return (
    <>
      <PageHeader title={station.name} subtitle={station.address} />
      <p className="mb-3 text-sm text-slate-700">{t('qr.stationHint')}</p>
      <Split aside={<HowPanel />}>
      <Card className="py-2">
        <ConnectorChoice connectors={station.connectors} hrefFor={(c) => chargePath(c.id, { qr: token })} />
        {!free && <p className="border-t border-slate-200/70 pt-3 pb-1 text-sm text-slate-700">{t('qr.nothingFree')}</p>}
      </Card>
      </Split>
    </>
  )
}
