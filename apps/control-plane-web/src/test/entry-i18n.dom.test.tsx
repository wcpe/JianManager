import { expect, it, vi } from 'vitest'
import { queryClient } from '@/lib/shared/query-client'

// 用一个尚未初始化的独立实例启动入口，避免测试环境或页面的间接导入掩盖遗漏。
vi.mock('i18next', async (importOriginal) => {
  const original = await importOriginal<typeof import('i18next')>()
  return { ...original, default: original.createInstance() }
})
vi.mock('../App', () => ({ default: () => null }))

const { render } = vi.hoisted(() => ({ render: vi.fn() }))
vi.mock('react-dom/client', () => ({ createRoot: () => ({ render }) }))

it('首次挂载前已注册主语言包和联邦日志文案', async () => {
  const { default: i18n } = await import('i18next')
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  document.body.innerHTML = '<div id="root"></div>'
  render.mockImplementation(() => {
    expect(i18n.isInitialized).toBe(true)
    for (const lng of ['zh', 'en']) {
      const t = i18n.getFixedT(lng)
      expect(t('login.submit')).not.toBe('login.submit')
      expect(t('nav.workspaceOps')).not.toBe('nav.workspaceOps')
      expect(i18n.getResource(lng, 'translation', 'logsFederation.reasons.unknown')).toBeTruthy()
    }
  })
  try {
    await import('../main')
    expect(render).toHaveBeenCalledOnce()
    expect(invalidate).not.toHaveBeenCalled()
  } finally {
    invalidate.mockRestore()
    document.body.replaceChildren()
  }
})
