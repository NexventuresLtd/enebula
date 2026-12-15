import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import type { TFunction } from 'i18next'
import { useTranslation } from './i18n'
import { useAuth } from '../../app/auth.store'
import { Badge, type BadgeTone } from '../../components/Badge'
import { Button, ButtonLink, focusRing } from '../../components/Button'
import { Card } from '../../components/Card'
import { ErrorState } from '../../components/ErrorState'
import { Field, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { PageHeader } from '../../components/PageHeader'
import { PhoneInput } from '../../components/PhoneInput'
import { LoadingBlock } from '../../components/Skeleton'
import { Spinner } from '../../components/Spinner'
import { api, ApiError } from '../../lib/api'
import { cn } from '../../lib/cn'
import { errorMessage } from '../../lib/errors'
import { formatRwf } from '../../lib/format'
import { DEFAULT_DIAL_CODE, toInternational } from '../../lib/phone'
import { ArrowLeftIcon } from './icons'
import { PAYMENT_CHANNELS, type PaymentChannel, type PaymentDto } from './chargingTypes'
import { IntentKey, isDefinitiveRefusal } from './idempotency'
import { digitsOnly } from './inputs'
import { topupPaymentPath } from './paths'
import { minimumFromError, minTopupRwf } from './topupConfig'
import { isStillPending, paymentKey, usePayment } from './usePayment'
import { useNow } from './useNow'
import { useWallet, walletKey } from './useWallet'

const MAX_AMOUNT_DIGITS = 9

function BackToWallet() {
  const { t } = useTranslation()
  return (
    <Link to="/wallet" className={cn('mb-3 inline-flex min-h-11 items-center gap-1.5 rounded-lg pr-3 text-sm font-semibold text-brand-700 hover:underline', focusRing)}>
      <ArrowLeftIcon className="size-5" />
      {t('wallet.backToWallet')}
    </Link>
  )
}

/** Which field an API refusal belongs to, and what it says. */
function refusal(t: TFunction, err: unknown, channel: PaymentChannel, min: number, lng: string): { field: 'amount' | 'phone' | 'form'; message: string } {
  if (err instanceof ApiError) {
    if (err.code === 'amount_too_low') return { field: 'amount', message: t('topup.minimumError', { amount: formatRwf(minimumFromError(err) ?? min, lng) }) }
    if (err.code === 'invalid_phone') return { field: 'phone', message: t(channel === 'airtel_money' ? 'topup.invalidPhoneAirtel' : 'topup.invalidPhoneMtn') }
    if (err.code === 'channel_unavailable') return { field: 'form', message: channel === 'airtel_money' ? t('topup.airtelUnavailable') : t('errors.channel_unavailable') }
  }
  return { field: 'form', message: errorMessage(t, err) }
}

function TopUpForm() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const navigate = useNavigate()
  const qc = useQueryClient()
  const accountPhone = useAuth((s) => s.user?.phone)
  const min = minTopupRwf()
  const [amount, setAmount] = useState('')
  const [channel, setChannel] = useState<PaymentChannel>('mtn_momo')
  const [phone, setPhone] = useState(accountPhone ?? DEFAULT_DIAL_CODE)
  const [errors, setErrors] = useState<{ amount?: string; phone?: string; form?: string }>({})
  const [busy, setBusy] = useState(false)
  const intent = useRef(new IntentKey())
  const inFlight = useRef(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (inFlight.current) return
    const value = amount === '' ? 0 : Number(amount)
    const e164 = toInternational(phone)
    const found: typeof errors = {}
    if (amount === '' || value === 0) found.amount = t('topup.amountRequired')
    else if (value < min) found.amount = t('topup.minimumError', { amount: formatRwf(min, lng) })
    if (e164 === '' || e164 === DEFAULT_DIAL_CODE) found.phone = t('topup.phoneRequired')
    setErrors(found)
    if (found.amount || found.phone) return

    inFlight.current = true
    setBusy(true)
    try {
      const body = { amount: value, channel, phone: e164 }
      const payment = await api.post<PaymentDto>('/payments/topups', body, { idempotencyKey: intent.current.get(`${value}|${channel}|${e164}`) })
      intent.current.settle()
      qc.setQueryData(paymentKey(payment.id), payment)
      navigate(topupPaymentPath(payment.id), { replace: true })
    } catch (err) {
      if (isDefinitiveRefusal(err)) intent.current.settle()
      const r = refusal(t, err, channel, min, lng)
      setErrors({ [r.field]: r.message })
    } finally {
      inFlight.current = false
      setBusy(false)
    }
  }

  return (
    <>
      <BackToWallet />
      <PageHeader title={t('topup.title')} subtitle={t('topup.subtitle')} />
      <Card>
        <form onSubmit={submit} noValidate>
          <Field label={t('topup.amount')} hint={t('topup.minimum', { amount: formatRwf(min, lng) })} error={errors.amount}>
            {(c) => (
              <TextInput
                {...c}
                value={amount}
                onChange={(e) => setAmount(digitsOnly(e.target.value, MAX_AMOUNT_DIGITS))}
                inputMode="numeric"
                autoComplete="off"
                className="tabular"
                autoFocus
              />
            )}
          </Field>

          <fieldset className="mb-4 min-w-0 border-0 p-0">
            <legend className="mb-1 block text-sm font-semibold text-slate-800">{t('topup.provider')}</legend>
            <div className="grid grid-cols-2 gap-2">
              {PAYMENT_CHANNELS.map((ch) => (
                <label
                  key={ch}
                  className={cn(
                    'flex min-h-11 cursor-pointer items-center gap-2 rounded-lg border border-slate-500 bg-white px-3 py-2 text-sm font-semibold text-slate-800',
                    'has-[:checked]:border-brand-600 has-[:checked]:bg-brand-50 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-brand-600',
                  )}
                >
                  <input type="radio" name="channel" value={ch} checked={channel === ch} onChange={() => setChannel(ch)} className="size-4 accent-brand-700" />
                  {t(`topup.channel.${ch}`)}
                </label>
              ))}
            </div>
          </fieldset>

          <Field label={t('topup.phone')} hint={t('topup.phoneHint')} error={errors.phone}>
            {(c) => <PhoneInput {...c} value={phone} onChange={(e) => setPhone(e.target.value)} />}
          </Field>

          <FormError>{errors.form}</FormError>
          <Button type="submit" block busy={busy}>
            {busy ? t('topup.paying') : t('topup.pay')}
          </Button>
        </form>
      </Card>
    </>
  )
}

