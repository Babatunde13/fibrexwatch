import { createContext, useContext } from 'react'

/** Authorization role of the signed-in account. Roles are ordered: owner > admin > viewer. */
export type Role = 'owner' | 'admin' | 'viewer'

/**
 * The signed-in account's role. The API enforces every role check; the UI only hides or
 * disables controls the account cannot use, so a missing role falls back to the least access.
 */
export const RoleContext = createContext<Role>('viewer')

export const canAdmin = (role: Role) => role === 'admin' || role === 'owner'
export const isOwner = (role: Role) => role === 'owner'

/** Returns which role-gated controls the signed-in account may use. */
export function useRole() {
  const role = useContext(RoleContext)
  return { role, canAdmin: canAdmin(role), isOwner: isOwner(role) }
}
