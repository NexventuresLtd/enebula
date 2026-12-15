import { createRef } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { Field } from './Field'
import { SecretInput } from './SecretInput'
import { renderApp, signedOut } from '../test/render'
import { apiError, server } from '../test/server'
import { setLanguage } from '../i18n'

function Form({ onSubmit, kind }: { onSubmit?: (e: React.FormEvent) => void; kind?: 'password' | 'pin' }) {
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        onSubmit?.(e)
      }}
    >
      <Field label={kind === 'pin' ? 'Wallet PIN' : 'Password'}>{(c) => <SecretInput {...c} kind={kind} defaultValue="" />}</Field>
      <button type="submit">Go</button>
    </form>
  )
}

const field = (name = 'Password') => screen.getByLabelText(name) as HTMLInputElement

describe('SecretInput: the show/hide button', () => {
  it('starts masked, with a "Show password" button', () => {
    render(<Form />)
    expect(field()).toHaveAttribute('type', 'password')
    const button = screen.getByRole('button', { name: 'Show password' })
    expect(button).not.toHaveAttribute('aria-pressed')
    expect(button).toHaveAttribute('type', 'button')
  })

  it('toggles password <-> text and the accessible name flips between Show and Hide (one convention: no aria-pressed)', async () => {
    const user = userEvent.setup()
    render(<Form />)
    await user.type(field(), 'correct horse')
    await user.click(screen.getByRole('button', { name: 'Show password' }))

    expect(field()).toHaveAttribute('type', 'text')
    expect(field()).toHaveValue('correct horse') // the same value, not lost by the switch
    const hide = screen.getByRole('button', { name: 'Hide password' })
    expect(hide).not.toHaveAttribute('aria-pressed')
    expect(screen.queryByRole('button', { name: 'Show password' })).toBeNull()

    await user.click(hide)
    expect(field()).toHaveAttribute('type', 'password')
    expect(screen.getByRole('button', { name: 'Show password' })).not.toHaveAttribute('aria-pressed')
  })

  it('PIN fields say PIN', async () => {
    const user = userEvent.setup()
    render(<Form kind="pin" />)
    await user.click(screen.getByRole('button', { name: 'Show PIN' }))
    expect(field('Wallet PIN')).toHaveAttribute('type', 'text')
    expect(screen.getByRole('button', { name: 'Hide PIN' })).not.toHaveAttribute('aria-pressed')
  })

  it('never puts the secret in the button, its name or the page text', async () => {
    const user = userEvent.setup()
    render(<Form />)
    await user.type(field(), 'hunter2-secret')
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    const button = screen.getByRole('button', { name: 'Hide password' })
    expect(button.outerHTML).not.toContain('hunter2')
    expect(screen.queryByText('hunter2-secret')).toBeNull()
  })

  it('does not submit the form, with the mouse, Enter or Space', async () => {
    const onSubmit = vi.fn()
    const user = userEvent.setup()
    render(<Form onSubmit={onSubmit} />)
    const button = screen.getByRole('button', { name: 'Show password' })
    await user.click(button)
    button.focus()
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(onSubmit).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Go' }))
    expect(onSubmit).toHaveBeenCalledTimes(1)
  })

  it('is masked again once the form is submitted, even when the submit handler stops the event', async () => {
    const user = userEvent.setup()
    render(
      <form
        onSubmit={(e) => {
          e.preventDefault()
          e.stopPropagation()
        }}
      >
        <Field label="Password">{(c) => <SecretInput {...c} />}</Field>
        <button type="submit">Go</button>
      </form>,
    )
    await user.type(field(), 'abc')
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    expect(field()).toHaveAttribute('type', 'text')
    await user.click(screen.getByRole('button', { name: 'Go' }))
    expect(field()).toHaveAttribute('type', 'password')
    expect(screen.getByRole('button', { name: 'Show password' })).not.toHaveAttribute('aria-pressed')
    expect(field()).toHaveValue('abc') // masking does not clear what was typed
  })

  it('is masked again when the form is submitted with Enter from the field', async () => {
    const user = userEvent.setup()
    render(<Form />)
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    await user.type(field(), 'abc{Enter}')
    expect(field()).toHaveAttribute('type', 'password')
  })

  it('is masked again when the form is reset', async () => {
    const user = userEvent.setup()
    const { container } = render(<Form />)
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    fireEvent.reset(container.querySelector('form')!)
    expect(field()).toHaveAttribute('type', 'password')
  })

  it('is masked when it mounts again after being unmounted while showing', async () => {
    const user = userEvent.setup()
    const first = render(<Form />)
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    expect(field()).toHaveAttribute('type', 'text')
    first.unmount()
    render(<Form />)
    expect(field()).toHaveAttribute('type', 'password')
  })

  it('removes its form listeners on unmount', () => {
    const form = document.createElement('form')
    document.body.append(form)
    const add = vi.spyOn(form, 'addEventListener')
    const remove = vi.spyOn(form, 'removeEventListener')
    const view = render(<SecretInput aria-label="Password" />, { container: form.appendChild(document.createElement('div')) })
    expect(add).toHaveBeenCalledWith('submit', expect.any(Function), true)
    view.unmount()
    expect(remove).toHaveBeenCalledWith('submit', expect.any(Function), true)
    expect(remove).toHaveBeenCalledWith('reset', expect.any(Function))
    form.remove()
  })

  it('uses ONE convention: the name flips and there is never an aria-pressed attribute, in either state or kind', async () => {
    const user = userEvent.setup()
    for (const [kind, show, hide] of [
      ['password', 'Show password', 'Hide password'],
      ['pin', 'Show PIN', 'Hide PIN'],
    ] as const) {
      const { unmount } = render(<Form kind={kind} />)
      const shown = screen.getByRole('button', { name: show })
      expect(shown).not.toHaveAttribute('aria-pressed')
      await user.click(shown)
      const hidden = screen.getByRole('button', { name: hide })
      expect(hidden).not.toHaveAttribute('aria-pressed')
      expect(screen.queryByRole('button', { pressed: true })).toBeNull()
      expect(screen.queryByRole('button', { pressed: false })).toBeNull()
      unmount()
    }
  })

  it.each(['password', 'pin'] as const)('%s: the browser is told not to spell-check, capitalise or correct the secret', (kind) => {
    render(<Form kind={kind} />)
    const input = field(kind === 'pin' ? 'Wallet PIN' : 'Password')
    expect(input).toHaveAttribute('spellcheck', 'false')
    expect(input).toHaveAttribute('autocapitalize', 'off')
    expect(input).toHaveAttribute('autocorrect', 'off')
  })

  it('the attributes stay on while the secret is shown', async () => {
    const user = userEvent.setup()
    render(<Form />)
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    expect(field()).toHaveAttribute('type', 'text')
    expect(field()).toHaveAttribute('spellcheck', 'false')
    expect(field()).toHaveAttribute('autocapitalize', 'off')
    expect(field()).toHaveAttribute('autocorrect', 'off')
  })

  it('a PIN asks for the numeric keyboard by default, a password does not, and the caller can override', () => {
    const { unmount } = render(<Form kind="pin" />)
    expect(field('Wallet PIN')).toHaveAttribute('inputmode', 'numeric')
    unmount()
    const second = render(<Form />)
    expect(field()).not.toHaveAttribute('inputmode')
    second.unmount()
    render(<SecretInput kind="pin" aria-label="PIN" inputMode="text" autoComplete="one-time-code" />)
    expect(screen.getByLabelText('PIN')).toHaveAttribute('inputmode', 'text')
    expect(screen.getByLabelText('PIN')).toHaveAttribute('autocomplete', 'one-time-code')
  })

  it('the caller\'s autoComplete and other props win over the defaults', () => {
    render(<SecretInput aria-label="Password" autoComplete="current-password" spellCheck autoCapitalize="words" />)
    const input = screen.getByLabelText('Password')
    expect(input).toHaveAttribute('autocomplete', 'current-password')
    expect(input).toHaveAttribute('spellcheck', 'true')
    expect(input).toHaveAttribute('autocapitalize', 'words')
  })

  it("hides Edge's own reveal and clear icons so they never sit under the eye", () => {
    render(<Form />)
    expect(field().className).toContain('[&::-ms-reveal]:hidden')
    expect(field().className).toContain('[&::-ms-clear]:hidden')
  })

  it('is one Tab stop after the field and never a keyboard trap', async () => {
    const user = userEvent.setup()
    render(
      <>
        <Form />
        <a href="#after">after</a>
      </>,
    )
    await user.click(field())
    await user.tab()
    expect(screen.getByRole('button', { name: 'Show password' })).toHaveFocus()
    await user.keyboard(' ')
    expect(field()).toHaveAttribute('type', 'text')
    expect(screen.getByRole('button', { name: 'Hide password' })).toHaveFocus() // focus stays on the button
    await user.tab()
    expect(screen.getByRole('button', { name: 'Go' })).toHaveFocus() // Tab moves on
    await user.tab({ shift: true })
    await user.tab({ shift: true })
    expect(field()).toHaveFocus()
  })

  it('is a 44 px target with a visible focus ring, inside a field that is at least 44 px tall', () => {
    render(<Form />)
    const button = screen.getByRole('button', { name: 'Show password' })
    expect(button.className).toContain('w-11')
    expect(button.className).toContain('inset-y-0') // as tall as the field
    expect(button.className).toContain('focus-visible:ring-2')
    expect(field().className).toContain('min-h-11')
    expect(field().className).toContain('pr-12') // the text never runs under the button
    expect(button.querySelector('svg')).toHaveAttribute('aria-hidden', 'true') // the name is the label, not the icon
  })

  it.each([
    ['rw', 'Erekana ijambobanga', 'Hisha ijambobanga', 'Erekana PIN'],
    ['fr', 'Afficher le mot de passe', 'Masquer le mot de passe', 'Afficher le code PIN'],
  ] as const)('speaks %s', async (lng, show, hide, showPin) => {
    await setLanguage(lng)
    const user = userEvent.setup()
    const { unmount } = render(<Form />)
    await user.click(screen.getByRole('button', { name: show }))
    expect(screen.getByRole('button', { name: hide })).not.toHaveAttribute('aria-pressed')
    unmount()
    render(<Form kind="pin" />)
    expect(screen.getByRole('button', { name: showPin })).toBeInTheDocument()
  })
})

