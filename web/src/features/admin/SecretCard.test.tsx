import { expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import '../../i18n'
import { SecretCard } from './SecretCard'

it('a second password in the same card is not shown as already copied', async () => {
  const user = userEvent.setup() // gives the page a clipboard
  const { rerender } = render(<SecretCard label="Password" secret="first-one" onDone={vi.fn()} />)
  const button = screen.getByRole('button', { name: /copy/i })
  const before = button.textContent
  await user.click(button)
  expect(await navigator.clipboard.readText()).toBe('first-one')
  expect(button.textContent).not.toBe(before)
  rerender(<SecretCard label="Password" secret="second-one" onDone={vi.fn()} />)
  expect(button.textContent).toBe(before)
})
