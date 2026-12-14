import { useTranslation } from './i18n'
import { cn } from '../../lib/cn'

/** Amenities as small chips; known keys are translated, anything else is shown as given. */
export function AmenityChips({ amenities, className }: { amenities: string[]; className?: string }) {
  const { t } = useTranslation()
  return (
    <ul className={cn('flex flex-wrap gap-1.5', className)}>
      {amenities.filter((raw) => raw.trim() !== '').map((raw) => {
        const key = raw.trim().toLowerCase().replace(/[\s-]+/g, '_')
        return (
          <li key={raw} className="rounded-full bg-slate-100 px-2.5 py-0.5 text-xs font-medium text-slate-700">
            {t(`amenity.${key}`, { defaultValue: raw })}
          </li>
        )
      })}
    </ul>
  )
}
