/** 代理目标还需经过既有的路由检查。只有明确修改的直连地址才可独立于实例状态。 */
export function targetGate(status: string | undefined, custom: boolean) {
  if (status === 'RUNNING') return 'running'
  if (!status) return 'unknown'
  return custom ? 'custom' : 'blocked'
}

export function customEndpoint(server: string, port: number, host: string, defaultPort: number) {
  const normalize = (s: string) => s.trim().toLowerCase().replace(/\.$/, '')
  return !!normalize(server) && !!host && (normalize(server) !== normalize(host) || port !== defaultPort)
}
