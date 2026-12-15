import { Badge, type BadgeTone } from '../../components/Badge'
import { useTranslation } from './i18n'

const TONE: Record<string, BadgeTone> = {
  available: 'success',
  charging: 'brand',
  preparing: 'info',
  finishing: 'info',
  occupied: 'info',
  reserved: 'info',
  offline: 'neutral',
  unavailable: 'neutral',
  faulted: 'danger',
}

/** Connector or charger status as a pill, from `effective_status` (never the raw OCPP value). */
export function StatusPill({ status }: { status: string }) {
  const { t } = useTranslation()
  return <Badge tone={TONE[status] ?? 'neutral'}>{t(`admin.status.${status}`, { defaultValue: status })}</Badge>
}

export function OnlinePill({ online }: { online: boolean }) {
  const { t } = useTranslation()
  return <Badge tone={online ? 'success' : 'neutral'}>{online ? t('admin.status.online') : t('admin.status.offline')}</Badge>
}
