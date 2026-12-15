import { useEffect, useState, type ReactNode } from 'react'
import { QueryClientProvider } from '@tanstack/react-query'
import { I18nextProvider } from 'react-i18next'
import i18n from '../i18n'
import { makeQueryClient } from './queryClient'
import { useAuth } from './auth.store'
import { ToastProvider } from '../components/Toast'

export function AppProviders({ children }: { children: ReactNode }) {
  const [client] = useState(makeQueryClient)
  // Nothing fetched for one person may be shown to the next one on a shared device:
  // the cache is emptied on every sign-out and when a different person signs in.
  useEffect(() => {
    const initial = useAuth.getState()
    let generation = initial.generation
    let userId = initial.user?.id ?? null
    return useAuth.subscribe((s) => {
      const nextId = s.user?.id ?? null
      const changed = s.generation !== generation || (userId !== null && nextId !== null && nextId !== userId)
      generation = s.generation
      userId = nextId
      if (changed) client.clear()
    })
  }, [client])
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ToastProvider>{children}</ToastProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}
