import type { ReactNode } from 'react'
import { Activity, MapPinned, Wallet } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'
import { Cable } from './Cable'

/** A page in two columns on a wide screen: the work on one side, what helps it on the other. One column below. */
export function Split({ children, aside, asideFirst, className }: { children: ReactNode; aside: ReactNode; asideFirst?: boolean; className?: string }) {
  return (
    <div className={cn('grid items-start gap-5 xl:grid-cols-12', className)}>
      <div className={cn('min-w-0 xl:col-span-7', asideFirst && 'xl:order-last')}>{children}</div>
      <aside className={cn('min-w-0 xl:sticky xl:top-24 xl:col-span-5', asideFirst && 'max-xl:order-first')}>{aside}</aside>
    </div>
  )
}

/** The dark panel beside a form: what charging with the app gives, in three lines. Wide screens only. */
export function HowPanel() {
  const { t } = useTranslation()
  return (
    <div className="brand-panel relative hidden overflow-hidden rounded-tile p-8 text-white xl:block">
      <p className="font-display text-3xl leading-tight font-semibold tracking-tight text-balance">{t('auth.hero.customerTitle')}</p>
      <ul className="stagger mt-8 space-y-5">
        {(
          [
            [MapPinned, 'auth.hero.customer1', 'bg-mint'],
            [Wallet, 'auth.hero.customer2', 'bg-butter'],
            [Activity, 'auth.hero.customer3', 'bg-lilac'],
          ] as const
        ).map(([Icon, key, tint]) => (
          <li key={key} className="flex items-center gap-4">
            <span aria-hidden="true" className={cn('inline-flex size-12 shrink-0 items-center justify-center rounded-full text-navy-900', tint)}>
              <Icon className="size-5" />
            </span>
            {t(key)}
          </li>
        ))}
      </ul>
      <Cable className="mt-8 -mb-3 w-full" />
    </div>
  )
}
