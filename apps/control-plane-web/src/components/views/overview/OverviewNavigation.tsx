import { useEffect, useRef, useState } from 'react'
import { ArrowUp, Activity, BellDot, ChartNoAxesCombined, Users } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'

const sections = [
  { id: 'attention', icon: BellDot },
  { id: 'health', icon: Activity },
  { id: 'players', icon: Users },
  { id: 'trends', icon: ChartNoAxesCombined },
] as const

/** 只定位可见分区，翻阅长健康墙时也可以跳过它直接看趋势。 */
export function OverviewNavigation({ attention, health }: { attention: boolean; health: boolean }) {
  const { t } = useTranslation()
  const nav = useRef<HTMLElement>(null)
  // 过滤节点或打开快照会改变可滚动距离。点选的分区仍可见时保留高亮。
  const destination = useRef<string | undefined>(undefined)
  const [active, setActive] = useState('')
  const items = sections.filter(({ id }) => (attention || id !== 'attention') && (health || id !== 'health'))

  useEffect(() => {
    const el = nav.current
    const root = el?.closest<HTMLElement>('[data-workspace-scroll]')
    if (!root || !el) return
    const blocks = Array.from(root.querySelectorAll<HTMLElement>('[data-home-section]'))
    let frame = 0
    const sync = () => {
      frame = 0
      const top = el.getBoundingClientRect().bottom + 24
      const atEnd = root.scrollTop > 0 && root.scrollTop + root.clientHeight >= root.scrollHeight - 2
      const chosen = blocks.find(item => item.dataset.homeSection === destination.current)
      const rect = chosen?.getBoundingClientRect()
      const visible = rect && rect.bottom > el.getBoundingClientRect().bottom && rect.top < root.getBoundingClientRect().bottom
      const block = visible ? chosen : atEnd ? blocks.at(-1) : blocks.filter(item => item.getBoundingClientRect().top <= top).at(-1)
      setActive(block?.dataset.homeSection ?? '')
    }
    const queue = () => { if (!frame) frame = requestAnimationFrame(sync) }
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(queue)
    blocks.forEach(block => observer?.observe(block))
    const manual = () => { destination.current = undefined }
    const key = (event: KeyboardEvent) => {
      if (['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' '].includes(event.key)) manual()
    }
    const pointer = (event: PointerEvent) => { if (event.target === root) manual() }
    root.addEventListener('keydown', key)
    root.addEventListener('pointerdown', pointer)
    root.addEventListener('wheel', manual, { passive: true })
    root.addEventListener('touchmove', manual, { passive: true })
    root.addEventListener('scroll', queue, { passive: true })
    queue()
    return () => {
      if (frame) cancelAnimationFrame(frame)
      observer?.disconnect()
      root.removeEventListener('scroll', queue)
      root.removeEventListener('keydown', key)
      root.removeEventListener('pointerdown', pointer)
      root.removeEventListener('wheel', manual)
      root.removeEventListener('touchmove', manual)
    }
  }, [attention, health])

  function jump(id?: string) {
    const el = nav.current
    const root = el?.closest<HTMLElement>('[data-workspace-scroll]')
    if (!el || !root) return
    const block = id ? root.querySelector<HTMLElement>('[data-home-section="' + id + '"]') : null
    const motion = !window.matchMedia?.('(prefers-reduced-motion: reduce)').matches && !el.closest('[data-motion="reduced"],[data-motion="off"]')
    const top = block ? root.scrollTop + block.getBoundingClientRect().top - root.getBoundingClientRect().top - el.offsetHeight - 18 : 0
    destination.current = id
    if (id) setActive(id)
    root.scrollTo({ top, behavior: motion ? 'smooth' : 'instant' })
  }

  return (
    <nav ref={nav} className="jm-home-nav" aria-label={t('operations.sections')}>
      {items.map(({ id, icon: Icon }) => (
        <button type="button" key={id} data-jump={id} aria-current={active === id ? 'location' : undefined} onClick={() => jump(id)}>
          <Icon aria-hidden className="size-4" />
          {t('operations.' + id)}
        </button>
      ))}
      <Button variant="ghost" size="icon" className="ml-auto size-9" aria-label={t('operations.goTop')} title={t('operations.goTop')} onClick={() => jump()}>
        <ArrowUp className="size-4" />
      </Button>
    </nav>
  )
}
