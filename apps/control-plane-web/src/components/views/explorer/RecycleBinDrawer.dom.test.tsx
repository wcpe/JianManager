import { describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import RecycleBinDrawer from './RecycleBinDrawer'

describe('RecycleBinDrawer 异步错误边界', () => {
  it('异步回收站动作会收口 Promise，避免未处理 rejection', async () => {
    const user = userEvent.setup()
    const restorePromise = Promise.resolve()
    const catchSpy = vi.spyOn(restorePromise, 'catch')

    renderWithProviders(
      <RecycleBinDrawer
        open
        onOpenChange={() => undefined}
        items={[{ id: 7, name: 'server.properties', originalPath: 'server.properties', deletedAt: new Date().toISOString(), isDir: false, size: 1 }]}
        loading={false}
        failed={false}
        onRestore={() => restorePromise}
        onPurge={() => undefined}
      />,
    )

    await user.click(screen.getByRole('button', { name: '恢复' }))
    expect(catchSpy).toHaveBeenCalledTimes(1)
  })
})
