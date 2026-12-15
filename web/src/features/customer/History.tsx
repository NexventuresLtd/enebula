import { useInfiniteQuery } from '@tanstack/react-query'
import { Wallet, Zap } from 'lucide-react'
import { useTranslation } from './i18n'
import { Badge } from '../../components/Badge'
import { Button, ButtonLink } from '../../components/Button'
import { HistoryIcon } from '../../components/icons'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { Skeleton } from '../../components/Skeleton'
import { api } from '../../lib/api'
import { errorMessage } from '../../lib/errors'
import { formatDateTime, formatKwh, formatRwf } from '../../lib/format'
import { connectorTitle } from './connectorTitle'
import type { SessionDto } from './chargingTypes'
import { receiptPath, sessionPath } from './paths'
import { phaseOf } from './sessionState'

const PAGE = 20
const TONE = { starting: 'warning', charging: 'brand', stopping: 'warning', interrupted: 'warning', finalising: 'warning', completed: 'success', failed: 'danger', unknown: 'neutral' } as const

function useSessions() {
  const query = useInfiniteQuery({
    queryKey: ['sessions'],
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) => {
      const page = await api.getPage<SessionDto[]>(`/charging/sessions?limit=${PAGE}&offset=${pageParam}`, { signal })
      const items = Array.isArray(page.data) ? page.data : []
      return { items, total: typeof page.meta?.total === 'number' ? page.meta.total : items.length }
    },
    getNextPageParam: (last, all) => {
      const loaded = all.reduce((n, p) => n + p.items.length, 0)
      return last.items.length > 0 && loaded < last.total ? loaded : undefined
    },
  })
  const pages = query.data?.pages ?? []
  return { query, sessions: pages.flatMap((p) => p.items), total: pages.length > 0 ? pages[pages.length - 1]!.total : 0 }
}

/** /history: the customer's charging sessions, newest first, each with its page and, when there is one, its receipt. */
export default function History() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const { query, sessions, total } = useSessions()

  let body
  if (query.isPending) {
    body = (
      <div role="status" aria-busy="true" className="space-y-3">
        <span className="sr-only">{t('common.loading')}</span>
        <Skeleton className="h-24 w-full" />
        <Skeleton className="h-24 w-full" />
      </div>
    )
  } else if (query.isError && sessions.length === 0) {
    body = <ErrorState title={t('history.loadFailed')} message={errorMessage(t, query.error)} onRetry={() => void query.refetch()} />
  } else if (sessions.length === 0) {
    body = (
      <EmptyState
        icon={HistoryIcon}
        title={t('history.empty')}
        action={
          <ButtonLink to="/" variant="outline">
            {t('qr.toMap')}
          </ButtonLink>
        }
      />
    )
  } else {
    body = (
      <>
        <ul aria-label={t('history.listLabel')} className="grid gap-4 md:grid-cols-2 xl:grid-cols-3 xl:gap-5">
          {sessions.map((s, i) => {
            const phase = phaseOf(s.state)
            return (
              <Reveal as="li" key={s.id} delay={(i % 3) * 70}>
                <Card lift className="flex h-full flex-col">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <p className="font-display text-lg font-semibold tracking-tight text-navy-900">{s.station.name}</p>
                      <p className="text-sm text-slate-600">{connectorTitle(t, s.connector)}</p>
                      {s.started_at && <p className="tabular text-xs text-slate-600">{formatDateTime(s.started_at, lng)}</p>}
                    </div>
                    <Badge tone={TONE[phase]}>{t(`session.state.${phase}`)}</Badge>
                  </div>
                  <p className="tabular mt-5 flex flex-wrap items-center justify-between gap-x-5 gap-y-1 rounded-3xl bg-canvas px-4 py-3.5 font-display text-lg font-semibold text-navy-900">
                    <span className="inline-flex items-center gap-1.5">
                      <Zap aria-hidden="true" className="size-4 text-brand-800" />
                      <span>{formatKwh(s.energy_wh, lng)}</span>
                    </span>
                    <span className="inline-flex items-center gap-1.5">
                      <Wallet aria-hidden="true" className="size-4 text-azure-700" />
                      <span>{formatRwf(s.cost_rwf, lng)}</span>
                    </span>
                  </p>
                  <div className="mt-auto flex flex-wrap gap-2 pt-5">
                    <ButtonLink to={sessionPath(s.id)} variant="outline" size="sm">
                      {t('history.details')}
                    </ButtonLink>
                    {s.receipt_id && (
                      <ButtonLink to={receiptPath(s.receipt_id)} variant="secondary" size="sm">
                        {t('history.receipt')}
                      </ButtonLink>
                    )}
                  </div>
                </Card>
              </Reveal>
            )
          })}
        </ul>
        {query.hasNextPage && (
          <div className="mt-4 text-center">
            <p className="tabular mb-2 text-sm text-slate-600">{t('wallet.showing', { shown: sessions.length, total })}</p>
            <Button variant="outline" busy={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
              {query.isFetchingNextPage ? t('common.loading') : t('map.loadMore')}
            </Button>
          </div>
        )}
      </>
    )
  }

  return (
    <>
      <PageHeader title={t('pages.history')} />
      {body}
    </>
  )
}
