import { useTranslation } from './i18n'
import { Badge, type BadgeTone } from '../../components/Badge'
import { AlertIcon, BoltIcon, CalendarIcon, CheckCircleIcon, HelpCircleIcon, MinusCircleIcon, PlugIcon, PowerOffIcon } from './icons'
import type { StationState } from './stationFormat'
import type { ConnectorStatus } from './stationTypes'

type View = { label: string; tone: BadgeTone; Icon: typeof PlugIcon }

/**
 * One row per status the API can send (and per station-level state). Status
 * is always shown as an icon AND a word, never by colour alone, and only
 * `available` says "Available". Charging and occupied both say "In use":
 * nothing here promises when the connector frees up.
 */
const VIEWS: Record<ConnectorStatus | StationState, View> = {
  available: { label: 'status.available', tone: 'success', Icon: CheckCircleIcon },
  occupied: { label: 'status.inUse', tone: 'warning', Icon: PlugIcon },
  charging: { label: 'status.inUse', tone: 'warning', Icon: BoltIcon },
  busy: { label: 'status.inUse', tone: 'warning', Icon: BoltIcon },
  preparing: { label: 'status.preparing', tone: 'warning', Icon: PlugIcon },
  finishing: { label: 'status.finishing', tone: 'warning', Icon: PlugIcon },
  reserved: { label: 'status.reserved', tone: 'info', Icon: CalendarIcon },
  offline: { label: 'status.offline', tone: 'neutral', Icon: PowerOffIcon },
  faulted: { label: 'status.faulted', tone: 'danger', Icon: AlertIcon },
  unavailable: { label: 'status.unavailable', tone: 'neutral', Icon: MinusCircleIcon },
  unverified: { label: 'status.unverified', tone: 'neutral', Icon: HelpCircleIcon },
}

/** Status pill for a connector or a whole station. */
export function StatusBadge({ status }: { status: ConnectorStatus | StationState }) {
  const { t } = useTranslation()
  const { label, tone, Icon } = VIEWS[status]
  return (
    <Badge tone={tone} data-status={status} className="gap-1 whitespace-nowrap">
      <Icon className="size-4" />
      {t(label)}
    </Badge>
  )
}
