import { TAB_KEYS, type TabKey } from './instance-console-tabs'

/** 左栏沿用 tab/section。右栏按最近访问顺序存放，首项为当前页签，显示顺序仍用页签偏好。 */
export function readSideTabs(params: URLSearchParams, primary: TabKey, visible: TabKey[] = TAB_KEYS): TabKey[] {
  const requested = new Set(params.get('side')?.split(','))
  return Array.from(requested).filter((key): key is TabKey =>
    key !== primary && visible.some(tab => tab === key),
  )
}

export function changePane(
  params: URLSearchParams, primary: TabKey, side: TabKey[], visible: TabKey[],
  direction: 'left' | 'right' | 'merge', tab?: TabKey,
): URLSearchParams {
  const next = new URLSearchParams(params)
  const right = side.filter(key => key !== tab)
  let left = primary
  if (direction === 'merge') {
    right.length = 0
  } else if (tab && visible.includes(tab)) {
    if (direction === 'right') {
      if (tab === primary) {
        const remaining = visible.filter(key => key !== tab && !right.includes(key))
        // 拖动当前页签时优先给左侧留下控制台，最后一个页签不能移走。
        const fallback = remaining.includes('terminal') ? 'terminal' : remaining[0]
        if (!fallback) return next
        left = fallback
      }
      right.unshift(tab)
    } else {
      left = tab
    }
  } else return next

  if (left !== primary || right.length) next.set('tab', left)
  if (right.length) next.set('side', right.join(','))
  else next.delete('side')
  if (left !== primary) {
    next.delete('seg')
    next.delete('section')
    if (left === side[0] && params.has('sideSection')) next.set('section', params.get('sideSection')!)
  }
  if (right[0] !== side[0]) {
    next.delete('sideSection')
    if (right[0] === primary && params.has('section')) next.set('sideSection', params.get('section')!)
  }
  return next
}
