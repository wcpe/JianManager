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
assert.deepEqual(files.filter(file => file.endsWith('.html')).map(file => file.replaceAll('\\', '/')).sort(), ids.map(id => id + '.html'))
for (const id of ids) {
  const html = read('build/docs/' + id + '.html')
  assert.ok(html.includes('/edit/master/docs/' + id + '.md'), '编辑链接错误 ' + id)
  assert.ok(html.includes('https://' + domain + '/docs/' + id), '站点地址错误 ' + id)
}

const {searchDocs, options} = JSON.parse(read('build/search-doc.json'))
assert.deepEqual(options.languages, ['zh'])
const routes = new Set(searchDocs.map(doc => doc.url.split('#')[0]))
assert.deepEqual([...routes].sort(), ids.map(id => '/docs/' + id))
const rawIndex = read('build/lunr-index.json')
const versioned = readdirSync(new URL('../build/', import.meta.url)).filter(name => /^lunr-index-\d+\.json$/.test(name))
assert.equal(versioned.length, 1, '缺少浏览器使用的版本化搜索索引或残留了旧版本')
assert.ok(read('build/' + versioned[0]) === rawIndex, '浏览器索引与本地检查不一致')
const index = lunr.Index.load(JSON.parse(rawIndex))

// 与 docusaurus-lunr-search 的搜索框保持一致，先匹配原词，再匹配前缀。
lunr.tokenizer.separator = /[\s\-/]+/
function search(term) {
  const tokens = lunr.tokenizer(term)
  return index.query(query => {
    query.term(tokens, {boost: 10})
    query.term(tokens, {wildcard: lunr.Query.wildcard.TRAILING})
  }).map(hit => searchDocs[hit.ref].url)
}
const pages = [...read('../docs/wiki/pages.md').matchAll(/^\| \[([^\]]+)\]\(([^)]+)\) \| `\//gm)]
assert.ok(pages.length, '页面索引为空')
for (const [, title, target] of pages) {
  const route = '/docs/wiki/' + target.replace('.md#', '#')
  assert.ok(search(title).slice(0, 5).includes(route), '搜索前五项没有命中 ' + title + ' → ' + route)
}
const queries = [
  ['节点', 'QUICKSTART'], ['备份', 'OPERATIONS'], ['日志', 'LOGS'],
  ['安装', 'wiki/installation'], ['权限', 'wiki/access'], ['玩家', 'wiki/players'],
  ['配置', 'wiki/configuration'], ['发布', 'wiki/distribution'], ['终端', 'wiki/console'],
]
for (const [term, id] of queries) {
  assert.ok(search(term).some(url => url.split('#')[0] === '/docs/' + id),
    '中文检索未命中 ' + term + ' → ' + id)
}
console.log(`已核对 ${ids.length} 篇手册、${searchDocs.length} 条索引、${pages.length} 个页面全名和 ${queries.length} 组中文检索结果`)
