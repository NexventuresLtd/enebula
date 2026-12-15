import { Badge } from '../../components/Badge'
import { useTranslation } from './i18n'

const TONE = { info: 'neutral', warning: 'warning', critical: 'danger' } as const

export function Severity({ severity }: { severity: 'info' | 'warning' | 'critical' }) {
  const { t } = useTranslation()
  return <Badge tone={TONE[severity] ?? 'neutral'}>{t(`admin.severity.${severity}`, { defaultValue: severity })}</Badge>
}
