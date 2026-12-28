import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { loginMockUserAs } from '@/test/auth'
import { TextLogWorkbench } from './TextLogWorkbench'
import { downloadLogSnapshot } from '@/lib/logs/log-snapshot-export'

vi.mock('@/lib/logs/log-snapshot-export', () => ({ downloadLogSnapshot: vi.fn() }))

const props = { nodes: [{ id: 1, name: 'dev-node', status: 1 }], onNodeChange: () => {}, sourceControl: <span>source</span> }
const failedLine = 'time=2026-11-11T10:00:01Z level=ERROR msg="failed"'
const tail = { content: ['time=2026-11-11T10:00:00Z level=INFO msg="ready"', failedLine].join('\n'), truncated: true, fileBytes: 100000, path: '/var/log/process.log' }

beforeEach(() => {
  loginMockUserAs(10)
  vi.mocked(downloadLogSnapshot).mockClear()
  document.getSelection()?.removeAllRanges()
})

describe('text log windows', () => {
  it('reads the node text window without VL or persistent explanatory captions', async () => {
    server.use(http.get(API('/nodes/1/diagnostics/log'), ({ request }) => {
      expect(new URL(request.url).searchParams.get('lines')).toBe('200')
      return HttpResponse.json(tail)
    }), http.get(API('/logs/federation'), () => { throw new Error('file logs must never query VL') }))
    renderWithProviders(<TextLogWorkbench {...props} kind="worker" nodeId={1} />)
    expect(await screen.findByText(failedLine)).toBeInTheDocument()
    expect(screen.getByText(tail.path)).toBeInTheDocument()
    expect(screen.getByTestId('logs-text-status')).toBeEmptyDOMElement()
    expect(screen.queryByText(/搜索与级别筛选仅作用于|已截断，更早内容仍在原文件中/)).not.toBeInTheDocument()
    expect(screen.getByTestId('logs-text-export')).toHaveAccessibleName('导出')
    expect(screen.queryByTestId('logs-federation-insights')).not.toBeInTheDocument()
    const user = userEvent.setup()
    await user.type(screen.getByPlaceholderText('搜索已加载文本…'), 'failed')
    expect(screen.getAllByTestId('log-message')).toHaveLength(1)
  })

  it('requires an explicit node and does not invent an all-node file window', async () => {
    renderWithProviders(<TextLogWorkbench {...props} kind="worker" nodeId={null} />)
    expect(screen.getByTestId('logs-empty-state')).toHaveAttribute('data-empty-reason', 'choose_node')
    expect(screen.getByRole('button', { name: '刷新' })).toBeDisabled()
  })

  it('shows source failures rather than treating an unread file as an empty success', async () => {
    server.use(http.get(API('/diagnostics/log'), () => HttpResponse.json({ message: 'log file unavailable' }, { status: 503 })))
    renderWithProviders(<TextLogWorkbench {...props} kind="control_plane" nodeId={null} />)
    expect(await screen.findByRole('alert')).toHaveTextContent('log file unavailable')
    expect(screen.getByTestId('logs-empty-state')).toHaveAttribute('data-empty-success', 'false')
  })

  it('exports only the visible filtered file window with its truncation and capture boundary', async () => {
    server.use(http.get(API('/nodes/1/diagnostics/log'), () => HttpResponse.json(tail)))
    renderWithProviders(<TextLogWorkbench {...props} kind="worker" nodeId={1} />)
    await screen.findByText(failedLine)
    const user = userEvent.setup()
    await user.type(screen.getByPlaceholderText('搜索已加载文本…'), 'failed')
    await user.click(screen.getByTestId('logs-text-export'))
    expect(downloadLogSnapshot).toHaveBeenCalledOnce()
    const [items, windows, prefix] = vi.mocked(downloadLogSnapshot).mock.calls[0]
    expect(items).toHaveLength(1)
    expect(items[0]).toMatchObject({ source: 'worker', nodeId: 1, id: 1, level: 'error', message: failedLine, time: '2026-11-11T10:00:01Z' })
    expect(windows[0]).toMatchObject({ source: 'worker', status: 'ready', loadedRows: 2, limit: 200, truncated: true, capturedAt: expect.any(String) })
    expect(prefix).toBe('node-1-logs')
  })

  it('keeps native text selection and releases refresh after selection is cleared', async () => {
    server.use(http.get(API('/diagnostics/log'), () => HttpResponse.json(tail)))
    renderWithProviders(<TextLogWorkbench {...props} kind="control_plane" nodeId={null} />)
    await screen.findByText(failedLine)
    const message = screen.getAllByTestId('log-message')[0]
    const range = document.createRange()
    range.selectNodeContents(message)
    document.getSelection()?.addRange(range)
    fireEvent(document, new Event('selectionchange'))
    await waitFor(() => expect(screen.getByRole('button', { name: '刷新' })).toBeDisabled())
    expect(document.getSelection()?.toString()).toBe(failedLine)
    document.getSelection()?.removeAllRanges()
    fireEvent(document, new Event('selectionchange'))
    await waitFor(() => expect(screen.getByRole('button', { name: '刷新' })).toBeEnabled())
  })
})
