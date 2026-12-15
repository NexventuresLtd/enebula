import { useTranslation } from 'react-i18next'
import { PARTNER_NAV } from '../app/nav'
import { SidebarShell } from './SidebarShell'

/** Partner portal frame (hotel and site partners). */
export function PartnerShell() {
  const { t } = useTranslation()
  return <SidebarShell home="/partner" areaLabel={t('area.partner')} navLabel={t('nav.partner')} items={PARTNER_NAV} />
}
