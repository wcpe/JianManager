import { afterEach, expect, it, vi } from 'vitest'

const { startMockWorker } = vi.hoisted(() => ({ startMockWorker: vi.fn() }))
vi.mock('../App', () => ({ default: () => null }))
vi.mock('react-dom/client', () => ({ createRoot: () => ({ render: vi.fn() }) }))
vi.mock('@jianmanager/devmock/browser', () => ({ worker: { use: vi.fn() }, startMockWorker }))
vi.mock('@jianmanager/devmock/runtime-control', () => ({ applyPersistedMockRuntime: vi.fn() }))
vi.mock('../components/devtools/gitHubSourceMock', () => ({ gitHubSourceHandlers: [] }))
vi.mock('../components/devtools/mock-polling', () => ({ installMockPollingControl: vi.fn(), loadPersistedPollingExclude: vi.fn() }))
vi.mock('../components/devtools/mount-mock-control-panel', () => ({ mountMockControlPanel: vi.fn() }))

const browser = window as Window & { __jmApiRequestPaths?: string[]; __JM_MOCK_READY__?: boolean }

afterEach(() => {
  vi.unstubAllEnvs()
  startMockWorker.mockClear()
  delete browser.__JM_MOCK_READY__
  delete browser.__jmApiRequestPaths
})

it.each(['0', 'false', '', '1'])('VITE_MOCK=%j 时入口与请求记录只在显式开启时启用', async flag => {
  vi.resetModules()
  vi.stubEnv('VITE_MOCK', flag)
  await import('../main')
  const { default: api } = await import('../api/client')
  await api.get('/instances/search', {
    adapter: async config => ({ config, data: {}, headers: {}, status: 200, statusText: 'OK' }),
  })
  expect(browser.__JM_MOCK_READY__).toBe(flag === '1' ? true : undefined)
  expect(startMockWorker).toHaveBeenCalledTimes(flag === '1' ? 1 : 0)
  expect(browser.__jmApiRequestPaths).toEqual(flag === '1' ? ['/api/v1/instances/search'] : undefined)
})
