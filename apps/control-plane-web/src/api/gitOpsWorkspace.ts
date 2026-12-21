import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from './client'

export interface GitOpsWorkspace { id: number; sourceId: number; ownerId: number; branch: string; headCommit: string; state: string; revision: number; rootPath: string; createdAt: string; updatedAt: string }
export interface GitOpsWorkspaceFile { id: number; workspaceId: number; path: string; content: string; revision: number; staged: boolean }
export interface GitOpsBaseline { id: number; sourceId: number; ownerId: number; environment: string; type: string; content: string; revision: number }
export interface SecretPreflight { targetIds: number[]; references: Array<{ name: string; available: boolean }> }

const ROOT = '/gitops'
const key = ['gitops', 'workspaces'] as const

export function useGitOpsWorkspaces(state?: string) {
  return useQuery({ queryKey: [...key, state], queryFn: async () => (await api.get<{ items: GitOpsWorkspace[]; total: number }>(`${ROOT}/workspaces`, { params: state ? { state } : undefined })).data, retry: false })
}
export function useGitOpsWorkspace(id: number | null) {
  return useQuery({ queryKey: [...key, id], enabled: id != null, queryFn: async () => (await api.get<GitOpsWorkspace>(`${ROOT}/workspaces/${id}`)).data, retry: false })
}
export function useCreateGitOpsWorkspace() {
  const client = useQueryClient()
  return useMutation({ mutationFn: async (input: { sourceId: number; branch: string }) => (await api.post<GitOpsWorkspace>(`${ROOT}/workspaces`, input)).data, onSuccess: () => client.invalidateQueries({ queryKey: key }) })
}
export function useGitOpsWorkspaceFiles(id: number | null, path?: string) {
  return useQuery({ queryKey: [...key, id, 'files', path], enabled: id != null, queryFn: async () => (await api.get<{ items: GitOpsWorkspaceFile[]; nextCursor: string | null }>(`${ROOT}/workspaces/${id}/files`, { params: path ? { path } : undefined })).data, retry: false })
}
export function useSaveGitOpsWorkspaceFile(id: number) {
  const client = useQueryClient()
  return useMutation({ mutationFn: async (input: { path: string; content: string; revision: number }) => (await api.put<GitOpsWorkspaceFile>(`${ROOT}/workspaces/${id}/files/${input.path}`, input)).data, onSuccess: () => client.invalidateQueries({ queryKey: [...key, id] }) })
}
export function useGitOpsBaselines(environment?: string) {
  return useQuery({ queryKey: ['gitops', 'baselines', environment], queryFn: async () => (await api.get<{ items: GitOpsBaseline[] }>(`${ROOT}/baselines`, { params: environment ? { environment } : undefined })).data, retry: false })
}
export function useSecretPreflight() {
  return useMutation({ mutationFn: async (input: { references: string[]; targetIds: number[] }) => (await api.post<SecretPreflight>(`${ROOT}/secrets/preflight`, input)).data })
}
