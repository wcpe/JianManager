import { useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Save, Terminal } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'

import { canLosslesslyEdit } from './jvm-command'
import { JvmLaunchFields } from './JvmLaunchFields'

/** 
 * 进程能力分段——不写死产品名，由画像 `process` 能力驱动
 * （新增原生二进制产品只需在注册表加一条描述符）。
 *
 * 承载：进程运行指标（由外壳经 `processSlot` 注入）+ 启动参数编辑（{@link LaunchParamsPanel}）。
 * 端口 + 健康检查归 `health` 页签（HealthPanel）独有，本分段**不再**内联，
 * 避免同一实例的 `process` 与 `health` 两个页签重复渲染（minor 5 单一归属）。
 * 文件目录管理（files 能力）与基础 CPU 监控由 `files` 页签保留，不在此重复。
 *
 * 受控视图：进程指标块自带取数、由外壳注入；启动参数编辑所需的数据与
 * 保存动作经 props 透传。
 */
export interface BinarySegmentProps {
  /** 进程运行指标区（外壳注入，自带取数）。 */
  processSlot?: ReactNode
  /** 启动参数区的数据与回调。 */
  launch: LaunchParamsPanelProps
}

export default function BinarySegment({ processSlot, launch }: BinarySegmentProps) {
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-auto p-4">
      {processSlot}
      <LaunchParamsPanel {...launch} />
    </div>
  )
}

/** 
 * 启动参数编辑（§2.3.4）：`startCommand` 明面可编辑（依赖配置源 API；
 * 此前仅在列表页的 EditInstanceConfigDialog 里存在，这里在详情页直接呈现）。
 * 变更对下次启动生效，故给显式提示，不做乐观生效假设。
 *
 * 受控视图：已持久化的命令经 props 注入，保存经 `onSave` 上报；
 * 本地草稿在「注入值变化」时同步（首载与保存后刷新都走这条路）。
 */
export interface LaunchParamsPanelProps {
  /** 当前已持久化的启动命令（外壳取数注入）。 */
  startCommand: string
  /** 实例是否已加载；未加载时保存按钮不可用（避免把空草稿写回去）。 */
  loaded?: boolean
  /** 保存在途。 */
  saving?: boolean
  /** 保存启动命令。返回是否成功。 */
  onSave: (command: string) => Promise<boolean>
}

export function LaunchParamsPanel({ startCommand, loaded = true, saving = false, onSave }: LaunchParamsPanelProps) {
  const { t } = useTranslation()
  const [command, setCommand] = useState('')
  // 结构化 ↔ 原始编辑的模式开关（用户手动切原始模式后不再随命令内容自动回弹）。
  const [rawMode, setRawMode] = useState(false)

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- 实例加载/刷新后同步草稿
    setCommand(startCommand)
  }, [startCommand])

  const dirty = loaded && command !== startCommand
  // 结构化编辑承接条件：java -jar 形态且解析重建与原串逐字相等（无损往返）。
  // 带引号/非标准形态一律回退原始编辑——宁可少结构化，不吞用户任何 token。
  const structuredAvailable = canLosslesslyEdit(command)
  const structured = structuredAvailable && !rawMode

  return (
    <Panel title={t('binary.launchTitle')} data-testid="launch-params-panel">
      <div className="space-y-2 p-2 text-xs">
        <div className="flex items-center gap-1.5 text-muted-foreground">
          <Terminal className="size-3.5" />
          <span>{t('binary.launchCommand')}</span>
          {structuredAvailable && (
            <button
              type="button"
              data-testid="launch-mode-toggle"
              className="ml-auto text-[11px] text-primary underline-offset-2 hover:underline"
              onClick={() => setRawMode((v) => !v)}
            >
              {structured ? t('binary.launchEditRaw') : t('binary.launchEditStructured')}
            </button>
          )}
        </div>
        {structured && <JvmLaunchFields command={command} onChange={setCommand} />}
        <div className="flex items-center gap-2">
          <input
            id="launch-cmd"
            aria-label={t('binary.launchCommand')}
            className={cn(
              'min-w-0 flex-1 rounded-md border bg-background px-2 py-1.5 font-mono text-xs',
              structured && 'text-muted-foreground',
            )}
            value={command}
            readOnly={structured}
            title={structured ? t('binary.launchPreviewHint') : undefined}
            onChange={(e) => setCommand(e.target.value)}
            placeholder={t('binary.launchPlaceholder')}
          />
          <Button
            size="sm"
            className="gap-1"
            data-testid="launch-save"
            disabled={!dirty || saving}
            onClick={() => void onSave(command)}
          >
            <Save className="size-3.5" />
            {saving ? t('common.saving') : t('common.save')}
          </Button>
        </div>
        <p className="text-muted-foreground">{structured ? t('binary.launchStructuredHint') : t('binary.launchHint')}</p>
      </div>
    </Panel>
  )
}
