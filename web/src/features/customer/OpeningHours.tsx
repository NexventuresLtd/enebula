import { useTranslation } from './i18n'
import { cn } from '../../lib/cn'
import { todayKey } from './stationFormat'
import { WEEKDAYS, type OpeningHoursDto } from './stationTypes'

/**
 * The opening hours: "Open 24 hours", "not provided", or a table of the seven
 * weekdays (names translated) with today's row marked.
 */
export function OpeningHours({ hours, now }: { hours: OpeningHoursDto | null; now?: Date }) {
  const { t } = useTranslation()
  if (!hours) return <p className="text-sm text-slate-600">{t('station.hoursUnknown')}</p>
  if (hours['24h']) return <p className="text-sm font-semibold text-slate-900">{t('station.open24')}</p>
  const today = todayKey(now ?? new Date())
  return (
    <table className="w-full text-sm">
      <caption className="sr-only">{t('station.hours')}</caption>
      <tbody className="divide-y divide-slate-200/70">
        {WEEKDAYS.map((day) => {
          const h = hours[day]
          const isToday = day === today
          return (
            <tr key={day} aria-current={isToday ? 'date' : undefined} className={cn(isToday && 'bg-brand-50 font-semibold text-brand-900')}>
              <th scope="row" className="py-2 pr-3 pl-2 text-left font-[inherit]">
                {t(`station.days.${day}`)}
                {isToday && <span className="ml-2 rounded-full bg-brand-100 px-2 py-0.5 text-xs font-semibold text-brand-800">{t('station.today')}</span>}
              </th>
              <td className="tabular py-2 pr-2 text-right">{!h || h === 'closed' ? t('station.closed') : `${h.open}–${h.close}`}</td>
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}
