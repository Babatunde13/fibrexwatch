import type { ReactNode } from 'react'
import { MantineProvider } from '@mantine/core'
import { Notifications } from '@mantine/notifications'
import { render } from '@testing-library/react'
import { RoleContext, type Role } from '../role'

/** Renders inside the providers the app uses. `env="test"` turns Mantine transitions off. */
export function renderWithProviders(ui: ReactNode, role: Role = 'owner') {
  return render(
    <MantineProvider env="test">
      <Notifications />
      <RoleContext.Provider value={role}>{ui}</RoleContext.Provider>
    </MantineProvider>,
  )
}
