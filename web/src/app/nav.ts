import { Banknote, Building2, ChartNoAxesCombined, LayoutDashboard, MapPinned, PlugZap, ReceiptText, ScrollText, Siren, Tags, UserCog, Users } from 'lucide-react'
import type { Role } from './roles'
import type { SidebarItem } from '../components/SidebarShell'

export interface AdminNavItem extends SidebarItem {
  /** Permission (from /auth/me) needed to see the item; none = every staff role. */
  permission?: string
  /** Shows the whole network: the API refuses it to station managers. */
  network?: boolean
}

/** Admin sidebar. The server enforces RBAC; this only hides what a role cannot use. */
export const ADMIN_NAV: AdminNavItem[] = [
  { to: '/admin', labelKey: 'nav.dashboard', icon: LayoutDashboard, end: true, network: true },
  { to: '/admin/stations', labelKey: 'nav.stations', icon: MapPinned, permission: 'chargers:read' },
  { to: '/admin/chargers', labelKey: 'nav.chargers', icon: PlugZap, permission: 'chargers:read' },
  { to: '/admin/sessions', labelKey: 'nav.sessions', icon: ReceiptText, permission: 'chargers:read' },
  { to: '/admin/alerts', labelKey: 'nav.alerts', icon: Siren, permission: 'chargers:read' },
  { to: '/admin/payments', labelKey: 'nav.payments', icon: Banknote, permission: 'finance:read' },
  { to: '/admin/customers', labelKey: 'nav.customers', icon: Users, permission: 'customers:read' },
  { to: '/admin/users', labelKey: 'nav.users', icon: UserCog, permission: 'orgs:write' },
  // Every role with orgs:write also holds tariffs:write (agreements live here); adding accounts needs orgs:write.
  { to: '/admin/organizations', labelKey: 'nav.organizations', icon: Building2, permission: 'tariffs:write' },
  { to: '/admin/tariffs', labelKey: 'nav.tariffs', icon: Tags, permission: 'tariffs:write' },
  { to: '/admin/audit', labelKey: 'nav.audit', icon: ScrollText, permission: 'audit:read' },
]

export function visibleAdminNav(items: AdminNavItem[], permissions: readonly string[], role?: Role): AdminNavItem[] {
  return items.filter((i) => (!i.permission || permissions.includes(i.permission)) && !(i.network && role === 'station_manager'))
}

export const PARTNER_NAV: SidebarItem[] = [
  { to: '/partner', labelKey: 'nav.summary', icon: ChartNoAxesCombined, end: true },
  { to: '/partner/chargers', labelKey: 'nav.chargers', icon: PlugZap },
  { to: '/partner/sessions', labelKey: 'nav.sessions', icon: ReceiptText },
]
