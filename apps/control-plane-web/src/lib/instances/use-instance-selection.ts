import { useCallback, useMemo, useState } from 'react'
import { applySelectionClick, invertSelection } from './instance-view-prefs'

interface VisibleRow {
  kind: 'group' | 'instance'
  instance?: { id: number }
}

/** 多个组内的同一实例只操作一次。收起分支时去掉不再可见的目标，翻页和换筛选时清空。 */
export function useInstanceSelection(rows: VisibleRow[], scope: string) {
  const ids = useMemo(() => {
    const visible = new Set<number>()
    for (const row of rows) {
      if (row.kind === 'instance' && row.instance) visible.add(row.instance.id)
    }
    return [...visible]
  }, [rows])
  const [state, setState] = useState(() => ({ scope, ids: [] as number[] }))
  const selected = useMemo(() => {
    if (scope !== state.scope) return []
    const allowed = new Set(ids)
    return state.ids.filter((id) => allowed.has(id))
  }, [ids, scope, state])
  if (scope !== state.scope || selected.length !== state.ids.length) {
    setState({ scope, ids: selected })
  }
  const selectedIdSet = useMemo(() => new Set(selected), [selected])
  const allSelected = ids.length > 0 && selected.length === ids.length
  const setSelectedIds = useCallback((values: number[]) => {
    setState((prev) => prev.scope === scope ? { scope, ids: values } : prev)
  }, [scope])
  const toggle = useCallback((id: number, shiftKey = false) => {
    setState((prev) => {
      if (prev.scope !== scope) return prev
      const next = applySelectionClick({
        orderedIds: ids, selected: new Set(prev.ids), targetId: id, shiftKey, ctrlKey: !shiftKey,
      })
      return { scope, ids: [...next] }
    })
  }, [scope, ids])
  return {
    selectedIds: selected, selectedIdSet, setSelectedIds, toggle, allSelected, visibleCount: ids.length,
    clearSelection: () => setSelectedIds([]),
    toggleAll: () => setSelectedIds(allSelected ? [] : ids),
    invertAll: () => setSelectedIds([...invertSelection(ids, selectedIdSet)]),
  }
}
