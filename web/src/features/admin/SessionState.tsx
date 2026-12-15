import { Badge, type BadgeTone } from '../../components/Badge'
import { useTranslation } from './i18n'

const TONE: Record<string, BadgeTone> = { charging: 'brand', completed: 'success', failed: 'danger', interrupted: 'warning', reconciliation_pending: 'warning' }

export function SessionState({ state }: { state: string }) {
  const { t } = useTranslation()
  return <Badge tone={TONE[state] ?? 'neutral'}>{t(`admin.sessionState.${state}`, { defaultValue: state })}</Badge>
}
