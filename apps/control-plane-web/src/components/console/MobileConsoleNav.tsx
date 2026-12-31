import { NavLink, useLocation } from 'react-router'
import { MobileConsoleNav as MobileConsoleNavView } from '@/components/views/console/MobileConsoleNav'
import { useNodes } from '@/api/nodes'
import { usePhoneScreen } from '@/lib/hooks/use-narrow-workspace'
import { usePermissionsStore } from '@/stores/permissions'
import { useConsoleStore } from '@/stores/console'
import { useWorkspaceNavigation } from '@/components/console/use-workspace-navigation'
import { WorkspaceSidebarResources } from './WorkspaceSidebar'

/** 
 * 手机端底部导航的应用接线层。
 *
 * 视图本体是受控视图（见 components/views）；本层注入按权限/角色裁剪的**工作区**列表
 * （阶段 6：底部格子一格一个工作区，与顶栏 / 侧栏同一份真源）、当前路径与路由链接，
 * 保留同路径的默认导出与零 props，调用点无需改动。
 */
export default function MobileConsoleNav() {
  const { workspaces, goToWorkspace } = useWorkspaceNavigation()
  const phone = usePhoneScreen()
  const canReadInstances = usePermissionsStore((s) => s.hasPerm('instance.read'))
  const { pathname } = useLocation()
  const mobileNavRequest = useConsoleStore((s) => s.mobileNavRequest)

  return (
    <MobileConsoleNavView
      workspaces={workspaces}
      pathname={pathname}
      openRequest={mobileNavRequest}
      onWorkspaceChange={goToWorkspace}
      renderResourcePanel={phone && canReadInstances ? (close) => <MobileServers onOpened={close} /> : undefined}
      renderLink={({ to, end, className, ariaCurrent, ariaLabel, title, onClick, children }) => (
        <NavLink
          to={to}
          end={end}
          className={typeof className === 'function' ? ({ isActive }) => className(isActive) : className}
          aria-current={ariaCurrent}
          aria-label={ariaLabel}
          title={title}
          onClick={onClick}
        >
          {children}
        </NavLink>
      )}
    />
  )
}

function MobileServers({ onOpened }: { onOpened: () => void }) {
  const { data: nodes } = useNodes()
  return <WorkspaceSidebarResources nodes={nodes} onOpened={onOpened} />
}
