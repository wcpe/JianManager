import assert from 'node:assert/strict'
import test from 'node:test'
import appConfig from '../apps/control-plane-web/tsconfig.app.json' with { type: 'json' }
import appPackage from '../apps/control-plane-web/package.json' with { type: 'json' }
import eslintConfig from '../packages/eslint-config/package.json' with { type: 'json' }

test('应用使用 TypeScript 7 兼容的路径别名', () => {
  assert.equal(Object.hasOwn(appConfig.compilerOptions, 'baseUrl'), false)
  assert.deepEqual(appConfig.compilerOptions.paths['@/*'], ['./src/*'])
})

test('TypeScript 7 编译与 typescript-eslint 的 TypeScript 6 API 相互隔离', () => {
  assert.equal(appPackage.devDependencies.typescript.split('.')[0], '~7')
  assert.equal(Object.hasOwn(appPackage.devDependencies, 'typescript-eslint'), false)
  assert.equal(eslintConfig.dependencies.typescript.split('.')[0], '~6')
  assert.equal(eslintConfig.dependencies['typescript-eslint'].split('.')[0], '^8')
})
