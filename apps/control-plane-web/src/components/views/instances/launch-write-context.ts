import { createContext } from 'react'

/** 工作台通过插槽注入启动参数面板，权限随外层变化，不重建编辑草稿。 */
export const LaunchWriteContext = createContext(true)
