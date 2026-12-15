import { CircleAlert, Info, TriangleAlert } from 'lucide-react'
import { Badge } from '../../components/Badge'
import { useTranslation } from './i18n'

const TONE = { info: 'neutral', warning: 'warning', critical: 'danger' } as const
const ICON = { info: Info, warning: TriangleAlert, critical: CircleAlert } as const

export function Severity({ severity }: { severity: 'info' | 'warning' | 'critical' }) {
  const { t } = useTranslation()
  const Icon = ICON[severity] ?? Info
  return (
    <Badge tone={TONE[severity] ?? 'neutral'} className="gap-1">
      <Icon aria-hidden="true" className="size-3.5" />
      {t(`admin.severity.${severity}`, { defaultValue: severity })}
    </Badge>
  )
}
