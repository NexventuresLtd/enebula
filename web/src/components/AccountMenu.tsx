import { useEffect, useId, useRef, useState } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { FileText, KeyRound, LogOut, ShieldCheck } from 'lucide-react'
import { useAuth } from '../app/auth.store'
import { areaForRole } from '../app/roles'
import { useSignOut } from '../app/session'
import { maskPhone } from '../lib/format'
import { cn } from '../lib/cn'
import { focusRing } from './Button'
import { UserIcon } from './icons'

/**
 * The signed-in user's menu: who is signed in, Terms, Privacy and Sign out.
 * A disclosure (button + panel): Esc and outside clicks close it.
 */
export function AccountMenu() {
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
  const initial = (user.full_name || user.email || '').trim().charAt(0).toUpperCase()
  const item = cn('flex min-h-11 w-full items-center gap-3 rounded-lg px-3 py-2 text-left text-sm font-medium text-slate-700 transition-colors hover:bg-slate-900/5 hover:text-navy-900 [&>svg]:size-4 [&>svg]:text-slate-500', focusRing)
  const area = areaForRole(user.role)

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
          'brand-panel flex size-10 items-center justify-center rounded-full text-sm font-semibold text-white shadow-xs transition-transform duration-150 hover:scale-105',
          // The target stays 44 px although the circle is 40.
          'relative after:absolute after:-inset-0.5',
          focusRing,
        )}
      >
        {initial || <UserIcon aria-hidden="true" className="size-5" />}
      </button>
      {open && (
        <div id={panelId} className="absolute right-0 z-40 mt-2 w-68 origin-top-right animate-pop rounded-2xl bg-white p-2 shadow-lift">
          <div className="px-3 py-2">
            <p className="truncate text-sm font-semibold text-slate-900">{t('account.signedInAs', { name })}</p>
            <p className="mt-0.5 text-xs text-slate-600">{t(`roles.${user.role}`)}</p>
          </div>
          <div className="my-1 border-t border-slate-100" />
          {/* Customers change theirs on the account page. */}
          {area !== 'customer' && (
            <Link to={`/${area}/password`} className={item} onClick={() => setOpen(false)}>
              <KeyRound aria-hidden="true" />
              {t('account.changePassword')}
            </Link>
          )}
          <Link to="/terms" className={item} onClick={() => setOpen(false)}>
            <FileText aria-hidden="true" />
            {t('account.terms')}
          </Link>
          <Link to="/privacy" className={item} onClick={() => setOpen(false)}>
            <ShieldCheck aria-hidden="true" />
            {t('account.privacy')}
          </Link>
          <div className="my-1 border-t border-slate-100" />
          <button type="button" className={item} onClick={() => void signOut()}>
            <LogOut aria-hidden="true" />
            {t('account.signOut')}
          </button>
        </div>
      )}
    </div>
  )
}
