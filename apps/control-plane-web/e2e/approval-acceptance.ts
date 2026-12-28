/**
 * 决策按钮验收的前置数据契约。
 * mock 站点可以验证空态，真实控制面验收必须提供至少一条待审批记录。
 */
export function ensureDecisionData(items: readonly unknown[], required: boolean): boolean {
  if (items.length > 0) return true
  if (!required) return false
  throw new Error('真实审批验收需要至少一条待审批记录')
}
