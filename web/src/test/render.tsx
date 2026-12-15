import { render } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { routes } from '../app/router'
import { AppProviders } from '../app/providers'
import { useAuth } from '../app/auth.store'
import { session } from './fixtures'
import type { User } from '../app/auth.store'
import type { Role } from '../app/roles'

/** Renders the real route table at `path`. */
export function renderApp(path: string) {
  const router = createMemoryRouter(routes, { initialEntries: [path] })
  const utils = render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )
  return { router, ...utils }
}

export function signInAs(role: Role, permissions: string[] = [], over: Partial<User> = {}) {
  useAuth.getState().setSession(session(role, 'tok', { permissions, ...over }))
}

export function signedOut() {
  useAuth.getState().clear()
}