describe('staff sign-in uses it', () => {
  it('the password field has the toggle, and is masked again after a failed sign-in', async () => {
    signedOut()
    server.use(http.post('*/api/v1/auth/staff/login', () => apiError(401, 'invalid_credentials', 'Email or password is incorrect.')))
    const user = userEvent.setup()
    renderApp('/staff/signin')
    const password = await screen.findByLabelText('Password')
    expect(password).toHaveAttribute('type', 'password')
    await user.type(await screen.findByLabelText('Email'), 'staff@example.test')
    await user.type(password, 'not-the-password')
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    expect(password).toHaveAttribute('type', 'text')

    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('Email or password is incorrect.')).toBeInTheDocument()
    expect(password).toHaveAttribute('type', 'password')
    expect(screen.getByRole('button', { name: 'Show password' })).not.toHaveAttribute('aria-pressed')
  })

  it('no source file outside SecretInput writes a raw type="password" input', async () => {
    // Every password or PIN field is rendered by SecretInput: it is the only file whose source says type="password".
    const { readdirSync, readFileSync, statSync } = await import('node:fs')
    const { join } = await import('node:path')
    const offenders: string[] = []
    const walk = (dir: string) => {
      for (const name of readdirSync(dir)) {
        const path = join(dir, name)
        if (statSync(path).isDirectory()) walk(path)
        else if (/\.tsx$/.test(name) && !/\.test\./.test(name) && !path.endsWith('SecretInput.tsx') && /type=["']password["']/.test(readFileSync(path, 'utf8'))) offenders.push(path)
      }
    }
    walk(join(__dirname, '..'))
    expect(offenders).toEqual([])
  })
})

describe('SecretInput: a ref reaches the input', () => {
  it('lets the caller move focus to the field while the component keeps working', async () => {
    const ref = createRef<HTMLInputElement>()
    render(
      <form>
        <SecretInput kind="pin" ref={ref} aria-label="PIN" />
      </form>,
    )
    expect(ref.current).toBe(screen.getByLabelText('PIN', { selector: 'input' }))
    ref.current!.focus()
    expect(ref.current).toHaveFocus()
    await userEvent.click(screen.getByRole('button', { name: 'Show PIN' }))
    expect(ref.current).toHaveAttribute('type', 'text')
  })
})
