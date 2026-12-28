import {statSync} from 'node:fs'
import {join} from 'node:path'

type Node = {type: string; url?: string; children?: Node[]}

// 仅把已知的仓库参考资料转到 GitHub。手册之间的相对链接仍由 Docusaurus 检查。
const reference = /^(?:\.\.\/README\.md|(?:adr|specs)\/.*|(?:API|ARCHITECTURE|PRD|CONVENTIONS)\.md)$/

export default function repositoryLinks() {
  function visit(node: Node) {
    if ((node.type === 'link' || node.type === 'definition') && node.url) {
      const [file, anchor] = node.url.split('#', 2)
      if (reference.test(file)) {
        const target = file === '../README.md' ? 'README.md' : 'docs/' + file
        const dir = statSync(join(__dirname, '../../..', target)).isDirectory()
        node.url = 'https://github.com/wcpe/JianManager/' + (dir ? 'tree' : 'blob') +
          '/master/' + target + (anchor ? '#' + anchor : '')
      }
    }
    node.children?.forEach(visit)
  }
  return visit
}
