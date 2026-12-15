import { useEffect, useId, useRef, useState } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../app/auth.store'
import { useSignOut } from '../app/session'
import { maskPhone } from '../lib/format'
import { cn } from '../lib/cn'
import { focusRing } from './Button'

/**
 * The signed-in user's menu: who is signed in, Terms, Privacy and Sign out.
 * A disclosure (button + panel): Esc and outside clicks close it.
 */
export function AccountMenu({ inverse }: { inverse?: boolean }) {
  const { t } = useTranslation()
  const user = useAuth((s) => s.user)
  const signOut = useSignOut()
  const [open, setOpen] = useState(false)
  const panelId = useId()
  const root = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (root.current && !root.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [open])

  if (!user) return null
  const name = user.full_name || (user.phone ? maskPhone(user.phone) : user.email) || ''
  const initial = (user.full_name || user.email || '?').trim().charAt(0).toUpperCase()
  const item = cn('flex min-h-11 w-full items-center rounded-md px-3 py-2 text-left text-sm text-slate-700 hover:bg-slate-100', focusRing)

  return (
    <div
      ref={root}
      className="relative"
      onKeyDown={(e) => {
        if (e.key === 'Escape' && open) {
          setOpen(false)
          button.current?.focus()
        }
      }}
    >
      <button
        ref={button}
        type="button"
        aria-expanded={open}
        aria-controls={panelId}
        aria-label={t('account.menu')}
        onClick={() => setOpen((o) => !o)}
        className={cn(
          'flex size-11 items-center justify-center rounded-full text-sm font-semibold',
          inverse ? 'bg-navy-700 text-white' : 'bg-brand-50 text-brand-800',
          focusRing,
        )}
      >
        {initial}
      </button>
      {open && (
        <div id={panelId} className="absolute right-0 z-40 mt-2 w-64 rounded-xl border border-slate-200 bg-white p-2 shadow-lg">
          <div className="px-3 py-2">
            <p className="truncate text-sm font-semibold text-slate-900">{t('account.signedInAs', { name })}</p>
            <p className="text-xs text-slate-500">{t(`roles.${user.role}`)}</p>
          </div>
          <div className="my-1 border-t border-slate-100" />
          <Link to="/terms" className={item} onClick={() => setOpen(false)}>
            {t('account.terms')}
          </Link>
          <Link to="/privacy" className={item} onClick={() => setOpen(false)}>
            {t('account.privacy')}
          </Link>
          <div className="my-1 border-t border-slate-100" />
          <button type="button" className={item} onClick={() => void signOut()}>
            {t('account.signOut')}
          </button>
        </div>
      )}
    </div>
  )
}
