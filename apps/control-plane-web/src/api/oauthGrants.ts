import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'

/**
 * OAuth 授权管理。
 *
 * 这里管的是「哪些外部客户端被允许代表我访问 JM」：用户通过 OAuth 授权流程
 * 同意某个客户端（如第三方工具、AI 助手）接入后，会在此留下一条授权记录。
 * 撤销即断开该客户端：它的刷新令牌立即失效，无法再续期，已签发的短时访问
 * 令牌最长一小时后自然过期。
 *
 * 与 `/my-tokens` 的区别：那里是人类自己持有的长期凭证（jmut_），这里是
 * 交给外部客户端的委派授权，用户不持有任何明文。
 */

/** 一条授权记录：后端 OAuthGrantView 序列化结果。 */
export interface OAuthGrant {
	clientId: string
	clientName: string
	scope: string
	createdAt: string
	expiresAt: string
}

const KEY = ['oauth-grants'] as const

/** 当前用户已授权的客户端列表。 */
export function useOAuthGrants() {
	return useQuery({
		queryKey: KEY,
		queryFn: async (): Promise<OAuthGrant[]> => {
			const { data } = await api.get<{ grants: OAuthGrant[] }>('/oauth/grants')
			return data.grants ?? []
		},
	})
}

/** 撤销对某个客户端的授权。 */
export function useRevokeOAuthGrant() {
	const qc = useQueryClient()
	return useMutation({
		mutationFn: async (clientId: string): Promise<void> => {
			await api.delete(`/oauth/grants/${encodeURIComponent(clientId)}`)
		},
		onSuccess: () => {
			void qc.invalidateQueries({ queryKey: KEY })
		},
	})
}

/** 从错误对象里取出可展示的信息。 */
export function errMsg(e: unknown): string {
	const err = e as { response?: { data?: { message?: string } }; message?: string }
	return err?.response?.data?.message ?? err?.message ?? '未知错误'
}
