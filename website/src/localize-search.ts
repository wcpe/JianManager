// 搜索插件将快捷键提示写死在组件里，索引加载完会再次覆盖 placeholder。
let observer: MutationObserver | undefined

export function onRouteDidUpdate() {
  const input = document.querySelector<HTMLInputElement>('.navbar__search-input')
  observer?.disconnect()
  if (!input) return

  const translate = () => {
    const value = input.placeholder
    const label = value === 'Loading...' ? '正在加载索引…' : value.replace(/^Search /, '搜索文档 ')
    if (value !== label) input.placeholder = label
  }

  input.setAttribute('aria-label', '搜索文档')
  document.querySelector('.navbar__search .search-icon')?.setAttribute('aria-label', '展开搜索')
  translate()
  observer = new MutationObserver(translate)
  observer.observe(input, {attributeFilter: ['placeholder']})
}
