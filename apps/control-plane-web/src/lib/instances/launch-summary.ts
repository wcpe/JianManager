import type { InstanceInfo } from './instance-types'

/**
 * 状态栏也会出现在只读账号和共享屏幕上。只提取明确的 Java 内存选项和入口文件名，
 * 不展开任意启动命令、JVM 系统属性、环境变量或 Docker 仓库路径。
 */
export function launchSummary(inst: Pick<InstanceInfo, 'type'> & Partial<Pick<InstanceInfo, 'processType' | 'startCommand' | 'javaMajorVersion' | 'jdkId' | 'image'>>) {
  const java = inst.type === 'minecraft_java'
  const cmd = (inst.startCommand ?? '').split(/[\r\n;&|]/, 1)[0] ?? ''
  const option = (name: 'ms' | 'mx') => {
    let result: string | undefined
    for (const match of cmd.matchAll(/(?:^|\s)-Xm([sx])(\d{1,12}[gGmMkK]?)(?=\s|$)/g)) {
      if (name === 'm' + match[1]) result = match[2]?.toUpperCase()
    }
    return java ? result : undefined
  }
  const jar = java ? cmd.match(/(?:^|\s)-jar\s+(?:"([^"]+\.jar)"|'([^']+\.jar)'|([^\s"']+\.jar))(?=\s|$)/i) : undefined
  const filename = (jar?.[1] ?? jar?.[2] ?? jar?.[3])?.split(/[\\/]/).pop()
  const image = inst.processType === 'docker' ? inst.image?.split('/').pop()?.split('@')[0] : undefined
  return {
    minHeap: option('ms'),
    maxHeap: option('mx'),
    jar: filename && /^[\p{L}\p{N} .+_-]{1,128}$/u.test(filename) ? filename : undefined,
    image: image && /^[\w.:-]{1,100}$/.test(image) ? image : undefined,
    major: java && inst.javaMajorVersion && inst.javaMajorVersion > 0 ? inst.javaMajorVersion : undefined,
  }
}
