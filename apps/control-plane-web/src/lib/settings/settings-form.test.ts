import { describe, it, expect } from 'vitest'
import {
  diffSettings,
  hasUnsavedChanges,
  keyCategory,
  validateSettingDraft,
  hasInvalidDraft,
  MAX_CREDENTIAL_TTL_MS,
  MAX_DIRECT_PROBE_TIMEOUT_MS,
  type DraftDiffItem,
} from './settings-form'

const items: DraftDiffItem[] = [
  { key: 'log.level', value: 'info' },
  { key: 'backup.retention_days', value: '7' },
]

describe('diffSettings', () => {
  it('returns no changes for an empty draft', () => {
    expect(diffSettings(items, {})).toEqual({})
  })

  it('ignores a draft value equal to the current value', () => {
    expect(diffSettings(items, { 'log.level': 'info' })).toEqual({})
  })

  it('keeps only draft values that differ from current', () => {
    expect(diffSettings(items, { 'log.level': 'warn', 'backup.retention_days': '7' })).toEqual({
      'log.level': 'warn',
    })
  })

  it('ignores draft keys not present in the editable item set', () => {
    expect(diffSettings(items, { 'unknown.key': 'x' })).toEqual({})
  })

  it('ignores undefined draft entries', () => {
    expect(diffSettings(items, { 'log.level': undefined as unknown as string })).toEqual({})
  })
})

describe('hasUnsavedChanges', () => {
  it('is false when nothing differs', () => {
    expect(hasUnsavedChanges(items, {})).toBe(false)
    expect(hasUnsavedChanges(items, { 'log.level': 'info' })).toBe(false)
  })

  it('is true when at least one value differs', () => {
    expect(hasUnsavedChanges(items, { 'log.level': 'debug' })).toBe(true)
  })
})

describe('validateSettingDraft（与后端 validateSettingValue 规则一致）', () => {
  const cases: Array<[key: string, value: string, ok: boolean]> = [
    // graceful_stop.timeout：正 Go duration（支持 1h30m 多段组合）
    ['graceful_stop.timeout', '30s', true],
    ['graceful_stop.timeout', '1h30m', true],
    ['graceful_stop.timeout', '0.5s', true],
    ['graceful_stop.timeout', 'abc', false],
    ['graceful_stop.timeout', '30', false],
    ['graceful_stop.timeout', '0s', false],
    ['graceful_stop.timeout', '-5s', false],
    // direct_probe.*（MC 直探超时）：同 Go duration 规则，另限上界（= directprobe.MaxTimeout，10s）
    ['direct_probe.slp_timeout', '3s', true],
    ['direct_probe.slp_timeout', '1500ms', true],
    ['direct_probe.slp_timeout', '10s', true],
    ['direct_probe.query_timeout', '2s', true],
    ['direct_probe.query_timeout', '10s', true],
    ['direct_probe.query_timeout', 'abc', false],
    ['direct_probe.query_timeout', '0s', false],
    ['direct_probe.query_timeout', '11s', false],
    ['direct_probe.query_timeout', '10001ms', false],
    ['direct_probe.query_timeout', '1m', false],
    // backup.retention_days：非负整数
    ['backup.retention_days', '0', true],
    ['backup.retention_days', '30', true],
    ['backup.retention_days', 'abc', false],
    ['backup.retention_days', '-1', false],
    ['backup.retention_days', '1.5', false],
    // 镜像源：非空
    ['jdk.mirror.temurin', 'https://mirror.example.com', true],
    ['jdk.mirror.temurin', '', false],
    // proxy.url：空=清除覆盖合法；非空须为受支持 scheme 的合法 URL
    ['proxy.url', '', true],
    ['proxy.url', 'http://127.0.0.1:7890', true],
    ['proxy.url', 'socks5://127.0.0.1:1080', true],
    ['proxy.url', 'not-a-url', false],
    ['proxy.url', 'ftp://x', false],
    // 未纳管键不校验
    ['some.other.key', 'anything', true],
  ]
  for (const [key, value, ok] of cases) {
    it(`${key}=${JSON.stringify(value)} → ${ok ? '合法' : '非法'}`, () => {
      const err = validateSettingDraft(key, value)
      if (ok) expect(err).toBeUndefined()
      else expect(err).toBeTruthy()
    })
  }
})

describe('hasInvalidDraft', () => {
  it('草稿非法即 true', () => {
    expect(hasInvalidDraft(items, { 'backup.retention_days': 'abc' })).toBe(true)
  })
  it('草稿缺省回落当前值（合法）为 false', () => {
    expect(hasInvalidDraft(items, {})).toBe(false)
  })
})

