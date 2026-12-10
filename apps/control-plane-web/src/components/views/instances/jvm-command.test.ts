import { describe, expect, it } from 'vitest'
import { buildJvmCommand, canLosslesslyEdit, parseJvmCommand, splitMemSpec, joinMemSpec } from './jvm-command'

describe('parseJvmCommand', () => {
  it('解析典型 MC 命令', () => {
    const parts = parseJvmCommand('java -Xmx2G -jar paper.jar nogui')
    expect(parts).toEqual({
      javaBin: 'java',
      xms: '',
      xmx: '2G',
      gc: '',
      extraFlags: '',
      jarFile: 'paper.jar',
      programArgs: 'nogui',
    })
  })

  it('解析带 Xms/GC/额外标志/程序参数全要素命令', () => {
    const parts = parseJvmCommand('java -Xms512M -Xmx4G -XX:+UseG1GC -Dfile.encoding=UTF-8 -ea -jar server.jar nogui --port 25565')
    expect(parts).toEqual({
      javaBin: 'java',
      xms: '512M',
      xmx: '4G',
      gc: 'G1GC',
      extraFlags: '-Dfile.encoding=UTF-8 -ea',
      jarFile: 'server.jar',
      programArgs: 'nogui --port 25565',
    })
  })

  it('java 全路径可执行也识别', () => {
    expect(parseJvmCommand('/usr/lib/jvm/bin/java -Xmx2G -jar a.jar')?.javaBin).toBe('/usr/lib/jvm/bin/java')
  })

  it('非 java 命令返回 undefined（beacon 等原生二进制）', () => {
    expect(parseJvmCommand('./beacon-1.1.0-linux-amd64 --port 8080')).toBeUndefined()
  })

  it('缺 -jar 返回 undefined', () => {
    expect(parseJvmCommand('java -Xmx2G com.example.Main')).toBeUndefined()
  })

  it('-jar 后无文件返回 undefined', () => {
    expect(parseJvmCommand('java -Xmx2G -jar')).toBeUndefined()
  })
})

describe('buildJvmCommand 与无损往返', () => {
  it('典型生成命令无损往返', () => {
    for (const cmd of [
      'java -Xmx2G -jar paper.jar nogui',
      'java -Xmx4G -jar paper.jar nogui',
      'java -jar velocity.jar',
      'java -Xms512M -Xmx4G -XX:+UseG1GC -Dfile.encoding=UTF-8 -jar server.jar nogui --port 25565',
    ]) {
      expect(canLosslesslyEdit(cmd), cmd).toBe(true)
    }
  })

  it('多余空白归一化后仍视为可无损编辑', () => {
    expect(canLosslesslyEdit('java  -Xmx2G   -jar paper.jar nogui')).toBe(true)
  })

  it('字段缺省不产出多余空白', () => {
    expect(buildJvmCommand({ javaBin: 'java', xms: '', xmx: '', gc: '', extraFlags: '', jarFile: 'a.jar', programArgs: '' })).toBe('java -jar a.jar')
  })

  it('编辑内存后重建命令正确', () => {
    const parts = parseJvmCommand('java -Xmx2G -jar paper.jar nogui')
    expect(parts).toBeDefined()
    const rebuilt = buildJvmCommand({ ...parts!, xms: '1G', xmx: '4G' })
    expect(rebuilt).toBe('java -Xms1G -Xmx4G -jar paper.jar nogui')
  })

  it('未知形态不可无损编辑（无 -jar）', () => {
    expect(canLosslesslyEdit('java -Xmx2G -cp libs/* com.Main')).toBe(false)
  })
})

describe('splitMemSpec/joinMemSpec', () => {
  it('拆分带单位值', () => {
    expect(splitMemSpec('2G')).toEqual({ amount: '2', unit: 'G' })
    expect(splitMemSpec('512M')).toEqual({ amount: '512', unit: 'M' })
    expect(splitMemSpec('1024k')).toEqual({ amount: '1024', unit: 'K' })
  })

  it('无单位与非法值', () => {
    expect(splitMemSpec('2048')).toEqual({ amount: '2048', unit: '' })
    expect(splitMemSpec('abc').amount).toBe('abc')
  })

  it('合成与空值', () => {
    expect(joinMemSpec('2', 'G')).toBe('2G')
    expect(joinMemSpec('', 'G')).toBe('')
  })
})
