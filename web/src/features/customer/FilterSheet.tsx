import { useId, useState, type FormEvent } from 'react'
import { useTranslation } from './i18n'
import { BottomSheet } from '../../components/BottomSheet'
import { Button, focusRing } from '../../components/Button'
import { Field, TextInput, inputClass } from '../../components/Field'
import { cn } from '../../lib/cn'
import { DEFAULT_RADIUS_KM, MAX_RADIUS_KM, type Filters } from './stationFilters'
import { CONNECTOR_TYPES, type ConnectorType } from './stationTypes'

export interface FilterSheetProps {
  open: boolean
  filters: Filters
  /** The radius needs a location; without one the field is disabled. */
  hasLocation: boolean
  onApply: (next: Filters) => void
  onClearAll: () => void
  onClose: () => void
}

const DECIMAL = /^\d+([.,]\d+)?$/
const INTEGER = /^\d+$/
const num = (s: string) => Number(s.replace(',', '.'))

/** The filter bottom sheet. Its fields are edited as a draft and applied together. */
export function FilterSheet(props: FilterSheetProps) {
  // Mounted only while open, so every opening starts from the applied filters.
  return props.open ? <OpenFilterSheet {...props} /> : null
}

function OpenFilterSheet({ filters, hasLocation, onApply, onClearAll, onClose }: FilterSheetProps) {
  const { t } = useTranslation()
  const id = useId()
  const [type, setType] = useState<ConnectorType | ''>(filters.connectorType ?? '')
  const [minKw, setMinKw] = useState(filters.minKw === null ? '' : String(filters.minKw))
  const [maxPrice, setMaxPrice] = useState(filters.maxPrice === null ? '' : String(filters.maxPrice))
  const [radius, setRadius] = useState(String(filters.radiusKm))
  const [availableNow, setAvailableNow] = useState(filters.availableNow)
  const [errors, setErrors] = useState<{ minKw?: string; maxPrice?: string; radius?: string }>({})

  function submit(e: FormEvent) {
    e.preventDefault()
    const next: { minKw?: string; maxPrice?: string; radius?: string } = {}
    const kw = minKw.trim()
    const price = maxPrice.trim()
    const rad = radius.trim()
    if (kw && !(DECIMAL.test(kw) && num(kw) <= 99_999.99)) next.minKw = t('filters.invalidKw')
    if (price && !INTEGER.test(price)) next.maxPrice = t('filters.invalidPrice')
    if (hasLocation && rad && !(DECIMAL.test(rad) && num(rad) > 0 && num(rad) <= MAX_RADIUS_KM)) next.radius = t('filters.invalidRadius')
    setErrors(next)
    if (Object.keys(next).length > 0) return
    onApply({
      ...filters,
      connectorType: type || null,
      minKw: kw ? num(kw) : null,
      maxPrice: price ? Number(price) : null,
      availableNow,
      // Without a location the radius is not editable: keep what the link carried.
      radiusKm: hasLocation ? (rad ? num(rad) : DEFAULT_RADIUS_KM) : filters.radiusKm,
    })
    onClose()
  }

  return (
    <BottomSheet
      open
      title={t('filters.title')}
      onClose={onClose}
      onSubmit={submit}
      footer={
        <div className="space-y-2">
          <Button type="submit" block>
            {t('filters.apply')}
          </Button>
          <Button variant="outline" block onClick={onClearAll}>
            {t('filters.clearAll')}
          </Button>
        </div>
      }
    >
      <Field label={t('filters.connectorType')}>
        {(c) => (
          <select {...c} value={type} onChange={(e) => setType(e.target.value as ConnectorType | '')} className={cn(inputClass, 'pr-8')}>
            <option value="">{t('filters.anyType')}</option>
            {CONNECTOR_TYPES.map((ct) => (
              <option key={ct} value={ct}>
                {t(`connectorType.${ct}`)}
              </option>
            ))}
          </select>
        )}
      </Field>

      <Field label={t('filters.minPower')} error={errors.minKw}>
        {(c) => <TextInput {...c} inputMode="decimal" autoComplete="off" value={minKw} onChange={(e) => setMinKw(e.target.value)} />}
      </Field>

      <Field label={t('filters.maxPrice')} error={errors.maxPrice}>
        {(c) => <TextInput {...c} inputMode="numeric" autoComplete="off" value={maxPrice} onChange={(e) => setMaxPrice(e.target.value)} />}
      </Field>

      <Field label={t('filters.radius')} hint={hasLocation ? t('filters.radiusHint') : t('filters.radiusNoLocation')} error={errors.radius}>
        {(c) => <TextInput {...c} inputMode="decimal" autoComplete="off" disabled={!hasLocation} value={radius} onChange={(e) => setRadius(e.target.value)} />}
      </Field>

      <div className="mb-2 flex min-h-11 items-start gap-3">
        <input
          id={`${id}-now`}
          type="checkbox"
          checked={availableNow}
          onChange={(e) => setAvailableNow(e.target.checked)}
          aria-describedby={`${id}-now-hint`}
          className={cn('mt-1 size-5 shrink-0 accent-brand-700', focusRing)}
        />
        <div>
          <label htmlFor={`${id}-now`} className="block text-sm font-semibold text-slate-800">
            {t('filters.availableNow')}
          </label>
          <p id={`${id}-now-hint`} className="text-xs text-slate-500">
            {t('filters.availableNowHint')}
          </p>
        </div>
      </div>
    </BottomSheet>
  )
}
