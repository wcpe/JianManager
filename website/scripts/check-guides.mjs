import assert from 'node:assert/strict'
import {readFileSync, readdirSync} from 'node:fs'
import ts from 'typescript'

const read = path => readFileSync(new URL('../../' + path, import.meta.url), 'utf8')
const guides = JSON.parse(read('website/guides.json')).flatMap(group => group.items)
const wiki = readdirSync(new URL('../../docs/wiki/', import.meta.url))
assert.equal(new Set(guides).size, guides.length, '导航清单有重复页面')
assert.deepEqual(wiki.sort(), guides.filter(id => id.startsWith('wiki/')).map(id => id.slice(5) + '.md').sort(),
  'docs/wiki/ 与 guides.json 不一致')

// 只读取路由声明，不导入或执行管理台代码。工作台与导播台在 <Routes> 之前分流。
const routes = new Set()
function inspect(path, visit) {
  const source = ts.createSourceFile(path, read('apps/control-plane-web/src/' + path), ts.ScriptTarget.Latest, true)
  function walk(node) {
    visit(node)
    ts.forEachChild(node, walk)
  }
  walk(source)
}
for (const path of ['App.tsx', 'components/console/Workspace.tsx']) {
  inspect(path, node => {
    if (ts.isIfStatement(node)) {
      const match = node.expression.getText().match(/^location\.pathname === ['"](\/[^'"]+)['"]/)
      if (match) routes.add(match[1])
    }
    if (!(ts.isJsxSelfClosingElement(node) || ts.isJsxOpeningElement(node)) || node.tagName.getText() !== 'Route') return
    for (const attr of node.attributes.properties) {
      if (!ts.isJsxAttribute(attr)) continue
      if (attr.name.getText() === 'index') routes.add('/')
      if (attr.name.getText() !== 'path') continue
      assert.ok(attr.initializer && ts.isStringLiteral(attr.initializer), '请同步更新管理台路由检查 ' + path)
      const value = attr.initializer.text
      if (value !== '*' && value !== '/*') routes.add('/' + value.replace(/^\//, ''))
    }
  })
}

// 每个入口都应链接到具体的操作章节。Docusaurus 在构建时进一步验证文件和锚点。
const rows = read('docs/wiki/pages.md').split(/\r?\n/).filter(line => line.startsWith('| '))
const documented = []
let pageCount = 0
for (const row of rows) {
  const route = row.match(/`(\/[^`]*)`/)
  if (!route) continue
  assert.match(row, /\[[^\]]+\]\([a-z0-9-]+\.md#[^)]+\)/, '缺少手册章节链接 ' + route[1])
  if (row.startsWith('| [')) {
    assert.match(row, /^\| \[([^\]]+)\]\(([^)]+)\) \| `\//, '页面索引格式错误 ' + route[1])
    pageCount++
  }
  documented.push(route[1])
}
assert.deepEqual(documented.sort(), [...routes].sort(), '请同步管理台页面索引（含兼容跳转）')

const tabs = []
inspect('lib/instances/instance-console-tabs.ts', node => {
  if (!ts.isVariableDeclaration(node) || node.name.getText() !== 'TAB_KEYS') return
  assert.ok(node.initializer && ts.isArrayLiteralExpression(node.initializer))
  for (const item of node.initializer.elements) {
    assert.ok(ts.isStringLiteral(item))
    tabs.push(item.text)
  }
})
assert.ok(tabs.length, '没有读取到实例控制台页签')
const table = read('docs/wiki/console.md').split(/\r?\n/).filter(line => line.startsWith('| '))
for (const key of tabs) {
  assert.ok(table.some(row => row.split('|')[1].includes('`' + key + '`')), '缺少控制台页签说明 ' + key)
}
console.log('已核对 ' + pageCount + ' 个页面、' + (routes.size - pageCount) + ' 条旧路径和 ' + tabs.length + ' 个控制台页签')
