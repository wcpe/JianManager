import {readFileSync, readdirSync, writeFileSync} from 'node:fs'
import lunr from 'lunr'
import stemmerSupport from 'lunr-languages/lunr.stemmer.support.js'
import chinese from 'lunr-languages/lunr.zh.js'

stemmerSupport(lunr)
chinese(lunr)
const build = new URL('../build/', import.meta.url)
const {searchDocs} = JSON.parse(readFileSync(new URL('search-doc.json', build), 'utf8'))

// 搜索框按空格等分隔查询，而中文索引会把“配置交付”拆成“配置”和“交付”。
// 沿用插件生成的文档、锚点与字段权重，额外索引标题中的完整词组，保留高亮位置。
const index = lunr(function () {
  this.use(lunr.zh)
  this.ref('id')
  this.field('title', {boost: 200})
  this.field('content', {boost: 2})
  this.field('keywords', {boost: 100})
  this.metadataWhitelist = ['position']
  this.tokenizer = (value, metadata) => {
    const tokens = lunr.zh.tokenizer(value)
    if (!value || !metadata.fields.includes('title')) return tokens
    for (const match of value.matchAll(/[\p{L}\p{N}]+/gu)) {
      const term = match[0].toLowerCase()
      if (tokens.some(token => token.toString() === term)) continue
      const position = [match.index, term.length]
      tokens.push(new lunr.Token(term, {position, index: tokens.length}))
    }
    return tokens
  }
  searchDocs.forEach((doc, id) => this.add({...doc, id}))
})

// 插件的浏览器端读取带时间戳的版本，本地检查也需要同一份索引。
const data = JSON.stringify(index)
for (const name of readdirSync(build).filter(name => /^lunr-index(?:-\d+)?\.json$/.test(name))) {
  writeFileSync(new URL(name, build), data)
}
