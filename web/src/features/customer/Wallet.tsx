import { useTranslation } from './i18n'
import { Badge } from '../../components/Badge'
import { Button, ButtonLink } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock, Skeleton } from '../../components/Skeleton'
import { errorMessage } from '../../lib/errors'
import { formatDateTime, formatRwf, formatRwfParts, formatSignedRwf } from '../../lib/format'
import type { LedgerEntryDto } from './chargingTypes'
import { SetPasswordBanner, VerifyBanner } from './AccountBanners'
import { useLedger, useWallet } from './useWallet'

const KNOWN_TYPES = new Set(['deposit', 'charge', 'refund', 'reversal', 'adjustment'])

function LedgerRow({ entry, lng }: { entry: LedgerEntryDto; lng: string }) {
  const { t } = useTranslation()
  const type = KNOWN_TYPES.has(entry.type) ? entry.type : 'other'
  return (
    <li className="flex items-start justify-between gap-3 py-3">
      <div className="min-w-0">
        <p className="font-semibold text-slate-900">{t(`wallet.entryType.${type}`)}</p>
        {entry.note && <p className="text-sm break-words text-slate-600">{entry.note}</p>}
        <p className="tabular text-xs text-slate-500">{formatDateTime(entry.created_at, lng)}</p>
      </div>
      <div className="shrink-0 text-right">
        <p className={entry.amount < 0 ? 'tabular font-semibold text-slate-900' : 'tabular font-semibold text-brand-800'}>{formatSignedRwf(entry.amount, lng)}</p>
        <p className="tabular text-xs text-slate-500">{t('wallet.balanceAfter', { amount: formatRwf(entry.balance_after, lng) })}</p>
      </div>
    </li>
  )
}

/** /wallet: the balance, the PIN's state and the ledger. */
export default function Wallet() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const wallet = useWallet()
  const ledger = useLedger()
  const w = wallet.data

  return (
    <>
      <PageHeader title={t('wallet.title')} />
      <VerifyBanner />
      <SetPasswordBanner />

      {wallet.isPending ? (
        <LoadingBlock lines={4} />
      ) : wallet.isError ? (
        <ErrorState title={t('wallet.loadFailed')} message={errorMessage(t, wallet.error)} onRetry={() => void wallet.refetch()} />
      ) : (
        w && (
          <>
            <Card>
              <Kpi label={t('wallet.available')} {...formatRwfParts(w.balance.available, lng)} />
              <dl className="mt-3 divide-y divide-slate-100">
                {(
                  [
                    [t('wallet.held'), w.balance.held],
                    [t('wallet.total'), w.balance.total],
                  ] as const
                ).map(([k, v]) => (
                  <div key={k} className="flex items-baseline justify-between gap-4 py-2">
                    <dt className="text-sm text-slate-500">{k}</dt>
                    <dd className="tabular text-sm font-semibold text-slate-900">{formatRwf(v, lng)}</dd>
                  </div>
                ))}
              </dl>
              <div className="mt-4">
                <ButtonLink to="/wallet/topup" block>
                  {t('wallet.topUp')}
                </ButtonLink>
              </div>
            </Card>

            <SectionHeader>{t('wallet.pinTitle')}</SectionHeader>
            <Card>
              {w.pin_locked && (
                <div role="status" className="mb-3 rounded-lg bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
                  <Badge tone="warning" className="mr-2">
                    {t('wallet.locked')}
                  </Badge>
                  {t('errors.pin_locked')}
                </div>
              )}
              {w.has_pin ? (
                <div className="flex items-center justify-between gap-3">
                  <p className="text-sm text-slate-700">{t('wallet.pinIsSet')}</p>
                  <ButtonLink to="/wallet/pin" variant="outline" size="sm">
                    {t('wallet.changePin')}
                  </ButtonLink>
                </div>
              ) : (
                <>
                  <p className="mb-3 text-sm text-slate-700">{t('wallet.pinNeeded')}</p>
                  <ButtonLink to="/wallet/pin" block>
                    {t('wallet.setPin')}
                  </ButtonLink>
                </>
              )}
            </Card>
          </>
        )
      )}

      <SectionHeader>{t('wallet.activity')}</SectionHeader>
      {ledger.isPending ? (
        <div role="status" aria-busy="true" className="space-y-3">
          <span className="sr-only">{t('common.loading')}</span>
          <Skeleton className="h-14 w-full" />
          <Skeleton className="h-14 w-full" />
        </div>
      ) : ledger.isError && ledger.entries.length === 0 ? (
        <ErrorState title={t('wallet.activityFailed')} message={errorMessage(t, ledger.error)} onRetry={ledger.refetch} />
      ) : ledger.entries.length === 0 ? (
        <EmptyState title={t('wallet.activityEmpty')} />
      ) : (
        <Card className="py-2">
          <ul aria-label={t('wallet.activityLabel')} className="divide-y divide-slate-100">
            {ledger.entries.map((e) => (
              <LedgerRow key={e.id} entry={e} lng={lng} />
            ))}
          </ul>
          {ledger.hasNextPage && (
            <div className="border-t border-slate-100 pt-3 pb-2 text-center">
              <p className="tabular mb-2 text-sm text-slate-600">{t('wallet.showing', { shown: ledger.entries.length, total: ledger.total })}</p>
              <Button variant="outline" block busy={ledger.isFetchingNextPage} onClick={ledger.fetchNextPage}>
                {ledger.isFetchingNextPage ? t('common.loading') : t('map.loadMore')}
              </Button>
            </div>
          )}
        </Card>
      )}
    </>
  )
}
