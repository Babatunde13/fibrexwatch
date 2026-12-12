import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import type { Role } from '../role'
import { makeCapabilities, makeDevice } from '../test/fixtures'
import { renderWithProviders } from '../test/render'
import type { Device } from '../types'
import { DeviceActions } from './DeviceActions'

const renderActions = (role: Role, overrides: Partial<Device> = {}, deviceBlocking = true) => {
  const handlers = {
    onHistory: vi.fn(),
    onEdit: vi.fn(),
    onArchive: vi.fn(),
    onRestore: vi.fn(),
    onDelete: vi.fn(),
    onBlock: vi.fn(),
  }
  renderWithProviders(
    <DeviceActions
      device={makeDevice(overrides)}
      capabilities={makeCapabilities({ deviceBlocking })}
      {...handlers}
    />,
    role,
  )
  return handlers
}

const openMenu = async (name = 'More device actions') => {
  await userEvent.click(screen.getByRole('button', { name }))
  await screen.findByRole('menu')
}

describe('DeviceActions', () => {
  it('gives a viewer only the history', async () => {
    const { onHistory } = renderActions('viewer')
    expect(screen.getAllByRole('button')).toHaveLength(1)
    await userEvent.click(screen.getByRole('button', { name: 'View device history' }))
    expect(onHistory).toHaveBeenCalledWith(makeDevice())
  })

  it('lets an admin edit and hide, but not block', async () => {
    const { onArchive } = renderActions('admin')
    expect(screen.getByRole('button', { name: 'Edit device' })).toBeInTheDocument()
    await openMenu()
    expect(screen.queryByText('Block Wi-Fi')).not.toBeInTheDocument()
    await userEvent.click(screen.getByText('Hide device'))
    expect(onArchive).toHaveBeenCalledOnce()
  })

  it('lets an owner block when the router supports it', async () => {
    const { onBlock } = renderActions('owner')
    await openMenu()
    await userEvent.click(screen.getByText('Block Wi-Fi'))
    expect(onBlock).toHaveBeenCalledOnce()
  })

  it('hides the block button when deviceBlocking is false', async () => {
    renderActions('owner', {}, false)
    await openMenu()
    expect(screen.getByText('Hide device')).toBeInTheDocument()
    expect(screen.queryByText('Block Wi-Fi')).not.toBeInTheDocument()
  })

  it('disables a queued block and removes it once blocked', async () => {
    renderActions('owner', { blockPending: true })
    await openMenu()
    expect(screen.getByRole('menuitem', { name: 'Block queued' })).toBeDisabled()
  })

  it('offers no block for a blocked device', async () => {
    renderActions('owner', { blockedAt: '2020-01-01T00:00:00Z' })
    await openMenu()
    expect(screen.queryByText(/Block/)).not.toBeInTheDocument()
  })

  describe('for a hidden device', () => {
    const hidden = { archivedAt: '2020-01-01T00:00:00Z' }

    it('shows a viewer nothing', () => {
      renderActions('viewer', hidden)
      expect(screen.queryByRole('button')).not.toBeInTheDocument()
    })

    it('lets an admin restore but not delete', async () => {
      renderActions('admin', hidden)
      await openMenu('Device actions')
      expect(screen.getByText('Restore')).toBeInTheDocument()
      expect(screen.queryByText('Delete forever')).not.toBeInTheDocument()
    })

    it('lets an owner delete', async () => {
      const { onDelete } = renderActions('owner', hidden)
      await openMenu('Device actions')
      await userEvent.click(screen.getByText('Delete forever'))
      expect(onDelete).toHaveBeenCalledOnce()
    })
  })
})
