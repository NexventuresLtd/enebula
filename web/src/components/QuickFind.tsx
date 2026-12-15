import { useEffect, useId, useRef, useState } from 'react'
import { useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Search, Users } from 'lucide-react'
import { cn } from '../lib/cn'
import type { SidebarItem } from './SidebarShell'

const plain = (s: string) => s.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase()

/**
 * The search box in the top bar (Ctrl+K or ⌘K): jumps to a page by name, or hands
 * the words to the customer search where the role has one.
 */
export function QuickFind({ items, customers }: { items: SidebarItem[]; customers: boolean }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const listId = useId()
  const input = useRef<HTMLInputElement>(null)
  const [text, setText] = useState('')
  const [open, setOpen] = useState(false)
  const [at, setAt] = useState(0)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        input.current?.focus()
      }
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [])

  const q = text.trim()
  const options = [
    ...items.filter((i) => plain(t(i.labelKey)).includes(plain(q))).map((i) => ({ to: i.to, q: undefined as string | undefined, label: t(i.labelKey), Icon: i.icon })),
    ...(customers && q ? [{ to: '/admin/customers', q, label: t('nav.findCustomer', { q }), Icon: Users }] : []),
  ]
  const go = (to: string, words?: string) => {
    setOpen(false)
    setText('')
    input.current?.blur()
    void navigate(to, words ? { state: { q: words } } : undefined)
  }

  return (
    <div className="relative min-w-0 flex-1 max-md:hidden md:max-w-sm">
      <Search aria-hidden="true" className="pointer-events-none absolute top-1/2 left-4 size-5 -translate-y-1/2 text-slate-600" />
      <input
        ref={input}
        type="text"
        role="combobox"
        aria-label={t('nav.find')}
        aria-expanded={open}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={open && options[at] ? `${listId}-${at}` : undefined}
        autoComplete="off"
        value={text}
        placeholder={t('nav.find')}
        onFocus={() => setOpen(true)}
        onBlur={() => setOpen(false)}
        onChange={(e) => {
          setText(e.target.value)
          setAt(0)
          setOpen(true)
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault()
            setOpen(true)
            if (options.length > 0) setAt((i) => (i + (e.key === 'ArrowDown' ? 1 : -1) + options.length) % options.length)
          } else if (e.key === 'Enter' && open && options[at]) go(options[at].to, options[at].q)
          else if (e.key === 'Escape') setOpen(false)
        }}
        className="h-11 w-full rounded-full bg-white pr-16 pl-12 text-sm text-slate-900 shadow-xs transition-shadow placeholder:text-slate-600 focus:shadow-glass focus:ring-2 focus:ring-brand-700 focus:outline-none"
      />
      <kbd aria-hidden="true" className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 rounded-lg bg-canvas px-2 py-1 font-sans text-xs text-slate-600 max-lg:hidden">
        Ctrl K
      </kbd>
      <ul id={listId} role="listbox" aria-label={t('nav.find')} hidden={!open} className="absolute inset-x-0 top-full z-40 mt-2 max-h-96 animate-pop overflow-y-auto rounded-3xl bg-white p-2 shadow-lift">
        {options.map(({ to, q: words, label, Icon }, i) => (
          <li
            key={words === undefined ? to : 'customers-search'}
            id={`${listId}-${i}`}
            role="option"
            aria-selected={i === at}
            // Before the input's blur closes the list.
            onMouseDown={(e) => {
              e.preventDefault()
              go(to, words)
            }}
            onMouseEnter={() => setAt(i)}
            className={cn('flex min-h-11 cursor-pointer items-center gap-3 rounded-2xl px-3 text-sm font-medium text-navy-900', i === at && 'bg-mint')}
          >
            <Icon className="size-4.5" />
            {label}
          </li>
        ))}
        {options.length === 0 && <li className="px-3 py-2.5 text-sm text-slate-600">{t('nav.findNone')}</li>}
      </ul>
    </div>
  )
}
