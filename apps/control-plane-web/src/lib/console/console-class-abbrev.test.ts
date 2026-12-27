import { describe, expect, it } from 'vitest'

import { abbreviateConsoleBody, shortenFqcn } from './console-class-abbrev'

describe('shortenFqcn 智能类名缩写', () => {
  it('长包路径只保留简单类名', () => {
    expect(shortenFqcn('top.wcpe.allincore.platform.bukkit.plugin.waypoint.BukkitWaypointTransport')).toBe(
      'BukkitWaypointTransport',
    )
  })

  it('简单类名过长时保留首尾做中段省略', () => {
    const short = shortenFqcn('com.example.deep.package.BukkitVeAnimationTimeNetworkingService')
    expect(short).toBe('BukkitVeAnimat…ingService')
    expect(short!.length).toBeLessThan('BukkitVeAnimationTimeNetworkingService'.length)
  })

  it('短类名、包路径与非法标识符保持原样', () => {
    expect(shortenFqcn('org.bukkit.Bukkit')).toBeNull()
    expect(shortenFqcn('some.very.long.lowercase.package.path')).toBeNull()
    expect(shortenFqcn('not a java class')).toBeNull()
  })
})

describe('abbreviateConsoleBody', () => {
  it('仅替换方括号内的长 FQCN，并记录显示区间与完整类名', () => {
    const raw =
      '[top.wcpe.allincore.platform.bukkit.plugin.waypoint.BukkitWaypointTransport] [Waypoint] 已下发传送点'
    const result = abbreviateConsoleBody(raw)
    expect(result).not.toBeNull()
    expect(result!.text).toBe('[BukkitWaypointTransport] [Waypoint] 已下发传送点')
    expect(result!.abbreviations).toEqual([
      {
        start: 0,
        end: '[BukkitWaypointTransport]'.length,
        full: 'top.wcpe.allincore.platform.bukkit.plugin.waypoint.BukkitWaypointTransport',
      },
    ])
  })

  it('多处缩写时显示位置依次准确，普通短标签不动', () => {
    const raw =
      '[Waypoint] [top.wcpe.allincore.platform.bukkit.plugin.waypoint.BukkitWaypointTransport] and [org.bukkit.Bukkit]'
    const result = abbreviateConsoleBody(raw)!
    expect(result.text).toBe('[Waypoint] [BukkitWaypointTransport] and [org.bukkit.Bukkit]')
    expect(result.abbreviations).toHaveLength(1)
    expect(result.text.slice(result.abbreviations[0]!.start, result.abbreviations[0]!.end)).toBe(
      '[BukkitWaypointTransport]',
    )
  })

  it('保留 ANSI 转义序列并保持后续着色状态', () => {
    const ESC = '\u001b'
    const raw = `${ESC}[32m[top.wcpe.allincore.platform.bukkit.plugin.waypoint.BukkitWaypointTransport]${ESC}[39m ok`
    const result = abbreviateConsoleBody(raw)!
    expect(result.text).toContain('[BukkitWaypointTransport]')
    expect(result.text).not.toContain('top.wcpe')
    expect(result.text).toContain(`${ESC}[39m`)
    expect(result.abbreviations[0]!.full).toBe(
      'top.wcpe.allincore.platform.bukkit.plugin.waypoint.BukkitWaypointTransport',
    )
  })

  it('无可缩写项返回 null（快路径与普通行一致）', () => {
    expect(abbreviateConsoleBody('plain log line')).toBeNull()
    expect(abbreviateConsoleBody('[Waypoint] regular output')).toBeNull()
    expect(abbreviateConsoleBody('[org.bukkit.Bukkit] short class')).toBeNull()
  })
})
