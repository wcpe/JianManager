import { launchSummary } from '@/lib/instances/launch-summary'
import { readInstanceCpu } from '@/lib/instances/instance-metrics'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Activity, Cpu, MemoryStick, Users, Zap, Play, Square, RotateCw, Server, Globe, FileCog, SquareTerminal, FolderOpen, Network } from 'lucide-react'

import { MiniBar } from '@jianmanager/ui/components/mini-bar'
import { Button } from '@jianmanager/ui/components/button'
import { Card } from '@jianmanager/ui/components/card'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { cn } from '@jianmanager/ui'
import { InstanceIdentityBadges } from '@/components/views/instances/InstanceIdentityBadges'
import { InstanceLifecycleStatus } from '@/lib/instances/InstanceLifecycleStatus'
import { instanceLifecycleControls, instanceLifecyclePresentation, type LifecycleInstanceLike } from '@/lib/instances/instance-lifecycle-status'

/** 实例展示数据（本组件所需的最小结构；外壳传 InstanceInfo 会结构兼容）。 */
export interface InstanceWorktableCardInstanceView extends LifecycleInstanceLike {
  id: number
  name: string
  /** 类型标识（如 minecraft_java）：用于推导「插件服 / 代理 / 二进制」类别徽章。 */
  type: string
  /** 角色（backend / proxy / universal）：身份徽章里与类型并列展示，与表格身份列同源。 */
  role: string
  /** 游戏端口；0 表示未分配（不显示端口段）。 */
  serverPort: number
  /** 配置的内存上限（探针与容器上限都取不到时的分母回退）。 */
  memLimitMb?: number
  processType?: string
  startCommand?: string
  javaMajorVersion?: number
  jdkId?: number
  autoStart?: boolean
  autoRestart?: boolean
  pid?: number
  image?: string
  /** 
   * 大区 / 小区（由外壳从实例标签 `region:` / `zone:` 解析后注入）。
   *
   * 【为什么放在卡片而不是分组头】大区是虚拟分区、没有独立实体，做成折叠层级后
   * 两层组头把真正的信息压到屏幕下方。改为卡面左上角一行文字：既保留归属信息，
   * 又不占额外的行。任一为空时该段退化为另一项，两者都空则不渲染。
   */
  region?: string
  zone?: string
}

/** 实时指标（本组件所需的最小结构）。 */
export interface InstanceWorktableMetricsView {
  cpuAvailable?: boolean
  cpuPercent?: number
  memoryMb?: number
  /** JVM 堆上限（探针）；> 0 时优先作为内存条分母。 */
  heapMaxMb?: number
  onlinePlayers?: number
  maxPlayers?: number
  /** 玩家容量与在线人数分别可用，不能用缺失容量拼出 /0。 */
  maxPlayersAvailable?: boolean
  tps?: number
  /** 在线数是否可得（探针/SLP/Query 任一有值）。 */
  playersAvailable?: boolean
  /** TPS 是否可得（仅探针）。 */
  probeAvailable?: boolean
}

/** 运行态漂移（本组件所需的最小结构）。 */
export interface InstanceWorktableDriftView {
  pid: number
  cmdline?: string
}

/** 身份徽章保持单行，保证操作栏对齐。 */
export const CARD_IDENTITY_HEIGHT = 24

/** 
 * 实例工作台卡（§4.5 运行实体范式）。
 * 内嵌资源（CPU/内存条 + 玩家/TPS）+ 呼吸灯（运行时脉动）+ 启停/重启按钮；点名进控制台工作区。
 * 仅运行态展示实时指标，停机卡展示启动配置或状态原因。
 *
 * 受控视图：不取数、不碰路由——三处「谁来做判断」的边界在此划清：
 * - **能力画像**（是否代理）由外壳判定后以 `isProxy` 注入，卡内不写死 `role === 'proxy'`；
 * - **搭建中**（provision 未终态）由外壳判定后注入，卡内据此禁用启动；
 * - **运行态漂移**由外壳判定后注入（卡面只说清事实，接管入口在「⋯」菜单里）；
 * - **路由跳转**由外壳注入 `onOpen`（列表页要自定义跳转，超级工作台则用默认深链）。
 * 状态光晕是纯展示映射（`instanceStatusGlowClass` 已随包），故留在卡内计算。
 */
