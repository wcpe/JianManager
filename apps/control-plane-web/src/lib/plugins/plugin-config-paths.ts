import type { DiscoveredConfig } from '@/lib/config-explorer/config-contracts'
import { isConfigPath } from '@/lib/config-explorer/config-path'
import { isValidName } from '@/lib/shared/paths'
import type { PluginInfo } from './plugin-contracts'

// 单个数字可能是插件名的一部分；仅接受带分隔符的多段版本号或显式 v 版本。
const VERSION_SUFFIX = /[-_](?:v\d+|v?\d+(?:\.\d+)+)(?:-(?:snapshot|alpha|beta|rc)(?:[.-]?\d+)?)?$/i
const JAR_SUFFIX = /\.jar(?:\.disabled)?$/i

/** 只返回发现清单里的原路径。制品、目录和目标文件三者都必须一一对应。 */
export function matchPluginConfigPaths(
  plugins: readonly Pick<PluginInfo, 'dir' | 'name'>[],
  files: readonly Pick<DiscoveredConfig, 'path'>[],
): ReadonlyMap<string, string> {
  const directories = new Map<string, string[]>()
  for (const { path } of files) {
    const parts = path.split('/')
    const directory = parts[1]
    if (parts[0] !== 'plugins' || !directory || parts.length < 3 || !parts.every(isValidName) || !isConfigPath(path)) continue
    const paths = directories.get(directory) ?? []
    paths.push(path)
    directories.set(directory, paths)
  }

  // 同名多版本、启用与禁用副本并存，或带版本和去版本目录同时存在时，不猜归属。
  const owners = new Map<string, string | null>()
  for (const { dir, name } of plugins) {
    if (dir !== 'plugins' || !JAR_SUFFIX.test(name)) continue
    const stem = name.replace(JAR_SUFFIX, '')
    const base = stem.replace(VERSION_SUFFIX, '')
    const matches = (stem === base ? [stem] : [stem, base]).filter((key) => directories.has(key))
    for (const key of matches) {
      owners.set(key, matches.length === 1 && !owners.has(key) ? name : null)
    }
  }

  const result = new Map<string, string>()
  for (const [directory, paths] of directories) {
    const owner = owners.get(directory)
    if (!owner) continue
    const candidates = paths.length === 1 ? paths : paths.filter((path) => /^plugins\/[^/]+\/config\.[^/.]+$/i.test(path))
    const [target] = candidates
    if (target && candidates.length === 1) result.set(owner, target)
  }
  return result
}
