import type { TFunction } from 'i18next'

/** 
 * 玩家治理的核心契约。
 *
 * 归包理由：实例玩家分区与玩家独立页都要读它，应用侧 API 层改从包 import，
 * 避免两处各写一份。
 */

/** 一名在线玩家及其所在子服。 */
export interface OnlinePlayer {
  name: string
  instanceId: number
  instanceName: string
}

/** 单个后端子服的探针可用性（优雅降级提示）。 */
export interface BackendStatus {
  instanceId: number
  instanceName: string
  available: boolean
  /** 指标明确给出的总人数，未提供时不能把抽样名单长度视作总人数。 */
  onlineCount?: number
  rosterIncomplete?: boolean
  error?: string
}

/** 在线玩家聚合结果。 */
export interface OnlinePlayersResult {
  players: OnlinePlayer[]
  backends: BackendStatus[]
}

/** 踢/封/解封在多后端的执行汇总。 */
export interface PlayerActionResult {
  player: string
  action: string
  total: number
  succeeded: number
  failed: number
  scopeIncomplete?: boolean
  alreadyUnbanned?: boolean
  recheckRequired?: boolean
  unknownTargets?: boolean
  results: { instanceId: number; instanceName: string; ok: boolean; outcomeUnknown?: boolean; output?: string; error?: string }[]
}

/** 封禁记录。 */
export interface BanRecord {
  id: number
  uuid: string
  playerName: string
  reason: string
  scope: 'network' | 'instance' | 'global'
  scopeId: number
  operatorId: number
  active: boolean
  createdAt: string
  unbannedAt?: string | null
  operator?: { id: number; username: string }
}

/** 单后端白名单查询结果。 */
export interface WhitelistResult {
  instanceId: number
  available: boolean
  readOnly?: boolean
  unresolvedCount?: number
  players: string[]
  error?: string
}

/**
 * 单后端上的动作结果。
 *
 * 白名单增删端点返回的就是这个结构（后端 `PlayerActionItem`）。它的 `ok` 是**业务**成败：
 * 探针不可达时 ok=false 且 error 有值。调用方必须看它，不能只看 HTTP 状态码——
 * 否则会把「命令没下达」当成成功，顺手清空用户输入。
 */
export interface PlayerActionItem {
  instanceId: number
  instanceName: string
  ok: boolean
  output?: string
  error?: string
}

/** HTTP 成功仅代表取得了回执。范围缺失、零目标或任一失败都不能提示已解封。 */
export function unbanFailure(result: PlayerActionResult, t: TFunction): string | undefined {
  if (result.alreadyUnbanned) return
  const warnings: string[] = []
  if (result.results?.some(item => item.outcomeUnknown)) warnings.push(t('players.receiptUnknown'))
  if (result.recheckRequired) warnings.push(t('players.unbanRecheck'))
  if (result.unknownTargets) warnings.push(t('players.unbanUnknownTargets'))
  if (!warnings.length && result.scopeIncomplete) warnings.push(t('players.unbanIncomplete'))
  if (warnings.length) {
    if (result.total) warnings.unshift(t('players.actionResult', { succeeded: result.succeeded, failed: result.failed }))
    return warnings.join(' · ')
  }
  if (!result.total) return t('players.unbanNoTarget')
  if (result.failed || result.succeeded !== result.total) {
    return t('players.unbanFailed', { succeeded: result.succeeded, failed: result.failed })
  }
}
