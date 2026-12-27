import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'

const repositoryRoot = path.resolve(import.meta.dirname, '..')

function readOverridesFromWorkspace(workspace) {
  const lines = workspace.split(/\r?\n/)
  const start = lines.indexOf('overrides:')
  assert.notEqual(start, -1, 'pnpm-workspace.yaml 必须包含 overrides 区块')

  return Object.fromEntries(
    lines
      .slice(start + 1)
      .filter((line) => line.startsWith('  ') && line.trim())
      .map((line) => {
        const match = line.match(/^  (.+): (.+)$/)
        assert.ok(match, `无法解析工作区 override 行: ${line}`)
        const key = match[1].replace(/^'(.*)'$/, '$1')
        const value = match[2].replace(/^'(.*)'$/, '$1')
        return [key, value]
      }),
  )
}

function readOverridesFromLockfile(lockfile) {
  const block = lockfile.match(/\noverrides:\r?\n([\s\S]*?)\r?\n\r?\nimporters:/)?.[1]
  assert.ok(block, 'pnpm-lock.yaml 必须包含 overrides 区块')

  return Object.fromEntries(
    block
      .split(/\r?\n/)
      .filter(Boolean)
      .map((line) => {
        const match = line.match(/^  (.+): (.+)$/)
        assert.ok(match, `无法解析锁文件 override 行: ${line}`)
        const key = match[1].replace(/^'(.*)'$/, '$1')
        const value = match[2].replace(/^'(.*)'$/, '$1')
        return [key, value]
      }),
  )
}

test('pnpm-lock.yaml 的 overrides 与 pnpm-workspace.yaml 保持一致', () => {
  const packageJson = JSON.parse(fs.readFileSync(path.join(repositoryRoot, 'package.json'), 'utf8'))
  const workspace = fs.readFileSync(path.join(repositoryRoot, 'pnpm-workspace.yaml'), 'utf8')
  const lockfile = fs.readFileSync(path.join(repositoryRoot, 'pnpm-lock.yaml'), 'utf8')

  assert.equal(packageJson.pnpm, undefined)
  assert.deepEqual(readOverridesFromLockfile(lockfile), readOverridesFromWorkspace(workspace))
})
