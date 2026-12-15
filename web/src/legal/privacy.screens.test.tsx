import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { renderApp, signedOut } from '../test/render'

/** Every personal-data use the customer screens show or send must be in the privacy text. */
describe('privacy text covers what the wallet, top-up, charging and receipt screens use', () => {
  it.each([
    ['the mobile-money number typed on the top-up form (sent to the provider)', /phone number used for the mobile-money payment/i],
    ['payment records shown on the top-up status: amount, channel, status, references', /amount, channel.*status.*reference/i],
    ['the wallet ledger and balance', /wallet and its ledger/i],
    ['the wallet PIN, kept only as a hash', /hash of your wallet PIN \(never the PIN itself\)/i],
    ['charging history, receipts and their masked phone', /charging history.*receipts/i],
    ['providers receive phone, amount and reference', /payment providers.*receive the phone number, amount and reference/i],
    ['no new storage on the device beyond language and map layer', /language and map layer choices.*stay on your device/i],
  ])('%s', async (_what, needle) => {
    signedOut()
    renderApp('/privacy')
    await screen.findByRole('heading', { level: 1 })
    expect(document.querySelector('article')!.textContent).toMatch(needle)
  })
})
