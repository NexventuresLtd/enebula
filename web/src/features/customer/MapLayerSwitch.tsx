import { useId, type RefObject } from 'react'
import { cn } from '../../lib/cn'
import { useTranslation } from './i18n'
import type { MapLayer } from './mapLayers'

const LAYERS: { value: MapLayer; label: string }[] = [
  { value: 'map', label: 'map.layerMap' },
  { value: 'satellite', label: 'map.layerSatellite' },
]

/**
 * The Map / Satellite switch: a segmented control made of two native radio
 * buttons, so the arrow keys move between them and a screen reader announces
 * "Map, radio button, 1 of 2". Each segment is at least 44 px tall and wide.
 */
export function MapLayerSwitch({
  value,
  onChange,
  className,
  radioRef,
}: {
  value: MapLayer
  onChange: (layer: MapLayer) => void
  className?: string
  /** Lets the page move focus to a segment (when the notice that held focus goes away). */
  radioRef?: Partial<Record<MapLayer, RefObject<HTMLInputElement | null>>>
}) {
  const { t } = useTranslation()
  const name = useId()
  return (
    <fieldset className={cn('m-0 min-w-0 border-0 p-0', className)}>
      <legend className="sr-only">{t('map.layerLabel')}</legend>
      <div className="glass inline-flex gap-1 overflow-hidden rounded-xl p-1">
        {LAYERS.map(({ value: layer, label }) => (
          <label
            key={layer}
            className={cn(
              'relative inline-flex min-h-11 min-w-11 cursor-pointer items-center justify-center rounded-lg px-3 text-sm transition-colors duration-150 font-semibold',
              'text-slate-700 hover:bg-white/80 has-[:checked]:bg-brand-700 has-[:checked]:text-white has-[:checked]:hover:bg-brand-700',
              'has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-inset has-[:focus-visible]:ring-brand-700',
            )}
          >
            <input ref={radioRef?.[layer]} type="radio" name={name} value={layer} checked={value === layer} onChange={() => onChange(layer)} className="sr-only" />
            {t(label)}
          </label>
        ))}
      </div>
    </fieldset>
  )
}
