import { useContext, useEffect, useState, type ReactNode } from 'react'
import { useInstanceDraft } from '@/lib/console/use-instance-draft'
import { useTranslation } from 'react-i18next'
import { Save, Terminal } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'

import { canLosslesslyEdit } from './jvm-command'
import { JvmLaunchFields } from './JvmLaunchFields'
import { LaunchWriteContext } from './launch-write-context'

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
 * 未编辑时直接呈现持久值。草稿在服务端确认相同的命令后才解除。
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

/**
 * 启动参数面板。
 *
 * 视觉改版（设置页重构）：顶部「最终启动命令」预览 + 结构化字段 + 底部统一保存栏。
 * 原先外层 Panel 标题、内部「启动命令」标签、结构化提示与字段标签在设置页外层再套一层
 * 「启动参数」标题，同一段文字出现两到三次。现在只在面板内保留一个视觉标题区（外层设置分组
 * 不再重复标题）；设置页内通过 `embedded` 关闭 Panel 自带边框/标题，进程分段内仍保持原
 * Panel 外观，测试与旧调用方行为不变。
 */
export function LaunchParamsPanel({ startCommand, loaded = true, saving = false, onSave }: LaunchParamsPanelProps) {
  const { t } = useTranslation()
  const canWrite = useContext(LaunchWriteContext)
  const [draft, setCommand] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [saved, setSaved] = useState<{ previous: string; command: string } | null>(null)
  const busy = saving || submitting
  // 写入成功到查询结果更新之间，旧值仍可能是用户刚刚重新输入的草稿。
  // 以最近一次成功提交为基准，等回读追上再恢复跟随后台值。
  const awaitingRead = saved && startCommand === saved.previous
  const baseline = awaitingRead ? saved.command : startCommand
  if (loaded && saved && !awaitingRead) setSaved(null)
  if (loaded && !busy && !awaitingRead && draft === startCommand) setCommand(null)
  const command = draft ?? baseline
  // 结构化 ↔ 原始编辑的模式开关（用户手动切原始模式后不再随命令内容自动回弹）。
  const [rawMode, setRawMode] = useState(false)
  const [copied, setCopied] = useState(false)
  const [savedNotice, setSavedNotice] = useState<string | null>(null)

  useEffect(() => {
    if (!savedNotice) return
    const timer = window.setTimeout(() => setSavedNotice(null), 2400)
    return () => window.clearTimeout(timer)
  }, [savedNotice])

  const dirty = loaded && command !== baseline
  useInstanceDraft('launch', dirty)
  // 结构化编辑承接条件：java -jar 形态且解析重建与原串逐字相等（无损往返）。
  // 带引号/非标准形态一律回退原始编辑——宁可少结构化，不吞用户任何 token。
  const structuredAvailable = canLosslesslyEdit(command)
  const structured = structuredAvailable && !rawMode

  const copyCommand = () => {
    const clipboard = typeof navigator === 'undefined' ? undefined : navigator.clipboard
    if (clipboard) void clipboard.writeText(command).catch(() => undefined)
    setCopied(true)
    window.setTimeout(() => setCopied(false), 1800)
  }

  const save = async () => {
    if (!canWrite || !dirty || busy) return
    setSubmitting(true)
    try {
      if (await onSave(command)) {
        // 前一次回读尚未返回就改回原值并再次提交，当前数据已与新回执一致。
        setSaved(command === startCommand ? null : { previous: startCommand, command })
        setSavedNotice(command)
      }
    } finally {
      setSubmitting(false)
    }
  }

  const body = (
    <div className="overflow-hidden rounded-xl border border-border/70 bg-card shadow-xs">
      <div className="border-b border-border/60 bg-[#0f1b15] px-3.5 py-3 text-emerald-50">
        <div className="mb-2 flex items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="text-xs font-semibold text-emerald-50">{t('binary.launchPreviewTitle')}</div>
            <div className="mt-0.5 text-[10px] text-emerald-200/65">{t('binary.launchPreviewSubtitle')}</div>
          </div>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={copyCommand}
            className="h-7 shrink-0 border border-white/15 bg-white/[0.06] px-2 text-[10px] text-emerald-100 hover:bg-white/[0.11] hover:text-emerald-50"
          >
            {copied ? t('binary.launchCopied') : t('binary.launchCopy')}
          </Button>
        </div>
        <div className="flex items-start gap-2 overflow-x-auto rounded-lg border border-emerald-100/10 bg-white/[0.035] px-2.5 py-2">
          <span className="shrink-0 font-mono text-[11px] leading-5 text-emerald-400 select-none">$</span>
          <code
            data-testid="launch-command-preview"
            className="min-w-0 whitespace-pre-wrap break-words font-mono text-[11px] leading-5 text-emerald-100/85"
          >
            {command || '—'}
          </code>
        </div>
      </div>

      <div className="space-y-3 px-3.5 py-3.5 text-xs">
        <div className="flex flex-wrap items-center gap-1.5 text-muted-foreground">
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

        {structured && (
          <fieldset disabled={!canWrite} className="min-w-0" data-testid="jvm-launch-fields-wrap">
            <JvmLaunchFields command={command} onChange={setCommand} />
          </fieldset>
        )}

        <div className="flex flex-col gap-2 sm:flex-row">
          <input
            id="launch-cmd"
            aria-label={t('binary.launchCommand')}
            className={cn(
              'h-9 min-w-0 flex-1 rounded-lg border border-border/80 bg-background px-2.5 font-mono text-xs outline-none transition-colors focus:border-primary/60 focus:ring-2 focus:ring-primary/15',
              structured && 'text-muted-foreground',
            )}
            value={command}
            readOnly={structured || !canWrite}
            title={structured ? t('binary.launchPreviewHint') : undefined}
            onChange={(e) => setCommand(e.target.value)}
            placeholder={t('binary.launchPlaceholder')}
          />
          <Button
            size="sm"
            className="h-9 w-full shrink-0 gap-1 sm:w-auto"
            data-testid="launch-save"
            disabled={!canWrite || !dirty || busy}
            onClick={save}
          >
            <Save className="size-3.5" />
            {busy ? t('common.saving') : t('common.save')}
          </Button>
        </div>

        <p className="text-[10px] leading-4 text-muted-foreground">
          {structured ? t('binary.launchStructuredHint') : t('binary.launchHint')}
        </p>
      </div>

      <div
        data-testid="launch-save-bar"
        className={cn(
          'flex flex-wrap items-center justify-between gap-2 border-t border-border/60 px-3.5 py-2 text-[11px]',
          dirty ? 'border-status-warning/25 bg-status-warning/[0.06]' : 'bg-muted/20',
        )}
      >
        <span className="inline-flex items-center gap-1.5 text-muted-foreground">
          {!dirty && savedNotice === command ? (
            <>
              <span className="size-1.5 rounded-full bg-status-success" />
              {t('binary.launchSavedNotice')}
            </>
          ) : dirty ? (
            <>
              <span className="size-1.5 rounded-full bg-status-warning" />
              {t('binary.launchDirty')}
            </>
          ) : (
            <>
              <span className="size-1.5 rounded-full bg-muted-foreground/40" />
              {t('binary.launchSynced')}
            </>
          )}
        </span>
        <span className="text-[10px] text-muted-foreground">{dirty ? t('binary.launchUnsavedWillApply') : ''}</span>
      </div>
    </div>
  )

  return (
    <div data-testid="launch-params-panel">{body}</div>
  )
}
