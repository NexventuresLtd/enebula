import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../app/auth.store'
import { ADMIN_NAV, visibleAdminNav } from '../app/nav'
import { api } from '../lib/api'
import { SidebarShell } from './SidebarShell'

/** Admin console frame: sidebar items filtered by the user's permissions, with the number of open alerts. */
export function AdminShell() {
  const { t } = useTranslation()
  const user = useAuth((s) => s.user)
  const permissions = user?.permissions ?? []
  const alerts = useQuery({
    queryKey: ['admin', 'alerts-count'],
    enabled: permissions.includes('chargers:read'),
    refetchInterval: 30_000,
    queryFn: async ({ signal }) => {
      const total = (await api.getPage<unknown[]>('/admin/alerts?limit=1', { signal })).meta?.total
      return typeof total === 'number' ? total : 0
    },
  })
  const items = visibleAdminNav(ADMIN_NAV, permissions, user?.role).map((i) => (i.to === '/admin/alerts' ? { ...i, badge: alerts.data } : i))
  return <SidebarShell home="/admin" areaLabel={t('area.admin')} navLabel={t('nav.admin')} items={items} findCustomers={permissions.includes('customers:read')} />
}
