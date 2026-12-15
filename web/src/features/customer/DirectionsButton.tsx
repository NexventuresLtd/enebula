import { useState } from 'react'
import { useNavigate } from 'react-router'
import { useTranslation } from './i18n'
import { BottomSheet } from '../../components/BottomSheet'
import { Button, focusRing, type ButtonProps } from '../../components/Button'
import { cn } from '../../lib/cn'
import { DirectionsIcon, MapPinIcon, SmartphoneIcon } from './icons'
import { directionsUrl } from './stationFormat'
import { routeState } from './useRoute'
import type { StationDto } from './stationTypes'

function Choice({ icon: Icon, title, hint, onClick, primary }: { icon: typeof MapPinIcon; title: string; hint: string; onClick: () => void; primary?: boolean }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={cn(
        'flex w-full items-start gap-3 rounded-2xl border p-4 text-left transition-colors duration-200',
        primary ? 'border-brand-600/40 bg-brand-50 hover:bg-brand-100' : 'border-slate-200 bg-white hover:bg-slate-50',
        focusRing,
      )}
    >
      <span aria-hidden="true" className={cn('inline-flex size-10 shrink-0 items-center justify-center rounded-full', primary ? 'bg-brand-600 text-white' : 'bg-slate-100 text-navy-900')}>
        <Icon className="size-5" />
      </span>
      <span className="min-w-0">
        <span className="block font-semibold text-navy-900">{title}</span>
        <span className="block text-sm text-slate-600">{hint}</span>
      </span>
    </button>
  )
}

/**
 * Directions to a station. It asks first: draw the route on this app's own map,
 * or hand over to the maps app on the person's device. Nothing is remembered:
 * the question is asked every time.
 */
export function DirectionsButton({ station, size, variant = 'secondary', block }: { station: StationDto; size?: ButtonProps['size']; variant?: ButtonProps['variant']; block?: boolean }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [open, setOpen] = useState(false)
  const external = directionsUrl(station.lat, station.lng)
  if (!external) return null

  return (
    <>
      <Button variant={variant} size={size} block={block} onClick={() => setOpen(true)} aria-haspopup="dialog" aria-label={t('station.directionsTo', { name: station.name })}>
        <DirectionsIcon aria-hidden="true" />
        {t('station.directions')}
      </Button>
      <BottomSheet open={open} title={t('directions.chooseTitle')} onClose={() => setOpen(false)}>
        <p className="mb-4 text-sm text-slate-700">{t('directions.chooseBody', { name: station.name })}</p>
        <div className="space-y-3">
          <Choice
            primary
            icon={MapPinIcon}
            title={t('directions.ours')}
            hint={t('directions.oursHint')}
            onClick={() => {
              setOpen(false)
              void navigate('/', { state: routeState(station) })
            }}
          />
          <Choice
            icon={SmartphoneIcon}
            title={t('directions.theirs')}
            hint={t('directions.theirsHint')}
            onClick={() => {
              setOpen(false)
              window.open(external, '_blank', 'noopener,noreferrer')
            }}
          />
        </div>
      </BottomSheet>
    </>
  )
}