const STATUS_TONE: Record<string, BadgeTone> = {
  pending: 'warning',
  successful: 'success',
  failed: 'danger',
  cancelled: 'neutral',
  expired: 'neutral',
  reversed: 'neutral',
  refunded: 'neutral',
}
const KNOWN_STATUS = new Set(Object.keys(STATUS_TONE))

/** A payment as the API describes it, kept in step by `usePayment`. */
function PaymentStatus({ id }: { id: string }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { query, notFound } = usePayment(id)
  const wallet = useWallet(query.data?.status === 'successful')
  const payment = query.data
  const now = useNow(payment?.status === 'pending', 5000)
  const stillWaiting = isStillPending(payment, now)
  const status = payment?.status

  // The balance and the ledger changed only when the server says the payment succeeded.
  useEffect(() => {
    if (status === 'successful') void qc.invalidateQueries({ queryKey: walletKey })
  }, [status, qc])

  let body
  if (query.isPending) body = <LoadingBlock lines={5} />
  else if (notFound)
    body = (
      <ErrorState title={t('topup.notFound')} message={t('topup.notFoundHint')} />
    )
  else if (!payment) body = <ErrorState title={t('topup.loadFailed')} message={errorMessage(t, query.error)} onRetry={() => void query.refetch()} />
  else {
    const known = KNOWN_STATUS.has(payment.status)
    const rows: [string, string][] = [
      [t('topup.rowAmount'), formatRwf(payment.amount, lng)],
      [t('topup.phone'), payment.phone_masked],
      [t('topup.rowProvider'), t(`topup.channel.${payment.channel}`, { defaultValue: payment.channel })],
      [t('topup.rowReference'), payment.reference],
    ]
    const open = payment.status === 'pending' || !known
    body = (
      <>
        <div role="status" aria-live="polite" className={cn('mb-4 rounded-lg px-3 py-3 text-sm', payment.status === 'successful' ? 'bg-brand-50 text-brand-900' : open ? 'bg-navy-50 text-navy-900' : 'bg-slate-100 text-slate-800')}>
          {open ? (
            <p className="flex items-start gap-2">
              <Spinner className="mt-0.5 size-4 shrink-0" />
              <span>{t('topup.pendingMessage')}</span>
            </p>
          ) : (
            <p>
              <strong className="block text-base">{t(`topup.outcome.${payment.status}.title`)}</strong>
              {payment.status === 'successful' && wallet.data && !wallet.isFetching && wallet.dataUpdatedAt >= query.dataUpdatedAt
                ? t('topup.successBalance', { balance: formatRwf(wallet.data.balance.available, lng) })
                : t(`topup.outcome.${payment.status}.body`)}
            </p>
          )}
        </div>
        <Card>
          <dl className="divide-y divide-slate-100">
            {rows.map(([k, v]) => (
              <div key={k} className="flex items-baseline justify-between gap-4 py-2">
                <dt className="text-sm text-slate-500">{k}</dt>
                <dd className="tabular text-right text-sm font-semibold break-all text-slate-900">{v}</dd>
              </div>
            ))}
            <div className="flex items-baseline justify-between gap-4 py-2">
              <dt className="text-sm text-slate-500">{t('topup.rowStatus')}</dt>
              <dd>
                <Badge tone={STATUS_TONE[payment.status] ?? 'neutral'}>{t(`topup.status.${known ? payment.status : 'other'}`)}</Badge>
              </dd>
            </div>
          </dl>
        </Card>
        <div className="mt-4 space-y-2">
          {payment.status === 'successful' && (
            <ButtonLink to="/wallet" block>
              {t('topup.toWallet')}
            </ButtonLink>
          )}
          {['failed', 'cancelled', 'expired'].includes(payment.status) && (
            <Button block onClick={() => navigate('/wallet/topup', { replace: true })}>
              {t('common.tryAgain')}
            </Button>
          )}
          {!open && payment.status !== 'successful' && (
            <ButtonLink to="/wallet" variant="outline" block>
              {t('topup.toWallet')}
            </ButtonLink>
          )}
          {open && stillWaiting && (
            <div role="status" className="rounded-lg bg-slate-100 px-3 py-3 text-sm text-slate-800">
              <p>
                <strong>{t('topup.stillWaitingTitle')}</strong> {t('topup.stillWaiting')}
              </p>
              <div className="mt-3 flex flex-wrap gap-2">
                <Button variant="outline" busy={query.isFetching} onClick={() => void query.refetch()}>
                  {t('topup.checkAgain')}
                </Button>
                <ButtonLink to="/wallet" variant="outline">
                  {t('topup.toWallet')}
                </ButtonLink>
              </div>
            </div>
          )}
          {open && !stillWaiting && <p className="text-center text-sm text-slate-600">{t('topup.leaveHint')}</p>}
        </div>
      </>
    )
  }

  return (
    <>
      <BackToWallet />
      <PageHeader title={t('topup.title')} />
      {body}
    </>
  )
}

/** /wallet/topup: the form; /wallet/topup?payment=<id>: that payment's status, as the API reports it. */
export default function TopUp() {
  const [params] = useSearchParams()
  const id = params.get('payment')
  return id ? <PaymentStatus id={id} /> : <TopUpForm />
}
