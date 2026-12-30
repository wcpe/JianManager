import { useEffect, useMemo, useState } from 'react'
import type { InstanceInfo } from './instance-types'

const BATCH_LIMIT = 50
const ROW = '[data-instance-id]'

/** 表格和虚拟卡片均按实际可视范围取数。一个实例可能在多个分组中出现。 */
export function useInstancePageWindow(root: HTMLElement | null, instances: InstanceInfo[]) {
  const [visible, setVisible] = useState<number[]>([])
  const observe = instances.length > BATCH_LIMIT && typeof IntersectionObserver !== 'undefined'
  useEffect(() => {
    if (!observe || !root) return
    const tracked = new Set<Element>()
    const active = new Set<Element>()
    const publish = () => {
      const next = [...new Set([...active].map((el) => Number(el.getAttribute('data-instance-id'))).filter(id => id > 0))]
      setVisible((previous) => previous.length === next.length && previous.every((id, i) => id === next[i]) ? previous : next)
    }
    const observer = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        if (!tracked.has(entry.target)) continue
        if (entry.isIntersecting) active.add(entry.target)
        else active.delete(entry.target)
      }
      publish()
    // 列表随工作区滚动，使用列表自身的完整高度会把页尾误算成首屏。
    }, { root: root.closest('[data-workspace-scroll]') ?? root, rootMargin: '220px 0px' })
    const register = (el: Element) => {
      if (tracked.has(el)) return
      tracked.add(el)
      observer.observe(el)
    }
    root.querySelectorAll(ROW).forEach(register)
    // 卡片滚动时行节点会进出虚拟窗口，分组收起时节点也会被移除。
    const mutations = new MutationObserver((records) => {
      const visit = (nodes: NodeList, callback: (el: Element) => void) => {
        for (const node of nodes) {
          if (!(node instanceof Element)) continue
          if (node.matches(ROW)) callback(node)
          else node.querySelectorAll(ROW).forEach(callback)
        }
      }
      let changed = false
      const unregister = (el: Element) => {
        tracked.delete(el)
        if (active.delete(el)) changed = true
        observer.unobserve(el)
      }
      for (const record of records) {
        if (record.type === 'attributes') {
          const row = record.target as Element
          if (!row.matches(ROW) || !root.contains(row)) unregister(row)
          else if (active.has(row)) changed = true
          else register(row)
          continue
        }
        visit(record.removedNodes, unregister)
        visit(record.addedNodes, register)
      }
      // 折叠最后一组、原位复用行都可能不再触发相交变化。
      if (changed) publish()
    })
    mutations.observe(root, { subtree: true, childList: true, attributeFilter: ['data-instance-id'] })
    return () => {
      mutations.disconnect()
      observer.disconnect()
    }
  }, [observe, root])
  return useMemo(() => {
    if (!observe) return instances.slice(0, BATCH_LIMIT)
    const ids = new Set(visible)
    return instances.filter((instance) => ids.has(instance.id)).slice(0, BATCH_LIMIT)
  }, [instances, observe, visible])
}
