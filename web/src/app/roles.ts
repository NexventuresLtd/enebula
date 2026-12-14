/** Backend roles (users.role). */
export type Role =
  | 'super_admin'
  | 'enebula_admin'
  | 'operations_manager'
  | 'station_manager'
  | 'partner_admin'
  | 'partner_staff'
  | 'customer'
  | 'support_agent'

/** The three experiences of the web app. */
export type Area = 'customer' | 'admin' | 'partner'

const STAFF: readonly Role[] = ['super_admin', 'enebula_admin', 'operations_manager', 'station_manager', 'support_agent']
const PARTNER: readonly Role[] = ['partner_admin', 'partner_staff']

export function areaForRole(role: Role): Area {
  if (STAFF.includes(role)) return 'admin'
  if (PARTNER.includes(role)) return 'partner'
  return 'customer'
}

const HOME: Record<Area, string> = { customer: '/', admin: '/admin', partner: '/partner' }

/** Where a signed-in user of this role lands. */
export function homeFor(role: Role): string {
  return HOME[areaForRole(role)]
}

/** The sign-in page for an area. */
export function signInPathFor(area: Area): string {
  return area === 'customer' ? '/signin' : '/staff/signin'
}
