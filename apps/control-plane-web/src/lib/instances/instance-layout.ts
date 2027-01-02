import { TAB_KEYS, type TabKey } from './instance-console-tabs'
import { preferenceStorage } from './preference-storage'

interface Layout {
  side: TabKey[]
  width: number
  compact?: boolean
  desktop?: boolean
}

export const paneSteps = [35, 40, 45, 50, 55, 60, 65]

export function paneWidth(value: number) {
  return Math.min(65, Math.max(35, Math.round(value / 5) * 5))
}

const layout = preferenceStorage<Layout>({ side: [], width: 50 }, value => {
  const raw = (value ?? {}) as Partial<Layout>
  return {
    side: Array.isArray(raw.side) ? [...new Set(raw.side.filter(tab => TAB_KEYS.includes(tab)))] : [],
    width: paneSteps.includes(raw.width ?? 0) ? raw.width! : 50,
    compact: typeof raw.compact === 'boolean' ? raw.compact : undefined,
    desktop: typeof raw.desktop === 'boolean' ? raw.desktop : undefined,
  }
})

// 只允许持久化布局，不存搜索条件、连接信息、命令或编辑内容。
export function layoutKey(userId: number | null, instanceId: number) {
  return `jm.instances.layout.v1.${userId ?? 'anonymous'}.${instanceId}`
}

export const readLayout = layout.read
export function rememberLayout(key: string, patch: Partial<Layout>) {
  layout.write(key, { ...readLayout(key), ...patch })
}
