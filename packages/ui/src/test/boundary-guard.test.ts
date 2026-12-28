import { describe, expect, it } from 'vitest'
import manifest from '../../package.json'
import * as ui from '../index'

describe('设计系统公共接口', () => {
  it('可以独立加载组件，不暴露业务视图入口', () => {
    expect(ui.Button).toBeDefined()
    expect(ui.Dialog).toBeDefined()
    expect(ui.Input).toBeDefined()
    expect(Object.hasOwn(manifest.exports, './components/views/*')).toBe(false)
    expect(Object.hasOwn(ui, 'DangerConfirm')).toBe(false)
  })

  it('生产依赖仅包含设计系统所需模块', () => {
    expect(Object.keys(manifest.dependencies).sort()).toEqual([
      'class-variance-authority',
      'clsx',
      'lucide-react',
      'motion',
      'recharts',
      'tailwind-merge',
    ])
  })
})
