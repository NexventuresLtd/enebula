import { describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { AppProviders } from '../app/providers'
import { useToast } from './toast-context'
import { ConfirmDialog } from './ConfirmDialog'
import { ErrorState } from './ErrorState'
import { EmptyState } from './EmptyState'
import { LoadingBlock } from './Skeleton'
import { Field, TextInput } from './Field'

function ToastDemo() {
  const toast = useToast()
  return (
    <>
      <button onClick={() => toast.show({ message: 'Saved', tone: 'success' })}>ok</button>
      <button onClick={() => toast.show({ message: 'Failed', tone: 'error' })}>bad</button>
    </>
  )
}

describe('toasts', () => {
  it('announce in live regions: polite for success, assertive for errors, and can be dismissed', async () => {
    const user = userEvent.setup()
    render(
      <AppProviders>
        <ToastDemo />
      </AppProviders>,
    )
    await user.click(screen.getByRole('button', { name: 'ok' }))
    await user.click(screen.getByRole('button', { name: 'bad' }))
    const polite = screen.getByRole('status')
    expect(polite).toHaveAttribute('aria-live', 'polite')
    expect(polite).toHaveTextContent('Saved')
    const assertive = screen.getByRole('alert')
    expect(assertive).toHaveAttribute('aria-live', 'assertive')
    expect(assertive).toHaveTextContent('Failed')
    await user.click(screen.getAllByRole('button', { name: 'Dismiss' })[0]!)
    expect(polite).not.toHaveTextContent('Saved')
  })

  it('disappear after their duration', () => {
    vi.useFakeTimers()
    try {
      render(
        <AppProviders>
          <ToastDemo />
        </AppProviders>,
      )
      act(() => screen.getByRole('button', { name: 'ok' }).click())
      expect(screen.getByRole('status')).toHaveTextContent('Saved')
      act(() => vi.advanceTimersByTime(5001))
      expect(screen.getByRole('status')).not.toHaveTextContent('Saved')
    } finally {
      vi.useRealTimers()
    }
  })
})

function DialogDemo({ onConfirm }: { onConfirm: () => void }) {
  const [open, setOpen] = useState(false)
  return (
    <AppProviders>
      <button onClick={() => setOpen(true)}>Remote stop</button>
      <ConfirmDialog open={open} title="Stop this session?" description="The customer is charged for energy so far." tone="danger" confirmLabel="Stop" onConfirm={onConfirm} onCancel={() => setOpen(false)} />
    </AppProviders>
  )
}

describe('ConfirmDialog', () => {
  it('is a labelled modal alertdialog that takes focus, traps Tab, closes on Escape and restores focus', async () => {
    const user = userEvent.setup()
    const onConfirm = vi.fn()
    render(<DialogDemo onConfirm={onConfirm} />)
    const opener = screen.getByRole('button', { name: 'Remote stop' })
    await user.click(opener)

    const dialog = screen.getByRole('alertdialog', { name: 'Stop this session?' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    expect(dialog).toHaveAccessibleDescription('The customer is charged for energy so far.')
    const cancel = screen.getByRole('button', { name: 'Cancel' })
    const stop = screen.getByRole('button', { name: 'Stop' })
    expect(cancel).toHaveFocus() // safe default
    await user.tab()
    expect(stop).toHaveFocus()
    await user.tab()
    expect(cancel).toHaveFocus() // wrapped
    await user.tab({ shift: true })
    expect(stop).toHaveFocus()

    await user.keyboard('{Escape}')
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(opener).toHaveFocus()
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('confirms with the confirm button', async () => {
    const user = userEvent.setup()
    const onConfirm = vi.fn()
    render(<DialogDemo onConfirm={onConfirm} />)
    await user.click(screen.getByRole('button', { name: 'Remote stop' }))
    await user.click(screen.getByRole('button', { name: 'Stop' }))
    expect(onConfirm).toHaveBeenCalledTimes(1)
  })
})

describe('state components and fields', () => {
  it('ErrorState is an alert with a working retry', async () => {
    const user = userEvent.setup()
    const retry = vi.fn()
    render(
      <AppProviders>
        <ErrorState message="Could not reach the server." onRetry={retry} />
      </AppProviders>,
    )
    const alert = screen.getByText('Could not load this.').closest('[role="alert"]')
    expect(alert).not.toBeNull()
    expect(alert).toHaveTextContent('Could not reach the server.')
    await user.click(screen.getByRole('button', { name: 'Try again' }))
    expect(retry).toHaveBeenCalledTimes(1)
  })

  it('LoadingBlock announces loading; EmptyState shows its title', () => {
    render(
      <AppProviders>
        <LoadingBlock />
        <EmptyState title="No sessions yet." />
      </AppProviders>,
    )
    const loading = screen.getByText('Loading…').closest('[role="status"]')
    expect(loading).toHaveAttribute('aria-busy', 'true')
    expect(screen.getByText('No sessions yet.')).toBeInTheDocument()
  })

  it('Field wires the label, hint and error to the control', () => {
    render(
      <AppProviders>
        <Field label="Amount" hint="Whole RWF" error="Too low">
          {(p) => <TextInput {...p} />}
        </Field>
      </AppProviders>,
    )
    const input = screen.getByLabelText('Amount')
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input).toHaveAccessibleDescription('Whole RWF Too low')
  })
})
