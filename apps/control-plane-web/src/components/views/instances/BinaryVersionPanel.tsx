import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowDownUp, Package } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { Panel } from '@jianmanager/ui/components/panel'
import DangerConfirm from '@/components/views/common/DangerConfirm'

/** 可升级到的候选版本（本组件所需的最小结构）。 */
export interface BinaryVersionCandidateView {
  assetId: number
  /** 版本号（可空，空则回落到文件名）。 */
  version: string
  filename: string
}

/** 
 * 二进制版本视图（本组件所需的最小结构）。
 *
 * 必填性照搬 `@/api/binaryVersion` 的 `BinaryVersionView`：这些字段后端恒给（空值用空串），
 * 视图若声明得比它宽松，外壳反传时会在「必填 vs 可选」上撞类型错（前几批已踩过一次）。
 * 只省略本组件确实不用的字段（instanceId / diskSha256）。
 */
export interface BinaryVersionView {
  /** 是否登记了版本绑定（非 binary/beacon 实例或搭建早于时为 false）。 */
  bound: boolean
  /** 当前生效制品 ID；0=无制品库版本（url/node_file 来源）。 */
  currentAssetId: number
  currentVersion: string
  currentFilename: string
  currentSha256: string
  /** 是否存在可回滚的上一版本。 */
  hasRollback: boolean
  previousAssetId: number
  previousVersion: string
  previousFilename: string
  /** 版本漂移（人工换过文件 / 摘要不一致 / 绑定记录与制品库不符）。 */
  driftDetected: boolean
  driftReason?: string
  /** 
   * 本次查询是否真的做了磁盘内容比对。
   * 与 driftDetected 分开表达：未校验 ≠ 没有漂移，前端不得把「未校验」渲染成「已核对」。
   */
  diskSha256Checked: boolean
  /** 「读过盘但没能算出摘要」的原因（文件过大 / 不可读）。 */
  diskCheckSkippedReason?: string
  /** 无制品库版本：升级入口应给明确提示。 */
  noLibraryVersion: boolean
  note?: string
  candidates: BinaryVersionCandidateView[]
}

/** pendingChange 待二次确认的版本变更（m-1：升级/回滚都会替换实例可执行文件）。 */
type PendingChange =
  | { kind: 'upgrade'; assetId: number; label: string }
  | { kind: 'rollback'; label: string }

/** 
 * 实例「二进制版本」区：当前版本 + 受控升级 + 一级回滚。
 *
 * 为什么需要它：搭建时版本是**隐式**解析的（Beacon 预设取制品库最新），运维既不知道
 * 「现在跑的是哪一版」，也没有升级入口——改版本只能靠自己记住旧文件名、手动换文件。
 * 本区把「当前版本 / 可升级到哪些 / 能不能回滚」一次讲清。
 *
 * 关键语义（后端强制，前端如实呈现）：
 * - 升级/回滚都要求实例**已停止**（替换正在执行的可执行文件会留下不一致窗口）；
 *   前端按实例状态**主动禁用**并给出原因 title，不把可预见的失败留给用户去撞后端 409；
 * - 重建不再重新解析版本（旧行为会静默升降级），所以「吃到新版本」必须走这里的升级；
 * - url / node_file 来源没有制品库版本，升级入口给出明确提示而非静默失败；
 * - 两个动作都会覆盖工作目录里的可执行文件，故均需**逐字确认**目标版本号/文件名。
 *
 * 受控视图：不取数、不发请求——视图数据、实例运行态、写权限与在途态
 * 全部经 props 注入；升级/回滚以回调上报。权限来自应用的 permissions store，属应用状态，
 * 故以布尔注入而非让视图去读 store。
 */
export interface BinaryVersionPanelProps {
  /** 版本视图；外壳取数注入。 */
  view?: BinaryVersionView
  /** 首次加载态。 */
  isLoading?: boolean
  /** 读取失败态。 */
  isError?: boolean
  /** 实例是否在运行（STARTING/RUNNING/STOPPING）：升级/回滚要求已停止。 */
  instanceLive?: boolean
  /** 是否具备 `instance.write` 权限。 */
  canWrite?: boolean
  /** 升级在途。 */
  upgrading?: boolean
  /** 回滚在途。 */
  rollingBack?: boolean
  /** 重新读取版本视图（失败态的刷新按钮）。 */
  onRefresh: () => void
  /** 升级到指定制品。返回是否成功。 */
  onUpgrade: (assetId: number) => Promise<boolean>
  /** 回滚到上一版本。返回是否成功。 */
  onRollback: () => Promise<boolean>
}

