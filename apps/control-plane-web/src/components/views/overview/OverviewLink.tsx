import type { ReactNode } from 'react'

export interface OverviewLinkArgs {
  /** 目标地址（容器侧 `Link` 的 `to`）。 */
  href: string
  /** 链接类名（口径由视图给定，容器原样透传）。 */
  className: string
  /** 测试钩子（如 `overview-exception-item`）；缺省不落 `data-testid`。 */
  testId?: string
  children: ReactNode
}

/** 链接插槽的统一落点：有插槽走插槽，缺省渲染原生 `<a href>`。导出供 OverviewAttentionCard 等卡片复用。 */
export function OverviewLink({ href, className, testId, children, renderLink }: OverviewLinkArgs & { renderLink?: (args: OverviewLinkArgs) => ReactNode }) {
  if (renderLink) return <>{renderLink({ href, className, testId, children })}</>
  return (
    <a href={href} className={className} data-testid={testId}>
      {children}
    </a>
  )
}