export interface InstanceWorktableCardProps {
  /** 实例展示数据。 */
  inst: InstanceWorktableCardInstanceView
  /** 所属节点名（由列表统一解析后传入，避免卡内各自查节点表）。 */
  nodeName: string
  /** 节点的主机地址，用于展示游戏连接地址。 */
  nodeHost?: string
  /** 是否为代理实例（外壳按能力画像判定）。 */
  isProxy?: boolean
  onManageProxy?: () => void
  /** 是否搭建中（provision 未终态）：启动按钮硬性禁用并给提示。 */
  provisioning?: boolean
  /** 运行态漂移；无漂移为 undefined。 */
  drift?: InstanceWorktableDriftView
  /** 实时指标；未运行或未取到为 undefined。 */
  metrics?: InstanceWorktableMetricsView
  /** 启动在途（外壳按实例 id 比对后注入，避免别的卡的提交禁用本卡）。 */
  starting?: boolean
  /** 停止在途。 */
  stopping?: boolean
  /** 重启在途。 */
  restarting?: boolean
  /** 角色徽标元素（统一语义色，由页面渲染）。 */
  roleBadge: ReactNode
  /** 「⋯」次要操作菜单元素（标签/限额/克隆/删除，由页面渲染）。 */
  menu: ReactNode
  /** 打开实例控制台；外壳注入（默认深链或自定义跳转）。 */
  onOpen?: (id: number) => void
  onTerminal?: () => void
  onFiles?: () => void
  draggable?: boolean
  canOperate?: boolean
  selecting?: boolean
  selectionLabel?: string
  /** 
   * 右键菜单入口：只上报**光标坐标**，不上报实例。
   *
   * 【为什么不传实例】本视图用的是自己的最小结构，而菜单需要完整领域对象；
   * 让视图往外递领域对象会把 api 层模型反向耦合进受控视图。改为接线层用闭包
   * 捕获 `inst`——视图只管「在哪儿右键了」，语义更窄也更难用错。
   */
  onContextMenu?: (x: number, y: number) => void
  onStart: () => void
  onRebuild?: () => void
  onAdoptRuntime?: () => void
  /** 停止。 */
  onStop: () => void
  /** 重启。 */
  onRestart: () => void
  /** 环境标签值（与表格身份列同源，用于渲染环境徽章）。 */
  env?: string
  /** 自由标签（与表格身份列同源）。 */
  freeTags?: string[]
  /** 身份徽章的显示开关：与表格列设置对齐（type/role/tags 三个可选列）。 */
  showType?: boolean
  showRole?: boolean
  showTags?: boolean
  /** 是否被批量选中（用户提出：卡片补齐多选）。 */
  selected?: boolean
  /** 
   * 勾选框/卡片被点选。
   *
   * `event` 用于读 Shift / Ctrl / Meta 修饰键——连选与点选的语义由外壳统一实现
   * （见 `applySelectionClick`），本视图只负责把修饰键如实上报，不自己算区间。
   */
  onToggleSelect?: (modifiers: { shiftKey: boolean; ctrlKey: boolean; metaKey: boolean }) => void
}

