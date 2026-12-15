import { ArrowDownLeft, Plus, ReceiptText, Scale, Undo2, Zap, type LucideIcon } from 'lucide-react'
import { useTranslation } from './i18n'
import { Badge } from '../../components/Badge'
import { Button, ButtonLink } from '../../components/Button'
import { Cable } from '../../components/Cable'
import { Card, SectionHeader } from '../../components/Card'
import { CountUp } from '../../components/CountUp'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { IconTile, type TileTone } from '../../components/IconTile'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock, Skeleton } from '../../components/Skeleton'
import { errorMessage } from '../../lib/errors'
import { formatDateTime, formatRwf, formatRwfParts, formatSignedRwf } from '../../lib/format'
import type { LedgerEntryDto } from './chargingTypes'
import { SetPasswordBanner, VerifyBanner } from './AccountBanners'
import { useLedger, useWallet } from './useWallet'

type EntryType = 'deposit' | 'charge' | 'refund' | 'reversal' | 'adjustment' | 'other'
const ENTRY_ICON: Record<EntryType, { icon: LucideIcon; tone: TileTone }> = {
  deposit: { icon: ArrowDownLeft, tone: 'brand' },
  charge: { icon: Zap, tone: 'navy' },
  refund: { icon: Undo2, tone: 'azure' },
  reversal: { icon: Undo2, tone: 'warning' },
  adjustment: { icon: Scale, tone: 'neutral' },
  other: { icon: ReceiptText, tone: 'neutral' },
}

function LedgerRow({ entry, lng }: { entry: LedgerEntryDto; lng: string }) {
  const { t } = useTranslation()
  const type = Object.hasOwn(ENTRY_ICON, entry.type) ? (entry.type as EntryType) : 'other'
  return (
    <li className="flex items-start gap-3 py-3">
      <IconTile {...ENTRY_ICON[type]} />
      <div className="min-w-0 flex-1">
        <p className="font-semibold text-slate-900">{t(`wallet.entryType.${type}`)}</p>
        {entry.note && <p className="text-sm break-words text-slate-600">{entry.note}</p>}
        <p className="tabular text-xs text-slate-600">{formatDateTime(entry.created_at, lng)}</p>
      </div>
      <div className="shrink-0 text-right">
        <p className={entry.amount < 0 ? 'tabular font-semibold text-slate-900' : 'tabular font-semibold text-brand-800'}>{formatSignedRwf(entry.amount, lng)}</p>
        <p className="tabular text-xs text-slate-600">{t('wallet.balanceAfter', { amount: formatRwf(entry.balance_after, lng) })}</p>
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

      <div className="grid items-start gap-5 xl:grid-cols-12">
      <div className="min-w-0 xl:sticky xl:top-24 xl:col-span-5">
      {wallet.isPending ? (
        <LoadingBlock lines={4} />
      ) : wallet.isError ? (
        <ErrorState title={t('wallet.loadFailed')} message={errorMessage(t, wallet.error)} onRetry={() => void wallet.refetch()} />
      ) : (
        w && (
          <>
            <section className="brand-panel relative overflow-hidden animate-rise rounded-tile p-6 text-white md:p-8">
              <Cable className="pointer-events-none absolute -top-3 -right-16 w-96 opacity-45" />
              <Kpi inverse big label={t('wallet.available')} value={<CountUp value={w.balance.available} format={(n) => formatRwfParts(n, lng).value} />} unit="RWF" className="relative" />
              <dl className="relative mt-5 grid grid-cols-2 gap-4 border-t border-white/15 pt-4">
                {(
                  [
                    [t('wallet.held'), w.balance.held],
                    [t('wallet.total'), w.balance.total],
                  ] as const
                ).map(([k, v]) => (
                  <div key={k}>
                    <dt className="text-xs text-slate-200">{k}</dt>
                    <dd className="tabular mt-0.5 font-display text-xl font-semibold">{formatRwf(v, lng)}</dd>
                  </div>
                ))}
              </dl>
              <ButtonLink to="/wallet/topup" variant="secondary" block className="relative mt-5">
                <Plus aria-hidden="true" />
                {t('wallet.topUp')}
              </ButtonLink>
            </section>

            <SectionHeader>{t('wallet.pinTitle')}</SectionHeader>
            <Card>
              {w.pin_locked && (
                <div role="status" className="mb-3 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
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

      </div>
      <div className="min-w-0 xl:col-span-7">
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
          <ul aria-label={t('wallet.activityLabel')} className="divide-y divide-slate-200/70">
            {ledger.entries.map((e) => (
              <LedgerRow key={e.id} entry={e} lng={lng} />
            ))}
          </ul>
          {ledger.hasNextPage && (
            <div className="border-t border-slate-200/70 pt-3 pb-2 text-center">
              <p className="tabular mb-2 text-sm text-slate-600">{t('wallet.showing', { shown: ledger.entries.length, total: ledger.total })}</p>
              <Button variant="outline" block busy={ledger.isFetchingNextPage} onClick={ledger.fetchNextPage}>
                {ledger.isFetchingNextPage ? t('common.loading') : t('map.loadMore')}
              </Button>
            </div>
          )}
        </Card>
      )}
      </div>
      </div>
    </>
  )
}
