import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'

const repositoryRoot = path.resolve(import.meta.dirname, '..')
const appConfigPath = path.join(repositoryRoot, 'apps/control-plane-web/tsconfig.app.json')
const appPackagePath = path.join(repositoryRoot, 'apps/control-plane-web/package.json')
const eslintConfigPackagePath = path.join(repositoryRoot, 'packages/eslint-config/package.json')

test('control-plane-web keeps a TypeScript 7 compatible alias configuration', () => {
  const config = fs.readFileSync(appConfigPath, 'utf8')

  assert.doesNotMatch(config, /"baseUrl"\s*:/)
  assert.match(config, /"paths"\s*:/)
  assert.match(config, /"@\/\*"\s*:\s*\["\.\/src\/\*"\]/)
})

test('TypeScript 7 编译与 typescript-eslint 的 TypeScript 6 API 相互隔离', () => {
  const appPackage = JSON.parse(fs.readFileSync(appPackagePath, 'utf8'))
  const eslintConfigPackage = JSON.parse(fs.readFileSync(eslintConfigPackagePath, 'utf8'))

  assert.match(appPackage.devDependencies.typescript, /^~7\./)
  assert.equal(
    Object.hasOwn(appPackage.devDependencies, 'typescript-eslint'),
    false,
    '应用不应直接声明 typescript-eslint，避免把 TypeScript 7 传入共享 ESLint 配置的 TypeScript 6 解析链',
  )
  assert.match(eslintConfigPackage.dependencies.typescript, /^~6\./)
  assert.match(eslintConfigPackage.dependencies['typescript-eslint'], /^\^8\./)
})
