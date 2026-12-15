import type { User } from '../app/auth.store'

export function makeUser(role: User['role'], over: Partial<User> = {}): User {
  return {
    id: '0193f5f2-0000-7000-8000-000000000001',
    role,
    org_id: role.startsWith('partner') ? '0193f5f2-0000-7000-8000-0000000000aa' : null,
    phone: role === 'customer' ? '+250788123456' : null,
    email: role === 'customer' ? null : 'staff@enebularw.com',
    full_name: role === 'customer' ? 'Amina K.' : 'Staff Person',
    permissions: [],
    phone_verified: true,
    has_password: true,
    must_change_password: false,
    ...over,
  }
}

export function session(role: User['role'], token = 'access-1', over: Partial<User> = {}) {
  return { access_token: token, token_type: 'Bearer', expires_in: 900, user: makeUser(role, over) }
}
