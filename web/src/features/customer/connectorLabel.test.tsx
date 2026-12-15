import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { makeConnector } from '../../test/stations'
import { setLanguage } from '../../i18n'
import { ConnectorRow } from './ConnectorRow'
import { isStartable } from './stationFormat'
import { CONNECTOR_STATUSES } from './stationTypes'

function renderRow(over: Parameters<typeof makeConnector>[0]) {
  return render(
    <MemoryRouter>
      <ul>
        <ConnectorRow connector={makeConnector(over)} />
      </ul>
    </MemoryRouter>,
  )
}

describe('R100: the connector card says which charger it is on', () => {
  it('shows "DOVE-01 · connector 1" when the API provides a charger label', () => {
    renderRow({ number: 1, charger_label: 'DOVE-01' })
    expect(screen.getByText('DOVE-01 · connector 1')).toBeInTheDocument()
  })

  it('two chargers that both have a connector 1 are told apart', () => {
    render(
      <MemoryRouter>
        <ul>
          <ConnectorRow connector={makeConnector({ number: 1, charger_label: 'DOVE-01' })} />
          <ConnectorRow connector={makeConnector({ number: 1, charger_label: 'DOVE-02' })} />
        </ul>
      </MemoryRouter>,
    )
    expect(screen.getByText('DOVE-01 · connector 1')).toBeInTheDocument()
    expect(screen.getByText('DOVE-02 · connector 1')).toBeInTheDocument()
  })

  it.each([
    ['absent', undefined],
    ['null', null],
    ['blank', '  '],
  ])('is optional: %s keeps "Connector 1"', (_name, label) => {
    renderRow({ number: 1, charger_label: label })
    expect(screen.getByText('Connector 1')).toBeInTheDocument()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    renderRow({ number: 2, charger_label: 'DOVE-01' })
    expect(screen.getByText('DOVE-01 · connecteur 2')).toBeInTheDocument()
  })
})

describe('isStartable: only a connector that can be started now', () => {
  it('is true for available and preparing (R101), false for every other status', () => {
    expect(CONNECTOR_STATUSES.filter(isStartable)).toEqual(['available', 'preparing'])
  })
})