export default function BinaryVersionPanel({
  view,
  isLoading,
  isError,
  instanceLive = false,
  canWrite = true,
  upgrading = false,
  rollingBack = false,
  onRefresh,
  onUpgrade,
  onRollback,
}: BinaryVersionPanelProps) {
  const { t } = useTranslation()
  const [target, setTarget] = useState<number | ''>('')
  const [pending, setPending] = useState<PendingChange | null>(null)

  const loadingPanel = (
    <Panel
      data-testid="binary-version-panel"
      title={t('serverConsole.binaryVersionTitle')}
      /* 加载占位也带 icon：否则标题栏在「加载 → 有数据」之间图标出现、高度跳动（W-20）。 */
      icon={<Package className="size-3.5" />}
    >
      <p className="px-2.5 py-1.5 text-meta text-muted-foreground">{t('common.loading')}</p>
    </Panel>
  )

  if (isLoading) return loadingPanel

  if (isError) {
    return (
      <Panel
        data-testid="binary-version-panel"
        title={t('serverConsole.binaryVersionTitle')}
        icon={<Package className="size-3.5" />}
      >
        <div data-testid="binary-version-error" className="flex items-center gap-2 px-2.5 py-1.5">
          <p className="text-meta text-status-danger">{t('serverConsole.binaryVersionLoadFailed')}</p>
          <Button type="button" variant="outline" size="sm" onClick={onRefresh}>
            {t('common.refresh')}
          </Button>
        </div>
      </Panel>
    )
  }

  if (!view) return loadingPanel

  // 禁用原因：权限 > 运行态（两个都说了才有意义，故权限优先给出）。
  const changeBlockedTitle = !canWrite
    ? t('serverConsole.binaryVersionWriteDenied')
    : instanceLive
      ? t('serverConsole.binaryVersionStopHint')
      : undefined

  /* 跳过原因与已校验/未校验文案互斥（FR-584 验收修正）：跳过即未比对，并列排布字面
     自相矛盾；长原因 truncate 单行省略、title 悬停取全文，不再随文案长度撑高面板。 */
  const diskLine = view.diskCheckSkippedReason
    ? `${t('serverConsole.binaryVersionDiskSkipped')}：${view.diskCheckSkippedReason}`
    : view.diskSha256Checked
      ? t('serverConsole.binaryVersionDiskChecked')
      : t('serverConsole.binaryVersionDiskUnchecked')
  const diskTestId = view.diskCheckSkippedReason
    ? 'binary-version-disk-skipped'
    : view.diskSha256Checked
      ? 'binary-version-disk-checked'
      : 'binary-version-disk-unchecked'

  return (
    <Panel
      data-testid="binary-version-panel"
      title={t('serverConsole.binaryVersionTitle')}
      icon={<Package className="size-3.5" />}
      bodyClassName="p-2.5"
      // 未绑定实例（非二进制分发/未登记）：升级/回滚/选版本永远不可用，
      // 整行禁用控件是纯占位——操作行整个省略，面板只留状态说明（FR-584 密度治理）。
      actions={view.bound ? (
        <div className="flex items-center gap-2">
          {/* 候选是制品库版本。FR-584 验收修正：按用户要求从原生下拉换成 shadcn Select
              统一全站控件观感；宽度上限保留——版本文件名可达数十字符（beacon-x.y.z-linux-amd64），
              w-fit 自适应会把面板标题栏撑溢出，超长截断，完整名在下拉选项与升级确认框仍可见。
              空选 sentinel：Radix SelectItem 不允许空字符串 value。 */}
          <Select
            value={target === '' ? '__none__' : String(target)}
            onValueChange={(v) => setTarget(v === '__none__' ? '' : Number(v))}
            disabled={!view.bound || view.noLibraryVersion || instanceLive || !canWrite}
          >
            <SelectTrigger aria-label={t('serverConsole.binaryVersionTargetLabel')} size="sm" className="w-auto max-w-40 text-xs xl:max-w-56">
              <SelectValue placeholder={t('serverConsole.binaryVersionPickTarget')} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="__none__">{t('serverConsole.binaryVersionPickTarget')}</SelectItem>
              {view.candidates.map((c) => (
                <SelectItem key={c.assetId} value={String(c.assetId)}>
                  {c.version || c.filename} (asset#{c.assetId})
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button
            size="sm"
            disabled={target === '' || upgrading || !view.bound || instanceLive || !canWrite}
            title={changeBlockedTitle}
            onClick={() => {
              if (target === '') return
              const candidate = view.candidates.find((c) => c.assetId === target)
              setPending({
                kind: 'upgrade',
                assetId: target,
                label: candidate ? candidate.version || candidate.filename : `asset#${target}`,
              })
            }}
          >
            <ArrowDownUp className="size-3.5" />
            {t('serverConsole.binaryVersionUpgrade')}
          </Button>
          <Button
            size="sm"
            variant="outline"
            disabled={!view.hasRollback || rollingBack || instanceLive || !canWrite}
            title={changeBlockedTitle}
            onClick={() =>
              setPending({
                kind: 'rollback',
                label: view.previousVersion || view.previousFilename || `asset#${view.previousAssetId}`,
              })
            }
          >
            {t('serverConsole.binaryVersionRollback')}
          </Button>
        </div>
      ) : undefined}
    >
      <div className="space-y-1.5 text-xs">
        <p className="text-meta text-muted-foreground">{t('serverConsole.binaryVersionHint')}</p>
        {!view.bound ? (
          <p data-testid="binary-version-unbound" className="text-meta text-muted-foreground">
            {view.note ?? t('serverConsole.binaryVersionUnbound')}
          </p>
        ) : (
          <>
            <BinaryVersionSummary view={view} />
            {view.noLibraryVersion && (
              <p data-testid="binary-version-no-library" className="text-meta text-status-warning">
                {t('serverConsole.binaryVersionNoLibrary')}
              </p>
            )}
            {view.driftDetected && (
              <p data-testid="binary-version-drift" className="text-meta text-status-warning">
                {t('serverConsole.binaryVersionDrift')}
                {view.driftReason ? `：${view.driftReason}` : ''}
              </p>
            )}
            {/* M-3：磁盘内容比对是「是否真的读过盘」的显式标记——
                未校验（节点离线/文件过大/运行中）与「已核对且一致」必须区分开。
                N-4：「读过但没算成」写成独立的跳过原因，绝不并入 driftDetected。 */}
            {/* 磁盘校验状态合并为一行：校验态+跳过原因同属一行诊断信息，
                原三行竖排占掉面板一半高度（FR-584 密度治理）。 */}
            <p data-testid={diskTestId} className="truncate text-meta text-muted-foreground" title={diskLine}>
              {diskLine}
            </p>
            {/* 停止要求提示只在实例运行中显示：已停止时该约束已满足，常驻一行是纯占垂直空间。
                运行中按钮禁用态的 tooltip（changeBlockedTitle）同款文案外，此处给不悬停的用户一个可见说明。 */}
            {instanceLive && (
              <p data-testid="binary-version-stop-hint" className="text-meta text-status-warning">{t('serverConsole.binaryVersionStopHint')}</p>
            )}
          </>
        )}
      </div>

      {pending && (
        <DangerConfirm
          open
          title={
            pending.kind === 'upgrade'
              ? t('serverConsole.binaryVersionUpgradeConfirmTitle')
              : t('serverConsole.binaryVersionRollbackConfirmTitle')
          }
          description={
            pending.kind === 'upgrade'
              ? t('serverConsole.binaryVersionUpgradeConfirmBody', { target: pending.label })
              : t('serverConsole.binaryVersionRollbackConfirmBody', { target: pending.label })
          }
          confirmLabel={
            pending.kind === 'upgrade'
              ? t('serverConsole.binaryVersionUpgrade')
              : t('serverConsole.binaryVersionRollback')
          }
          /* W-04：替换可执行文件与 CP 自身升级/回滚（SystemUpdatePage 的 confirmText）同量级，
             要求逐字输入目标版本号/文件名——单次点击不足以承担「覆盖生产可执行文件」的风险。 */
          confirmText={pending.label}
          scope="group"
          pending={upgrading || rollingBack}
          /* W-02 同源修正：不在 onConfirm 里清 pending —— 清空需等动作 settle，
             否则「确认中」按钮态与弹窗在途互斥都会失效。故用 .then 承接回调的最终结果。 */
          onConfirm={() => {
            if (pending.kind === 'upgrade') {
              void onUpgrade(pending.assetId).then((ok) => {
                if (ok) setTarget('')
                setPending(null)
              })
            } else {
              void onRollback().then(() => setPending(null))
            }
          }}
          onCancel={() => setPending(null)}
        />
      )}
    </Panel>
  )
}

function BinaryVersionSummary({ view }: { view: BinaryVersionView }) {
  const { t } = useTranslation()
  return (
    <>
      {/* sha 摘要并进当前版本行（FR-584 密度治理）：独立一行只有 16 个字符的信息量，
          竖排三行压缩为两行；完整 sha 仍在 title 悬停可取。 */}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="text-muted-foreground">{t('serverConsole.binaryVersionCurrent')}</span>
        <span data-testid="binary-version-current" className="font-mono text-foreground">
          {view.currentVersion || view.currentFilename || '—'}
        </span>
        {view.currentAssetId > 0 && <span className="font-mono text-muted-foreground">asset#{view.currentAssetId}</span>}
        {view.currentSha256 && (
          <span className="font-mono text-meta text-muted-foreground" title={view.currentSha256}>
            sha256 {view.currentSha256.slice(0, 12)}…
          </span>
        )}
      </div>
      {view.hasRollback && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span className="text-muted-foreground">{t('serverConsole.binaryVersionPrevious')}</span>
          <span data-testid="binary-version-previous" className="font-mono text-foreground">
            {view.previousVersion || view.previousFilename || `asset#${view.previousAssetId}`}
          </span>
        </div>
      )}
    </>
  )
}
