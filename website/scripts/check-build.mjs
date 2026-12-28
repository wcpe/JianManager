import assert from 'node:assert/strict'
import {readFileSync, readdirSync} from 'node:fs'
import lunr from 'lunr'

const read = path => readFileSync(new URL('../' + path, import.meta.url), 'utf8')
const groups = JSON.parse(read('guides.json'))
const ids = groups.flatMap(group => group.items).sort()
const domain = read('static/CNAME').trim()
assert.equal(read('build/CNAME').trim(), domain)
assert.match(read('build/jianmanager-mark.svg'), /<svg/)
assert.ok(read('build/index.html').includes('https://' + domain + '/'))

// 确保站点和索引都只包含登记的手册，防止通配符意外收录规格或历史决策。
const files = readdirSync(new URL('../build/docs/', import.meta.url), {recursive: true})
assert.deepEqual(files.filter(file => file.endsWith('.html')).sort(), ids.map(id => id + '.html'))
for (const id of ids) {
  const html = read('build/docs/' + id + '.html')
  assert.ok(html.includes('/edit/master/docs/' + id + '.md'), '编辑链接错误 ' + id)
  assert.ok(html.includes('https://' + domain + '/docs/' + id), '站点地址错误 ' + id)
}

const {searchDocs, options} = JSON.parse(read('build/search-doc.json'))
assert.deepEqual(options.languages, ['zh'])
const routes = new Set(searchDocs.map(doc => doc.url.split('#')[0]))
assert.deepEqual([...routes].sort(), ids.map(id => '/docs/' + id))
const index = lunr.Index.load(JSON.parse(read('build/lunr-index.json')))
for (const [term, id] of [['节点', 'QUICKSTART'], ['备份', 'OPERATIONS'], ['日志', 'LOGS']]) {
  const hits = index.search(term)
  assert.ok(hits.some(hit => searchDocs[hit.ref].url.split('#')[0] === '/docs/' + id),
    '中文检索未命中 ' + term + ' → ' + id)
}
console.log(`已核对 ${ids.length} 篇手册、${searchDocs.length} 条索引和中文检索结果`)
