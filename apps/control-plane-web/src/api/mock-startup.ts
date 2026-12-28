// 只跟踪当前这次开发环境启动。外壳照常挂载，首批请求等 MSW 完成接管。
// 启动失败时沿用入口的真后端回退。热重载期间旧任务不能解除新任务的等待。
export let mockStartup: Promise<void> | undefined

export function trackMockStartup(worker: Promise<void>) {
  const release = () => {
    if (mockStartup === settled) mockStartup = undefined
  }
  const settled = worker.then(release, release)
  mockStartup = settled
}
