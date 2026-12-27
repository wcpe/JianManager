export interface LaunchSpec {
  memoryMb?: number
  jvmArgs?: string[]
  coreJar?: string
  javaArgFiles?: string[]
  extraArgs?: string[]
  omitNogui?: boolean
  [key: string]: unknown
}

export interface LaunchSpecValidation {
  valid: boolean
  error?: string
  spec?: LaunchSpec
}

/** 校验结构化启动规格，并返回可用于预览的对象。空值表示未启用结构化启动。 */
export function validateLaunchSpec(raw: string): LaunchSpecValidation {
  const trimmed = raw.trim()
  if (!trimmed) return { valid: true }
  try {
    const parsed: unknown = JSON.parse(trimmed)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return { valid: false, error: 'configSurface.startupLaunchSpecObjectError' }
    }
    const spec = { ...parsed } as LaunchSpec
    if (spec.memoryMb !== undefined && (!Number.isInteger(spec.memoryMb) || spec.memoryMb < 0)) {
      return { valid: false, error: 'configSurface.startupLaunchSpecMemoryError' }
    }
    for (const key of ['jvmArgs', 'javaArgFiles', 'extraArgs'] as const) {
      const value = spec[key]
      if (value == null) {
        spec[key] = []
      } else if (!Array.isArray(value) || value.some((item) => typeof item !== 'string')) {
        return { valid: false, error: 'configSurface.startupLaunchSpecArrayError' }
      }
    }
    if (spec.coreJar !== undefined && typeof spec.coreJar !== 'string') {
      return { valid: false, error: 'configSurface.startupLaunchSpecCoreJarError' }
    }
    if (spec.omitNogui !== undefined && typeof spec.omitNogui !== 'boolean') {
      return { valid: false, error: 'configSurface.startupLaunchSpecNoguiError' }
    }
    if (!spec.coreJar?.trim()) {
      return { valid: false, error: 'configSurface.startupLaunchSpecCoreJarRequired' }
    }
    return { valid: true, spec }
  } catch {
    return { valid: false, error: 'configSurface.startupLaunchSpecJsonError' }
  }
}

function quoteIfSpace(value: string): string {
  return /[\t ]/.test(value) ? `"${value}"` : value
}

/** 按后端 LaunchSpec 派生命令，供用户在保存前核对最终启动效果。 */
export function deriveLaunchCommand(spec?: LaunchSpec): string {
  if (!spec) return ''
  const parts = ['java']
  if (spec.memoryMb && spec.memoryMb > 0) parts.push(`-Xms${spec.memoryMb}M`, `-Xmx${spec.memoryMb}M`)
  for (const arg of spec.jvmArgs ?? []) if (arg.trim()) parts.push(arg.trim())
  if ((spec.javaArgFiles?.length ?? 0) > 0) {
    for (const file of spec.javaArgFiles ?? []) if (file.trim()) parts.push(`@${quoteIfSpace(file.trim())}`)
  } else {
    parts.push('-jar', quoteIfSpace(spec.coreJar!.trim()))
  }
  if (!spec.omitNogui) parts.push('nogui')
  for (const arg of spec.extraArgs ?? []) if (arg.trim()) parts.push(arg.trim())
  return parts.join(' ')
}