export function InstanceWorktableCard({
  inst,
  nodeName,
  nodeHost,
  isProxy = false,
  onManageProxy,
  provisioning = false,
  drift,
  metrics,
  starting = false,
  stopping = false,
  restarting = false,
  menu,
  onOpen,
  onTerminal,
  onFiles,
  draggable,
  canOperate = true,
  selecting,
  selectionLabel,
  onContextMenu,
  onStart,
  onRebuild,
  onAdoptRuntime,
  onStop,
  onRestart,
  env,
  freeTags = [],
  showType = true,
  showRole = true,
  showTags = true,
  selected = false,
  onToggleSelect,
}: InstanceWorktableCardProps) {
  const { t } = useTranslation()

  const running = inst.status === 'RUNNING'
  const stopped = inst.status === 'STOPPED' || inst.status === 'CRASHED'
  const pendingAction = starting ? 'start' : stopping ? 'stop' : restarting ? 'restart' : undefined
  const lifecycle = instanceLifecyclePresentation(inst, { provisioning, pendingAction })
  const controls = instanceLifecycleControls(inst)
  const busy = !canOperate || lifecycle.transitioning || controls.pending

  // 缺测不能退回 0；合法的零 CPU / 零内存仍是可展示的测量值。
  const launch = launchSummary(inst)
  const heap = [launch.minHeap && '-Xms' + launch.minHeap, launch.maxHeap && '-Xmx' + launch.maxHeap].filter(Boolean).join(' ')
  const docker = inst.processType === 'docker'
  const java = inst.type === 'minecraft_java'
  const launchRuntime = launch.major ? 'Java ' + launch.major
    : inst.jdkId ? 'JDK #' + inst.jdkId : '系统 Java'
  const launchHeap = heap || (inst.memLimitMb ? fmtMem(inst.memLimitMb) : '未设置')
  const launchEntries: Array<[string, string]> = [
    [t('instanceOps.startMode', '启动方式'), inst.processType ?? inst.type],
  ]
  if (java && !docker) launchEntries.push([t('instanceOps.runner', '运行时'), launchRuntime])
  if (docker) launchEntries.push([t('instances.dockerImage', '镜像'), launch.image ?? '未指定'])
  if (java && !docker) {
    launchEntries.push([t('instanceOps.heap', '堆内存'), launchHeap], [t('instanceOps.jar', '启动文件'), launch.jar ?? '未指定'])
  }
  if (docker) launchEntries.push([t('instanceOps.memoryLimit', '内存上限'), inst.memLimitMb ? fmtMem(inst.memLimitMb) : '不限'])
  const launchPolicies = [
    [t('instanceOps.boot', '随节点启动'), inst.autoStart ? '开启' : '关闭'],
    [t('instanceOps.restart', '崩溃重启'), inst.autoRestart ? '开启' : '关闭'],
  ] as const
  const cpuPct = running ? nonnegative(readInstanceCpu(metrics)) : null
  const memMb = running ? nonnegative(metrics?.memoryMb) : null
  const heapMax = nonnegative(metrics?.heapMaxMb)
  const configuredMax = nonnegative(inst.memLimitMb)
  const memMax = heapMax != null && heapMax > 0 ? heapMax : configuredMax != null && configuredMax > 0 ? configuredMax : null
  const memPct = memMb != null && memMax != null ? Math.min(100, (memMb / memMax) * 100) : null
  const cpuLabel = cpuPct == null ? '--' : `${cpuPct.toFixed(cpuPct > 0 && cpuPct < 10 ? 1 : 0)}%`
  const memLabel = memMb == null ? '--' : memMax == null ? fmtMem(memMb) : `${fmtMem(memMb)} / ${fmtMem(memMax)}`
  const unavailable = t('metrics.unavailable')
  const onlinePlayers = nonnegative(metrics?.onlinePlayers)
  const maxPlayers = nonnegative(metrics?.maxPlayers)
  const tps = nonnegative(metrics?.tps)
  const playersAvailable = running && metrics?.playersAvailable === true && onlinePlayers != null
  const maxPlayersAvailable = metrics?.maxPlayersAvailable === true && maxPlayers != null
  const playersLabel = !running ? '--' : !playersAvailable ? unavailable
    : maxPlayersAvailable ? `${Math.round(onlinePlayers)} / ${Math.round(maxPlayers)}` : String(Math.round(onlinePlayers))
  const tpsAvailable = running && metrics?.probeAvailable === true && tps != null
  const tpsLabel = !running ? '--' : tpsAvailable ? tps.toFixed(1) : unavailable

  // IPv6 地址需要方括号；连接端口只取游戏端口，不取节点的 WS / gRPC 端口。
  const host = nodeHost?.trim()
  const addressHost = host && host.includes(':') && !host.startsWith('[') ? `[${host}]` : host
  const validPort = Number.isInteger(inst.serverPort) && inst.serverPort > 0 && inst.serverPort <= 65535
  const endpoint = addressHost
    ? validPort ? `${addressHost}:${inst.serverPort}` : `${addressHost} · ${t('instances.card.portUnassigned', '端口未分配')}`
    : validPort ? `${t('instances.card.addressUnknown', 'IP 未知')} · ${t('instances.card.port', '端口')} ${inst.serverPort}`
      : t('instances.card.endpointUnassigned', 'IP / 端口未分配')

  // 大区 · 小区：两者都有时用「·」分隔；只有一个时直接显示那个；都没有则不渲染整行。
  const region = inst.region?.trim() ?? ''
  const zone = inst.zone?.trim() ?? ''
  const regionZoneLabel = region && zone ? `${region} · ${zone}` : region || zone

  const hasDetails = Boolean(lifecycle.detail || drift)
  const manageProxy = isProxy && onManageProxy && (
    <Button
      variant="link" size="sm" className="ml-auto h-6 shrink-0 gap-1 px-1 text-xs" disabled={provisioning}
      onClick={event => { event.stopPropagation(); onManageProxy() }}
    >
      <Network className="size-3.5" />{t('proxy.manageBackends', '管理后端')}
    </Button>
  )
  const selectionClick = (event: React.MouseEvent) => {
    if (onToggleSelect && (selected || selecting || event.ctrlKey || event.metaKey || event.shiftKey)) {
      onToggleSelect({ shiftKey: event.shiftKey, ctrlKey: event.ctrlKey, metaKey: event.metaKey })
    } else {
      onOpen?.(inst.id)
    }
  }

  return (
    <Card
      interactive
      data-testid="instance-worktable-card"
      data-instance-id={inst.id}
      draggable={draggable}
      data-selected={selected ? 'true' : undefined}
      className={cn(
        'jm-server-card @container relative flex min-h-0 min-w-0 flex-1 cursor-pointer flex-col gap-0 rounded-lg px-3 py-1.5',
        selected && 'border-primary bg-primary/5 ring-1 ring-primary/50 ring-inset',
      )}
      onClick={selectionClick}
      onContextMenu={onContextMenu ? event => {
        event.preventDefault()
        onContextMenu(event.clientX, event.clientY)
      } : undefined}
    >
      <div className="flex h-9 shrink-0 items-center gap-1">
        {onToggleSelect && (
          <span className="-ml-2 flex size-9 shrink-0 items-center justify-center" onClick={event => event.stopPropagation()}>
            <Checkbox
              checked={selected}
              onClick={event => onToggleSelect({ shiftKey: event.shiftKey, ctrlKey: event.ctrlKey, metaKey: event.metaKey })}
              aria-label={selectionLabel ?? t('instanceBatch.selectOne', { name: inst.name, defaultValue: '选择 {{name}}' })}
            />
          </span>
        )}
        <Button
          type="button"
          variant="invisible"
          size="auto"
          className="block min-w-0 flex-1 truncate py-1 text-left text-sm font-semibold hover:text-primary"
          onClick={event => { event.stopPropagation(); onOpen?.(inst.id) }}
          title={inst.name}
        >
          {inst.name}
        </Button>
        {!hasDetails && <InstanceLifecycleStatus inst={inst} provisioning={provisioning} pendingAction={pendingAction} />}
        <span className="shrink-0" onClick={event => event.stopPropagation()}>{menu}</span>
      </div>

      <div
        className="flex min-h-0 shrink-0 items-center gap-2 overflow-hidden"
        style={{ height: CARD_IDENTITY_HEIGHT }}
        data-testid="instance-card-identity"
        title={[env, ...freeTags].filter(Boolean).join(' · ')}
      >
        <InstanceIdentityBadges
          type={inst.type}
          role={inst.role}
          env={env}
          labels={inst.labels}
          freeTags={freeTags}
          showType={showType}
          showRole={showRole}
          showTags={showTags}
          layout="row"
          className="overflow-hidden"
        />
        {regionZoneLabel && (
          <span data-testid="instance-card-region-zone" className="ml-auto max-w-[38%] truncate text-[11px] text-muted-foreground" title={regionZoneLabel}>
            {regionZoneLabel}
          </span>
        )}
      </div>
      <div className="mt-1 flex min-w-0 shrink-0 items-center gap-2 text-xs text-muted-foreground">
        <span className="flex min-w-0 max-w-[42%] items-center gap-1" title={nodeName}>
          <Server className="size-3 shrink-0" aria-hidden />
          <span className="truncate">{nodeName}</span>
        </span>
        <span className="ml-auto flex min-w-0 items-center gap-1" title={endpoint} data-testid="instance-card-endpoint">
          <Globe className="size-3 shrink-0" aria-hidden />
          <span className="truncate font-mono text-[11px] tabular-nums">{endpoint}</span>
        </span>
      </div>

      {hasDetails ? (
        <div className="my-1 flex min-h-0 flex-1 flex-col justify-center overflow-hidden">
          <InstanceLifecycleStatus inst={inst} provisioning={provisioning} pendingAction={pendingAction} compact={Boolean(drift)} />
          {drift && (
            <p
              className="line-clamp-2 text-xs leading-4 text-status-warning"
              data-testid="instance-card-extra"
              title={t('serverConsole.runtimeDriftDesc', { pid: drift.pid })}
            >
              {t('serverConsole.runtimeDriftTitle')} · <span className="whitespace-nowrap tabular-nums">PID {drift.pid}</span>
            </p>
          )}
        </div>
      ) : running ? (
        <div className="my-1 grid min-h-0 flex-1 content-center gap-1">
          <ResourceLine icon={<Cpu className="size-3" />} label={t('nodes.cpu')} pct={cpuPct} valueLabel={cpuLabel} />
          <ResourceLine
            icon={<MemoryStick className="size-3" />}
            label={t('nodes.memory')}
            pct={memPct}
            valueLabel={memLabel}
            hint={memMax == null ? t('instances.card.memoryNoLimit', '未设置内存上限，显示实际已用内存') : undefined}
          />
        </div>
      ) : (
        <div className="my-auto min-h-0 rounded-md bg-muted/40 px-2 py-0.5 text-xs"
          data-testid="instance-card-launch">
          <div className="mb-0.5 flex min-w-0 items-center gap-1.5 font-medium text-foreground">
            <FileCog className="size-3.5 shrink-0 text-primary" />
            <span className="truncate">{t('instanceOps.staticTitle', '启动配置')}</span>
            {manageProxy}
          </div>
          <div className="grid min-w-0 grid-cols-2 gap-x-3 gap-y-0.5 leading-3.5">
            {launchEntries.map(([label, value]) => (
              <div key={label} className="min-w-0">
                <div className="truncate text-[10px] text-muted-foreground" title={label}>{label}</div>
                <div className="truncate font-mono text-[11px] text-foreground" title={value}>{value}</div>
              </div>
            ))}
          </div>
          <div className="mt-0.5 grid grid-cols-2 gap-x-3 text-[10px] leading-3.5">
            {launchPolicies.map(([label, value]) => (
              <div key={label} className="flex min-w-0 gap-1">
                <span className="truncate text-muted-foreground" title={label}>{label}</span>
                <span className="shrink-0">{value}</span>
              </div>
            ))}
          </div>
        </div>
      )}

      {running && (
        <div data-testid="instance-card-runtime" className="my-0.5 flex min-w-0 items-center gap-2 rounded-md bg-primary/5 px-2 py-1 text-[11px] text-muted-foreground">
          <Activity className="size-3 shrink-0 text-primary" aria-hidden />
          <span className="font-medium text-primary">{t('instanceOps.runningTitle', '运行配置')}</span>
          <span className="truncate" title={inst.pid ? String(inst.pid) : undefined}>PID {inst.pid && inst.pid > 0 ? inst.pid : '—'}</span>
          <span className="truncate font-mono">:{inst.serverPort || '—'}</span>
        </div>
      )}
      <div className="flex min-w-0 shrink-0 items-center justify-between gap-2 text-[11px] text-muted-foreground">
        {running && <span
          className="inline-flex min-w-0 items-center gap-1"
          title={!playersAvailable ? t('instances.card.playersUnavailable', '在线人数需要 ServerProbe、SLP 或 Query 上报') : undefined}
        >
          <Users className="size-3 shrink-0" aria-hidden />
          <span>{t('instances.card.players', '在线人数')}</span>
          <span className={cn(
            'truncate font-medium tabular-nums',
            playersAvailable && (maxPlayersAvailable && onlinePlayers != null && maxPlayers != null && onlinePlayers >= maxPlayers ? 'text-status-warning' : 'text-foreground'),
          )}>{playersLabel}</span>
        </span>}
        {(running || hasDetails) && manageProxy}
        {running && !isProxy && inst.type !== 'generic' && (
          <span
            className="inline-flex min-w-0 items-center gap-1"
            title={running && !tpsAvailable ? t('instances.card.tpsUnavailable', 'TPS 需要 ServerProbe 上报') : undefined}
          >
            <Zap className="size-3 shrink-0" aria-hidden />
            <span>TPS</span>
            <span className={cn('truncate font-medium tabular-nums', tpsAvailable && tps != null && (
              tps < 16 ? 'text-status-danger' : tps < 18 ? 'text-status-warning' : 'text-status-success'
            ))}>{tpsLabel}</span>
          </span>
        )}
      </div>

      <div className="mt-1 flex shrink-0 items-center gap-1 border-t pt-1" onClick={event => event.stopPropagation()}>
        {onTerminal && (
          <Button variant="ghost" size="sm" className="h-9 gap-1 px-2" aria-label={t('grouping.openConsole')} title={t('grouping.openConsole')} onClick={onTerminal}>
            <SquareTerminal className="size-4" /><span className="jm-shortcut hidden @[232px]:inline">{t('instances.openConsole')}</span>
          </Button>
        )}
        {onFiles && (
          <Button variant="ghost" size="sm" className="h-9 gap-1 px-2" aria-label={t('grouping.openFiles')} title={t('grouping.openFiles')} onClick={onFiles}>
            <FolderOpen className="size-4" /><span className="jm-shortcut hidden @[275px]:inline">{t('instances.openFiles')}</span>
          </Button>
        )}
        <div className="ml-auto flex items-center gap-1">
          {inst.status === 'DAMAGED' && !inst.importState && onRebuild && (
            <Button size="sm" variant="outline" className="h-9 gap-1 px-2" onClick={onRebuild} disabled={busy}>
              <RotateCw className="size-3.5" /> {t('serverConsole.rebuild')}
            </Button>
          )}
          {stopped && drift && onAdoptRuntime && (
            <Button size="sm" variant="outline" className="h-9 px-3" onClick={onAdoptRuntime}
              disabled={busy || !!inst.importState} title={t('serverConsole.runtimeDriftAdoptHint')}>
              {t('serverConsole.runtimeDriftAdopt')}
            </Button>
          )}
          {stopped && !drift && !inst.importState && (
            <span title={provisioning ? t('instances.provisioningBlocked') : undefined}>
              <Button
                size="sm"
                disabled={!controls.start || provisioning || busy}
                onClick={onStart}
                aria-label={t('instances.start')}
                title={provisioning ? t('instances.provisioningBlocked') : t('instances.start')}
                className="h-9 gap-1.5 px-3"
              >
                <Play className="size-3.5" /> {t('instances.start')}
              </Button>
            </span>
          )}
          {running && (
            <>
              <Button
                variant="ghost"
                size="icon"
                disabled={!controls.restart || busy}
                onClick={onRestart}
                aria-label={t('instances.restart')}
                title={t('instances.restart')}
                className="size-9"
              >
                <RotateCw className="size-4" />
              </Button>
              <Button
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={onStop}
                aria-label={t('instances.stop')}
                title={t('instances.stop')}
                className="h-9 gap-1.5 px-2.5"
              >
                <Square className="size-3.5" /> {t('instances.stop')}
              </Button>
            </>
          )}
        </div>
      </div>
    </Card>
  )
}

/** 资源读数先呈现数值；没有分母或未取到数据时不画误导性的 0% 水位。 */
function ResourceLine({
  icon,
  label,
  pct,
  valueLabel,
  hint,
}: {
  icon: ReactNode
  label: string
  pct: number | null
  valueLabel: string
  hint?: string
}) {
  return (
    <div className="min-w-0 space-y-1" title={hint}>
      <div className="flex min-w-0 items-center gap-2 text-[11px] text-muted-foreground">
        <span className="inline-flex shrink-0 items-center gap-1">{icon}{label}</span>
        <span className="ml-auto min-w-0 truncate text-right tabular-nums">{valueLabel}</span>
      </div>
      {pct == null ? <div className="h-1" aria-hidden /> : <MiniBar value={pct} className="h-1 w-full" />}
    </div>
  )
}

function nonnegative(value: number | undefined): number | null {
  return value != null && Number.isFinite(value) && value >= 0 ? value : null
}

/** 后端内存单位是 MiB，显示时不把二进制容量误标为十进制 MB。 */
function fmtMem(mb: number): string {
  if (mb >= 1024) return `${(mb / 1024).toFixed(1)} GiB`
  return `${Math.round(mb)} MiB`
}
