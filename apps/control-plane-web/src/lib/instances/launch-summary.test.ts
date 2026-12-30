import { describe, expect, it } from 'vitest'
import { launchSummary } from './launch-summary'

const mc = { type: 'minecraft_java', processType: 'daemon', javaMajorVersion: 21 }
describe('实例启动摘要', () => {
  it('支持带引号的文件名、以最后一项为准的堆参数，其他命令内容不进入结果', () => {
    const result = launchSummary({ ...mc, startCommand: 'java -Xms256m -Xmx2G -Xmx3g -Dexample=private -jar "local/test server.jar" --option value' })
    expect(result).toEqual({ jar: 'test server.jar', major: 21, maxHeap: '3G', minHeap: '256M' })
  })
  it('不输出普通命令和镜像仓库地址', () => {
    const result = launchSummary({ ...mc, type: 'generic', startCommand: 'run -jar ignored.jar -Xmx4G', processType: 'docker', image: 'example.com/ops/app:current' })
    expect(result).toEqual({ image: 'app:current' })
  })
  it('不把后续 shell 命令或插值当成文件参数', () => {
    expect(launchSummary({ ...mc, startCommand: 'java -jar ${example}.jar && java -Xmx2g' }).jar).toBeUndefined()
    expect(launchSummary({ ...mc, startCommand: 'java @args; java -Xmx2G' }).maxHeap).toBeUndefined()
  })
})
