// 节点的制品部署预算为 30 秒，额外留出版本解析、传输和提交重启的时间。
export const PROBE_DEPLOY_TIMEOUT_MS = 60_000

/** 网关超时或连接中断时，制品可能已经落盘，应先核对状态再决定是否重试。 */
export function probeResultUnknown(error: unknown) {
  if (!error || typeof error !== 'object') return false
  const { code, response } = error as { code?: string; response?: { status?: number } }
  return code === 'ECONNABORTED' || code === 'ETIMEDOUT' || code === 'ERR_NETWORK'
    || response?.status === 502 || response?.status === 504
}
