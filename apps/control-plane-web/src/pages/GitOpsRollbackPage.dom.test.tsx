import { screen } from '@testing-library/react'
import { Route, Routes } from 'react-router'
import { http, HttpResponse } from 'msw'
import { expect, it } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import GitOpsRollbackPage from './GitOpsRollbackPage'

it.each(['confirmed', 'other-target', 'stale-process', 'other-manifest'])('配置回退核对实际生效 %s', async mode => {
  loginMockUser()
  const digest = 'd'.repeat(64)
  const checkedAt = '2026-01-01T10:10:00Z'
  const updatedAt = '2026-01-01T10:00:00Z'
  const order = { id: 1, state: 'succeeded', approvalState: 'approved', targetIds: [12], targetManifestId: 5,
    replayManifestId: 6, deliveryId: 8, environment: 'test', createdBy: 1, updatedAt, createdAt: updatedAt }
  const proof = { kind: 'runtime_verified', platform: 'paper', observedMax: 20, motdVerified: true,
    manifestDigest: digest, fileCount: 3, targetCount: 1, generation: digest, checkedAt, evidenceBatches: [9],
    processStartedAt: mode === 'stale-process' ? updatedAt : '2026-01-01T10:02:00Z' }
  server.use(
    http.get(API('/gitops/rollbacks/1'), () => HttpResponse.json(order)),
    http.get(API('/gitops/rollbacks/1/targets'), () => HttpResponse.json({ items: [
      { id: 2, instanceId: 12, state: 'succeeded', reason: 'disk_written_pending_restart' }], total: 1 })),
    http.get(API('/gitops/deliveries/8'), () => HttpResponse.json({ id: 8, manifestId: mode === 'other-manifest' ? '7' : '6',
      createdBy: 1, state: 'succeeded', manifestDigest: digest, updatedAt, verification: proof })),
    http.get(API('/gitops/deliveries/8/targets'), () => HttpResponse.json({ total: 1, items: [
      { id: 2, batchId: 8, targetId: mode === 'other-target' ? 13 : 12, state: 'readback_ok',
        expectedDigest: digest, appliedDigest: digest }] })),
  )
  const { queryClient } = renderWithProviders(
    <Routes><Route path="/gitops/rollback/:id" element={<GitOpsRollbackPage />} /></Routes>, { route: '/gitops/rollback/1' })
  if (mode === 'confirmed') {
    expect(await screen.findByTestId('rollback-verification')).toHaveTextContent('Paper 实测人数上限 20 人')
    expect(screen.queryByText(/已核验磁盘内容/)).not.toBeInTheDocument()
  } else {
    expect(await screen.findByText(/已核验磁盘内容/)).toBeVisible()
    await queryClient.refetchQueries({ type: 'active' })
    expect(screen.queryByTestId('rollback-verification')).not.toBeInTheDocument()
  }
})
