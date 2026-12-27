import { describe, expect, it } from 'vitest'
import { needsRetentionConfirmation, parseDirectories, validateWorldPolicy, worldBackupPath } from './world-backup'

const policy = {
  revision: 2, enabled: false, storageId: 5, worldDirs: ['moon', 'moon_nether'], pluginDirs: ['plugins/Map/tiles'],
  passwordEnv: 'JM_WORLD_BACKUP_MOON_2', intervalMinutes: 60, keepLast: 7,
}

describe('世界备份策略输入', () => {
  it('按行分隔目录，保留名称内部空格，落点按实例区分并兼容空前缀', () => {
    expect(parseDirectories(' moon base \r\n mine\n \n')).toEqual(['moon base', 'mine'])
    expect(worldBackupPath('archive/', 'instance-uuid')).toBe('archive/world-backups/instance-uuid')
    expect(worldBackupPath('', 'other')).toBe('world-backups/other')
  })

  it.each([
    { worldDirs: [] }, { worldDirs: ['/moon'] }, { worldDirs: ['..'] }, { worldDirs: ['.'] },
    { worldDirs: ['moon//x'] }, { worldDirs: ['C:\\world'] }, { worldDirs: ['**'] }, { worldDirs: ['plugins'] },
    { worldDirs: ['Moon', 'moon/region'] }, { worldDirs: ['Plugins/Map'] }, { worldDirs: ['a/ b'] },
    { worldDirs: ['a\u0001'] }, { worldDirs: ['a[b]'] }, { pluginDirs: ['Plugins/Map/data'] },
    { worldDirs: ['moon', 'moon'] }, { worldDirs: ['mine/region', 'mine'] }, { worldDirs: ['mine', 'mine/region'] },
    { pluginDirs: ['plugins/Map'] }, { pluginDirs: ['plugins/Map/..'] }, { pluginDirs: ['mods/Test/data'] },
    { pluginDirs: ['plugins/Map/data', 'plugins/Map/data/x'] },
    { worldDirs: Array.from({ length: 128 }, (_, index) => `world${index}`) },
    { intervalMinutes: 14 }, { intervalMinutes: 43201 }, { intervalMinutes: 15.5 }, { storageId: 0 },
    { keepLast: -1 }, { keepLast: 1.2 }, { keepLast: 1001 },
    { passwordEnv: 'JM_WORLD_BACKUP_' }, { passwordEnv: 'JM_WORLD_BACKUP_lower' },
    { passwordEnv: '${JM_WORLD_BACKUP_SECRET}' }, { passwordEnv: `JM_WORLD_BACKUP_${'A'.repeat(240)}` },
  ])('拒绝违反目录、数量、时间或密码引用约束的输入 %#', (overrides) => {
    expect(validateWorldPolicy({ ...policy, ...overrides })).toBeTruthy()
  })

  it('允许边界、同前缀不同目录及空插件列表', () => {
    expect(validateWorldPolicy(policy)).toBeNull()
    expect(validateWorldPolicy({ ...policy, pluginDirs: [], keepLast: 0, intervalMinutes: 15 })).toBeNull()
    expect(validateWorldPolicy({ ...policy, keepLast: 1000, intervalMinutes: 43200,
      worldDirs: Array.from({ length: 127 }, (_, index) => `world${index}`),
    })).toBeNull()
  })

  it('启用、收紧或变更清理目标需确认，维持、放宽或关闭无需确认', () => {
    expect(needsRetentionConfirmation(null, policy)).toBe(true)
    expect(needsRetentionConfirmation({ ...policy, keepLast: 0 }, policy)).toBe(true)
    expect(needsRetentionConfirmation(policy, { ...policy, keepLast: 1 })).toBe(true)
    expect(needsRetentionConfirmation(policy, { ...policy, storageId: 6 })).toBe(true)
    for (const keepLast of [0, 7, 8]) {
      expect(needsRetentionConfirmation(policy, { ...policy, keepLast })).toBe(false)
    }
  })
})
