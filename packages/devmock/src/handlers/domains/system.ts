import { HttpResponse } from 'msw'
import { domainRoute } from '@jianmanager/devmock/inject'

/**
 * 系统公开信息域 mock：/system/info。
 *
 * 该端点在真实 CP 上无需认证（公开事实），mock 同样不挂 requireAuth。
 * devMode 恒 true：mock 世界本身就是开发环境，返回 false 反而失真；
 * 这也让页眉「开发模式」徽标在 mock 模式下处于常显状态，天然覆盖其视觉回归。
 */
export const handlers = [
  domainRoute('get', '/system/info', () => {
    return HttpResponse.json({
      version: '0.27.0-dev',
      devMode: true,
    })
  }),
]
