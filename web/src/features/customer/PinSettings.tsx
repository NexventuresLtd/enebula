import { useRef, useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from './i18n'
import { Button, focusRing } from '../../components/Button'
import { Card } from '../../components/Card'
import { ErrorState } from '../../components/ErrorState'
import { FormError } from '../../components/FormError'
import { HowPanel, Split } from '../../components/Split'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock } from '../../components/Skeleton'
import { useToast } from '../../components/toast-context'
import { api, ApiError } from '../../lib/api'
import { cn } from '../../lib/cn'
import { errorMessage } from '../../lib/errors'
import { ArrowLeftIcon } from './icons'
import { chargingErrorMessage } from './chargeErrors'
import type { WalletDto } from './chargingTypes'
import { isPin } from './inputs'
import { PinField } from './PinField'
import { useWallet, walletKey } from './useWallet'

/**
 * /wallet/pin: set the first PIN, or change it (which needs the current one).
 * POST /wallet/pin {pin[, current_pin]}. The PIN lives only in this form's
 * state: never in the address, storage or a log.
 */
export default function PinSettings() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const toast = useToast()
  const wallet = useWallet()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [confirm, setConfirm] = useState('')
  const [fieldErrors, setFieldErrors] = useState<{ current?: string; next?: string; confirm?: string }>({})
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const currentRef = useRef<HTMLInputElement>(null)

  const back = (
    <Link to="/wallet" className={cn('mb-3 inline-flex min-h-11 items-center gap-1.5 rounded-lg pr-3 text-sm font-semibold text-brand-800 hover:underline', focusRing)}>
      <ArrowLeftIcon className="size-5" />
      {t('wallet.backToWallet')}
    </Link>
  )

  if (wallet.isPending)
    return (
      <>
        {back}
        <LoadingBlock lines={4} />
      </>
    )
  if (wallet.isError || !wallet.data)
    return (
      <>
        {back}
        <ErrorState title={t('wallet.loadFailed')} message={errorMessage(t, wallet.error)} onRetry={() => void wallet.refetch()} />
      </>
    )

  const changing = wallet.data.has_pin

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    setError(null)
    const errors: typeof fieldErrors = {}
    if (changing && !isPin(current)) errors.current = t('pin.currentInvalid')
    if (!isPin(next)) errors.next = t('errors.invalid_pin')
    else if (confirm !== next) errors.confirm = t('pin.mismatch')
    setFieldErrors(errors)
    if (errors.current || errors.next || errors.confirm) return

    setBusy(true)
    try {
      const updated = await api.post<WalletDto>('/wallet/pin', changing ? { pin: next, current_pin: current } : { pin: next })
      qc.setQueryData(walletKey, updated)
      toast.show({ message: t('pin.saved'), tone: 'success' })
      navigate('/wallet', { replace: true })
    } catch (err) {
      setError(chargingErrorMessage(t, err))
      if (err instanceof ApiError && err.code === 'wrong_pin') {
        // The PIN that was refused is cleared and asked for again; what else was typed stays.
        setCurrent('')
        currentRef.current?.focus()
      }
      setBusy(false)
    }
  }

  return (
    <>
      {back}
      <PageHeader title={changing ? t('pin.changeTitle') : t('pin.setTitle')} subtitle={t('pin.subtitle')} />
      <Split aside={<HowPanel />}>
      <Card>
        <form onSubmit={submit} noValidate>
          {changing && <PinField label={t('pin.current')} value={current} onChange={setCurrent} error={fieldErrors.current} inputRef={currentRef} autoFocus />}
          <PinField label={t('pin.new')} hint={t('pin.hint')} value={next} onChange={setNext} error={fieldErrors.next} autoFocus={!changing} />
          <PinField label={t('pin.confirm')} value={confirm} onChange={setConfirm} error={fieldErrors.confirm} />
          <FormError>{error}</FormError>
          <Button type="submit" block busy={busy}>
            {busy ? t('pin.saving') : t('pin.save')}
          </Button>
        </form>
      </Card>
      </Split>
    </>
  )
}