describe('MAX_DIRECT_PROBE_TIMEOUT_MS（与后端 directprobe.MaxTimeout 同值，10s）', () => {
  it('上界为 10s，且边界恰好可接受、多 1ms 即拒绝', () => {
    // 由「单拍采集预算 < 30s 心跳节拍」反推：余量 1s + 探针 5s + slp + query ≤ 30s − 4s。
    expect(MAX_DIRECT_PROBE_TIMEOUT_MS).toBe(10_000)
    expect(validateSettingDraft('direct_probe.slp_timeout', '10s')).toBeUndefined()
    expect(validateSettingDraft('direct_probe.slp_timeout', '10000ms')).toBeUndefined()
    expect(validateSettingDraft('direct_probe.slp_timeout', '10001ms')).toBe(
      'settings.invalidDirectProbeTimeout',
    )
    expect(validateSettingDraft('direct_probe.query_timeout', '10.001s')).toBe(
      'settings.invalidDirectProbeTimeout',
    )
  })
})

describe('MAX_CREDENTIAL_TTL_MS（凭证与审批有效期上界 365 天，与后端 validateSettingValue 同界）', () => {
  it('上界为 365 天，且边界恰好可接受、多 1ms 即拒绝', () => {
    expect(MAX_CREDENTIAL_TTL_MS).toBe(365 * 24 * 3_600_000)
    expect(validateSettingDraft('jwt.access_ttl', '15m')).toBeUndefined()
    expect(validateSettingDraft('jwt.refresh_ttl', '168h')).toBeUndefined()
    expect(validateSettingDraft('oauth.auth_code_ttl', '60s')).toBeUndefined()
    expect(validateSettingDraft('oauth.access_token_ttl', '1h')).toBeUndefined()
    expect(validateSettingDraft('oauth.refresh_token_ttl', '720h')).toBeUndefined()
    expect(validateSettingDraft('approval.ticket_ttl', '24h')).toBeUndefined()
    // 365 天恰好可接受；多 1ms 拒
    expect(validateSettingDraft('jwt.refresh_ttl', '8760h')).toBeUndefined()
    expect(validateSettingDraft('jwt.refresh_ttl', '31536000001ms')).toBe(
      'settings.invalidCredentialTtl',
    )
    expect(validateSettingDraft('oauth.refresh_token_ttl', '8761h')).toBe(
      'settings.invalidCredentialTtl',
    )
    // 非法值：非 duration / 非正 / 缺单位
    expect(validateSettingDraft('jwt.access_ttl', 'abc')).toBe('settings.invalidDuration')
    expect(validateSettingDraft('jwt.access_ttl', '0s')).toBe('settings.invalidDuration')
    expect(validateSettingDraft('jwt.access_ttl', '30')).toBe('settings.invalidDuration')
    expect(validateSettingDraft('approval.ticket_ttl', '-5m')).toBe('settings.invalidDuration')
  })
})

describe('keyCategory（github.token 归网络类，与出站代理同面板）', () => {
  it('github.token 落 network，其余前缀规则不变', () => {
    expect(keyCategory('github.token')).toBe('network')
    expect(keyCategory('proxy.url')).toBe('network')
    expect(keyCategory('log.level')).toBe('logging')
    expect(keyCategory('invite.smtp.password')).toBe('email')
    expect(keyCategory('jwt.secret')).toBe('security')
  })
})

describe('API 返回的可编辑项与只读项分类', () => {
  it('新键族无需同步前端白名单即可展示和提交', () => {
    expect(keyCategory('future.interval', 'editable')).toBe('policy')
    expect(keyCategory('future.interval', 'readOnly')).toBe('security')
    expect(keyCategory('jdk.future', 'readOnly')).toBe('security')
    expect(keyCategory('jdk.future', 'editable')).toBe('runtime')
  })

  it('新增键族各自归入预期分类', () => {
    expect(keyCategory('health.scan_interval')).toBe('policy')
    expect(keyCategory('quota.enforce_mode')).toBe('policy')
    expect(keyCategory('crash.stat_retention_days')).toBe('policy')
    expect(keyCategory('instance_reverse_reconcile.grace_period')).toBe('policy')
    expect(keyCategory('bot_reclaim.auto_reclaim')).toBe('policy')
    expect(keyCategory('snapshot.retention_days')).toBe('backup')
    expect(keyCategory('jdk.mirror.temurin')).toBe('runtime')
    // 凭证与审批有效期（可编辑）归运行策略，不落进只读的 security
    expect(keyCategory('oauth.auth_code_ttl')).toBe('policy')
    expect(keyCategory('oauth.access_token_ttl')).toBe('policy')
    expect(keyCategory('oauth.refresh_token_ttl')).toBe('policy')
    expect(keyCategory('approval.ticket_ttl')).toBe('policy')
    expect(keyCategory('jwt.access_ttl')).toBe('policy')
    expect(keyCategory('jwt.refresh_ttl')).toBe('policy')
    // 只读键仍须归 security，否则会把不可编辑项渲染成输入框
    expect(keyCategory('server.host')).toBe('security')
    expect(keyCategory('server.dev_mode')).toBe('security')
  })
})
