import { Braces, Box, Cpu, Grid2X2, Radar, SlidersHorizontal, Terminal } from 'lucide-react'

/** 设置页分区键：左侧导航与右侧单区渲染共用同一套键。 */
export type InstanceSettingsSectionKey =
  | 'overview'
  | 'launch'
  | 'env'
  | 'config'
  | 'quota'
  | 'version'
  | 'probe'

/** 设置页分区顺序（写入 URL 与导航展示同源）。 */
export const INSTANCE_SETTINGS_SECTIONS: InstanceSettingsSectionKey[] = [
  'overview',
  'launch',
  'env',
  'config',
  'quota',
  'version',
  'probe',
]

export const SECTION_LABEL_KEY: Record<InstanceSettingsSectionKey, string> = {
  overview: 'serverConsole.settingsNav.overview',
  launch: 'serverConsole.settingsNav.launch',
  env: 'serverConsole.settingsNav.env',
  config: 'serverConsole.settingsNav.config',
  quota: 'serverConsole.settingsNav.quota',
  version: 'serverConsole.settingsNav.version',
  probe: 'serverConsole.settingsNav.probe',
}

export const SECTION_HINT_KEY: Record<InstanceSettingsSectionKey, string> = {
  overview: 'serverConsole.settingsNavHint.overview',
  launch: 'serverConsole.settingsNavHint.launch',
  env: 'serverConsole.settingsNavHint.env',
  config: 'serverConsole.settingsNavHint.config',
  quota: 'serverConsole.settingsNavHint.quota',
  version: 'serverConsole.settingsNavHint.version',
  probe: 'serverConsole.settingsNavHint.probe',
}

export const NAV_GROUPS: { labelKey: string; sections: InstanceSettingsSectionKey[] }[] = [
  { labelKey: 'serverConsole.settingsGroupGeneral', sections: ['overview'] },
  { labelKey: 'serverConsole.settingsGroupRuntime', sections: ['launch', 'env'] },
  { labelKey: 'serverConsole.settingsGroupResources', sections: ['config', 'quota', 'version'] },
  { labelKey: 'serverConsole.settingsGroupExtension', sections: ['probe'] },
]

export const SECTION_ICON: Record<InstanceSettingsSectionKey, typeof Grid2X2> = {
  overview: Grid2X2,
  launch: Terminal,
  env: Braces,
  config: SlidersHorizontal,
  quota: Cpu,
  version: Box,
  probe: Radar,
}

/** 设置分区的入口、导航和请求使用同一适用范围。 */
export function settingsSectionVisible(section: InstanceSettingsSectionKey, instanceType?: string): boolean {
  return section !== 'probe' || instanceType === 'minecraft_java'
}

/** 未知或当前实例不支持的分区回退概览。 */
export function readInstanceSettingsSection(value: unknown, instanceType?: string): InstanceSettingsSectionKey {
  const section = INSTANCE_SETTINGS_SECTIONS.find((key) => key === value)
  return section && settingsSectionVisible(section, instanceType) ? section : 'overview'
}
