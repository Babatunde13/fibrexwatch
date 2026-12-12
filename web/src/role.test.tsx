import { renderHook } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { RoleContext, canAdmin, isOwner, useRole, type Role } from './role'

describe('roles', () => {
  it.each<[Role, boolean, boolean]>([
    ['owner', true, true],
    ['admin', true, false],
    ['viewer', false, false],
  ])('%s: canAdmin=%s isOwner=%s', (role, admin, owner) => {
    expect(canAdmin(role)).toBe(admin)
    expect(isOwner(role)).toBe(owner)
    const { result } = renderHook(() => useRole(), {
      wrapper: ({ children }) => (
        <RoleContext.Provider value={role}>{children}</RoleContext.Provider>
      ),
    })
    expect(result.current).toEqual({ role, canAdmin: admin, isOwner: owner })
  })

  it('falls back to viewer without a provider', () => {
    expect(renderHook(() => useRole()).result.current.role).toBe('viewer')
  })
})
