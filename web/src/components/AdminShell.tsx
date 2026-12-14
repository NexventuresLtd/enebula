import { useTranslation } from 'react-i18next'
import { useAuth } from '../app/auth.store'
import { ADMIN_NAV, visibleAdminNav } from '../app/nav'
import { SidebarShell } from './SidebarShell'

/** Admin console frame: sidebar items filtered by the user's permissions. */
export function AdminShell() {
  const { t } = useTranslation()
  const permissions = useAuth((s) => s.user?.permissions)
  return <SidebarShell home="/admin" areaLabel={t('area.admin')} navLabel={t('nav.admin')} items={visibleAdminNav(ADMIN_NAV, permissions ?? [])} />
}
