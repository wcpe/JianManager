// Vite 注入的是字符串，普通构建的 "0" 不能触发模拟数据或请求记录。
export const mockEnabled = import.meta.env.VITE_MOCK === '1'

// 外壳照常挂载，首批请求等 MSW 完成接管。启动失败时沿用入口的真后端回退。
export let mockStartup: Promise<void> | undefined

let unblock: (() => void) | undefined
let generation = 0

export function trackMockStartup(worker: Promise<void>, report?: (ready?: boolean) => void) {
  // 热重载时复用已有的等待信号。即便旧任务先完成或一直未完成，
  // 已排队的请求和新请求也只由最新一轮的结果唤醒。
  const current = ++generation
  mockStartup ??= new Promise<void>((resolve) => { unblock = resolve })
  const release = (ready: boolean) => {
    if (current !== generation) return
    mockStartup = undefined
    unblock?.()
    unblock = undefined
    report?.(ready)
  }
  void worker.then(() => release(true), () => release(false))
  report?.(undefined)
}
