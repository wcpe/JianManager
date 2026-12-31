import { useMutation, useQueryClient } from '@tanstack/react-query'
import api from './client'
import type { ImportPreview, PluginReview } from './gitOpsImport'
import type { ManagedFile } from './gitOpsManagedFiles'

interface ImpactItem {
  instanceId: number
  name: string
  serverType: string
  changed: number
  entries: Record<string, PluginReview>
  errorCode?: string
}

interface ImpactInput {
  environment: string
  revision: string
  instanceIds: number[]
}

interface Manifest {
  id: number
  sourceCommit: string
  environment: string
  digest: string
}

const remote = { timeout: 300_000 }

export function usePluginImpact() {
  return useMutation({
    mutationFn: async (input: ImpactInput) => {
      const { data } = await api.post<{ environment: string; revision: string; items: ImpactItem[] }>('/gitops/plugins/impact', input, remote)
      if (data.environment !== input.environment || data.revision !== input.revision ||
        data.items.length !== input.instanceIds.length || new Set(data.items.map(i => i.instanceId)).size !== input.instanceIds.length ||
        data.items.some(item => !input.instanceIds.includes(item.instanceId))) throw new Error('SOURCE_CHANGED')
      return data
    },
    gcTime: 0,
  })
}

export function useAdoptPlugins() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: async ({ instanceId, ...body }: { instanceId: number; batchId: number; entryIds: number[]; sourceCommit: string }) =>
      (await api.post<{ items: ManagedFile[] }>(`/gitops/managed-files/${instanceId}/adopt-plugins`, body, remote)).data,
    onSuccess: async (_, { instanceId }) => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ['gitops', 'managed-files', instanceId] }),
        client.invalidateQueries({ queryKey: ['gitops', 'drift'] }),
      ])
    },
    gcTime: 0,
  })
}

export function usePluginManifest() {
  return useMutation({
    mutationFn: async (batch: ImportPreview) => {
      const ids = batch.entries.filter(e => e.state === 'confirmed' && e.selected).map(e => e.id)
      if (batch.sourceType !== 'plugin_git' || !ids.length || !batch.instanceId || !batch.environment) throw new Error('INVALID_REQUEST')
      const { data: manifest } = await api.post<Manifest>('/gitops/manifests', {
        configScope: 'plugins', pluginEntryIds: ids, targetIds: [batch.instanceId], environment: batch.environment,
        sourceCommit: batch.sourceCommit, expectedRevision: batch.bindingRevision,
      }, remote)
      if (manifest.sourceCommit !== batch.sourceCommit || manifest.environment !== batch.environment || !(manifest.id > 0) ||
        !/^[a-f0-9]{64}$/.test(manifest.digest)) throw new Error('SOURCE_CHANGED')
      const { data: check } = await api.post<{ manifestId: number; state: string }>(`/gitops/manifests/${manifest.id}/verify`, undefined, remote)
      if (check.manifestId !== manifest.id || check.state !== 'verified') throw new Error('MANIFEST_INVALID')
      return manifest
    },
    gcTime: 0,
  })
}

export function usePluginApproval() {
  return useMutation({
    mutationFn: async ({ instanceId, manifest }: { instanceId: number; manifest: Manifest }) => {
      const { data } = await api.post<{ id: number; state: string }>('/gitops/deliveries', {
        manifestId: String(manifest.id), targetIds: [instanceId], mode: 'approval',
        idempotencyKey: `plugins-${manifest.id}-${instanceId}-${manifest.digest}`,
      }, remote)
      if (!(data.id > 0)) throw new Error('MANIFEST_INVALID')
      return data
    },
    gcTime: 0,
  })
}
