import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { useTranslation } from 'react-i18next'
import { dispatchBusiness, fetchBusinessManifest } from '@/api/business'
import { executeBusinessBatch, previewBusinessBatch } from '@/api/businessBatch'
import { tickValue } from '@/lib/instances/instance-metrics'
import { newUUID } from '@/lib/shared/uuid'
import { Button } from '@jianmanager/ui/components/button'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import { Input } from '@jianmanager/ui/components/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'

/**
 * 「服务器运维」业务域（`serverops`）的专用卡片。
 *
 * 与通用的业务掌控台（{@link BusinessSegment}）的区别：
 * - 那块是 **manifest 驱动**的原始下发台，回答「探针注册了哪些域、能发什么动作」；
 * - 本卡片只针对 `serverops` 这一个域，把它的回执渲染成**能直接操作**的东西
 *   （在线玩家卡、世界参数、配置文件逐项编辑），不需要管理员手写 payload JSON。
 *
 * 它依赖探针侧的 ServerProbe 模块；域不可用时明确说明原因，不把「探针没连上」
 * 渲染成「这台服务器没有人」。
 */

/** 服务器快照（serverops.status 的 output）。 */
interface ServerOpsStatus {
  server: {
    version: string
    bukkitVersion: string
    motd: string
    onlinePlayers: number
    maxPlayers: number
    onlineMode: boolean
    whitelistEnabled: boolean
    viewDistance: number
    uptimeMs: number
  }
  tick: { tps1: number; tps5: number; tps15: number; mspt: number; available: boolean }
  jvm: { heapUsedMb: number; heapMaxMb: number; threads: number; pid: number; javaVersion: string }
  worlds: Array<{
    name: string
    environment: string
    difficulty: string
    pvp: boolean
    players: number
    loadedChunks: number
    entities: number
    storm: boolean
    thundering: boolean
  }>
  plugins: { total: number }
}

interface PlayerRow {
  name: string
  world: string
  gamemode: string
  op: boolean
  health: number
  ping: number
  level: number
}

interface ConfigFileInfo {
  file: string
  label: string
  relative: string
  applies: string
  note: string
  exists: boolean
}

interface ConfigEntry {
  path: string
  value: string
  kind: string
}

interface ConfigFile extends ConfigFileInfo {
  total: number
  entries: ConfigEntry[]
}

interface Whitelist {
  unresolvedCount?: number
  enabled: boolean
  players: string[]
}

interface WriteReceipt {
  applies?: string
  backup?: string
  created?: boolean
  value?: string
}

/** 一条运行中设置（serverops settings.runtime）。 */
interface RuntimeSetting {
  key: string
  label: string
  value: unknown
  type: 'string' | 'number' | 'boolean' | 'select'
  editable: boolean
  hint: string
  options: string[]
}

interface RuntimeSettings {
  server: RuntimeSetting[]
  worlds: Array<{ world: string; settings: RuntimeSetting[] }>
}

/** 业务回执的统一取用口：`available=false` 时抛出可读错误。 */
async function call<T>(instanceId: number, action: string, payload: Record<string, unknown> = {}): Promise<T> {
  const result = await dispatchBusiness(instanceId, 'serverops', action, JSON.stringify(payload))
  if (!result.available) throw new Error(result.error !== '' ? result.error : '探针业务域不可用')
  return result.output as T
}

/** 写动作：带幂等键与原因，JM 会记审计。 */
async function write<T>(
  instanceId: number,
  action: string,
  payload: Record<string, unknown>,
  reason: string,
): Promise<T> {
  const result = await dispatchBusiness(instanceId, 'serverops', action, JSON.stringify(payload), {
    write: true,
    operationId: newUUID(),
    reason,
  })
  if (!result.available) throw new Error(result.error !== '' ? result.error : '写动作未执行')
  return result.output as T
}

interface PendingPlayerAction {
  action: 'kick' | 'op' | 'deop'
  player: string
}

function playerActionLabel(action: PendingPlayerAction['action']): string {
  if (action === 'kick') return '踢出'
  if (action === 'op') return '设为 OP'
  return '取消 OP'
}

/** destructive 玩家治理走批量确认通道：预览签票据，执行时令牌与风险重新核验。 */
async function writePlayerAction(instanceId: number, input: PendingPlayerAction & { reason: string }): Promise<void> {
  const target = { instanceIds: [instanceId], includeDescendants: false }
  const preview = await previewBusinessBatch({ target, domain: 'serverops', action: 'player.action' })
  const res = await executeBusinessBatch({
    target,
    domain: 'serverops',
    action: 'player.action',
    payload: { action: input.action, player: input.player },
    requestId: newUUID(),
    confirmToken: preview.confirmToken,
    reason: input.reason,
  })
  if (res.succeeded === res.total) return
  const first = res.results[0]
  throw new Error(first?.error || `玩家治理未完成（${first?.status ?? '未知状态'}）`)
}

const CARD = 'rounded-lg border border-border bg-card p-3'

export default function ServerOpsSegment({ instanceId }: { instanceId: number }) {
  const manifest = useQuery({
    queryKey: ['business-manifest', instanceId],
    queryFn: () => fetchBusinessManifest(instanceId),
    enabled: !!instanceId,
    refetchOnMount: 'always',
    retry: false,
    refetchInterval: 30_000,
  })

  // 刚挂载时先核实探针能力，避免沿用同一实例更换服务端前的缓存开始轮询。
  if (!instanceId || manifest.isPending || (!manifest.isFetchedAfterMount && manifest.isFetching)) {
    return <div className="p-4 text-sm text-muted-foreground">正在读取运维能力…</div>
  }
  const result = manifest.data
  const ops = result?.available ? result.output?.domains?.serverops : undefined
  // 聚合成功时，单个域仍可能只返回 error。此时不能套用旧版清单的兼容逻辑。
  const paused = manifest.isError || !ops || typeof ops.error === 'string'

  // 与玩家页保持兼容，只有完整声明才能证明某个动作不受支持。权限仍由服务端校验。
  const actions = ops?.specDeclared === true && ops.actions?.every((a) => typeof a.action === 'string' && a.action.trim() !== '')
    ? new Set(ops.actions.map((a) => a.action))
    : undefined
  const supports = (name: string) => actions === undefined || actions.has(name)
  const canManagePlayers = supports('player.action')
  const missing = [
    !supports('status') && '服务器概览与世界',
    !supports('players') && '在线玩家',
    !supports('whitelist') && '白名单',
    !supports('settings.runtime') && '运行中设置',
    !supports('config.catalog') && '配置文件',
  ].filter(Boolean)

  return (
    <div key={instanceId} className="flex min-h-0 flex-col gap-3 overflow-y-auto p-3">
      {paused && (
        <div className="rounded-lg border p-4 text-sm">
          <p>{manifest.error?.message || result?.error || ops?.error || '探针未提供 serverops 业务域'}</p>
          <Button className="mt-2" variant="outline" onClick={() => void manifest.refetch()}>重试</Button>
        </div>
      )}
      {!paused && missing.length > 0 && (
        <p className="text-xs text-muted-foreground">当前探针不提供{missing.join('、')}。</p>
      )}
      {!paused && supports('status') && <StatusSection instanceId={instanceId} canUpdate={supports('world.update')} />}
      {!paused && supports('players') && (
        // 治理能力发生变化时一并清除已打开的确认框及待执行操作。
        <PlayersSection key={String(canManagePlayers)} instanceId={instanceId} canUpdate={canManagePlayers} />
      )}
      {!paused && supports('whitelist') && <WhitelistSection instanceId={instanceId} canUpdate={supports('whitelist.update')} />}
      {/* 临时失联时停用并隐藏编辑器，保留同一实例的未保存草稿。确认撤回能力后再卸载。 */}
      <fieldset disabled={paused} hidden={paused} className={paused ? 'hidden' : 'contents'}>
        {(paused || supports('settings.runtime')) && (
          <RuntimeSettingsSection instanceId={instanceId} paused={paused} canUpdate={supports('setting.set')} />
        )}
        {(paused || supports('config.catalog')) && (
          <details className={CARD}>
            <summary className="cursor-pointer text-sm font-medium">配置文件（重启生效）</summary>
            <div className="mt-3">
              <ConfigSection
                instanceId={instanceId}
                paused={paused}
                canRead={supports('config.read')}
                canSet={supports('config.set')}
                canUnset={supports('config.unset')}
              />
            </div>
          </details>
        )}
      </fieldset>
    </div>
  )
}

interface SectionProps {
  instanceId: number
  canUpdate: boolean
}

function useReloadServerOps(instanceId: number) {
  const client = useQueryClient()
  return () => {
    void client.invalidateQueries({ queryKey: ['serverops-status', instanceId] })
    void client.invalidateQueries({ queryKey: ['serverops-players', instanceId] })
    void client.invalidateQueries({ queryKey: ['serverops-whitelist', instanceId] })
    void client.invalidateQueries({ queryKey: ['serverops-config', instanceId] })
  }
}

function StatusSection({ instanceId, canUpdate }: SectionProps) {
  const reload = useReloadServerOps(instanceId)
  const status = useQuery({
    queryKey: ['serverops-status', instanceId],
    queryFn: () => call<ServerOpsStatus>(instanceId, 'status'),
    enabled: !!instanceId,
    refetchInterval: 15_000,
  })
  const worldAction = useMutation({
    mutationFn: async (input: { world: string; body: Record<string, unknown> }) =>
      write(instanceId, 'world.update', { world: input.world, ...input.body }, 'JM 控制台调整世界参数'),
    onSuccess: () => {
      toast.success('世界参数已调整')
      reload()
    },
    onError: (error: Error) => toast.error(error.message),
  })

  if (status.isLoading) {
    return <div className="p-4 text-sm text-muted-foreground">正在读取 serverops 状态…</div>
  }

  if (status.isError) {
    return (
      <div className="m-3 rounded-lg border border-destructive/40 bg-destructive/10 p-4 text-sm">
        <div className="font-medium text-destructive">服务器概览暂不可用</div>
        <p className="mt-1 text-muted-foreground">
          {(status.error as Error).message}
        </p>
        <p className="mt-2 text-xs text-muted-foreground">
          常见原因：实例未运行、ServerProbe 未连入 Worker、探针版本不含 serverops 模块。业务掌控台页签里能看到域状态与探针连接情况。
        </p>
        <button type="button" className="mt-3 rounded border px-2 py-1 text-xs" onClick={() => void status.refetch()}>
          重试
        </button>
      </div>
    )
  }

  const data = status.data
  if (data === undefined) return null
  const tps = tickValue(data.tick.tps1)
  const mspt = tickValue(data.tick.mspt)

  return (
    <>
      <div className="grid grid-cols-2 gap-2 xl:grid-cols-4">
        <Stat label="在线玩家" value={`${data.server.onlinePlayers}`} unit={`/ ${data.server.maxPlayers}`} />
        <Stat
          label="TPS (1m)"
          value={tps?.toFixed(2) ?? '不可用'}
          tone={tps === null ? undefined : tps >= 19 ? 'text-status-success' : tps >= 15 ? 'text-amber-600' : 'text-destructive'}
        />
        <Stat label="MSPT" value={mspt?.toFixed(2) ?? '不可用'} unit={mspt === null ? undefined : 'ms'} />
        <Stat label="堆内存" value={`${data.jvm.heapUsedMb}`} unit={`/ ${data.jvm.heapMaxMb} MB`} />
      </div>

      <section className={CARD}>
        <h4 className="text-sm font-medium">服务器</h4>
        <p className="mt-1 text-xs text-muted-foreground">
          {data.server.version} · Bukkit {data.server.bukkitVersion} · Java {data.jvm.javaVersion} · PID {data.jvm.pid}
        </p>
        <p className="text-xs text-muted-foreground">
          MOTD：{data.server.motd === '' ? '未设置' : data.server.motd} · 正版验证{data.server.onlineMode ? '开启' : '关闭'} · 视距{' '}
          {data.server.viewDistance} · 插件 {data.plugins.total} 个
        </p>
      </section>

      <section className={CARD}>
        <h4 className="text-sm font-medium">世界</h4>
        <div className="mt-2 grid grid-cols-1 gap-2 md:grid-cols-2 xl:grid-cols-3">
          {data.worlds.map((world) => (
            <div key={world.name} className="rounded-lg border p-2">
              <div className="flex items-center justify-between">
                <span className="text-sm font-medium">{world.name}</span>
                <span className="text-xs text-muted-foreground">
                  {world.players} 人 · {world.difficulty}
                </span>
              </div>
              <div className="mt-1 text-xs text-muted-foreground">
                {world.environment} · PVP {world.pvp ? '开' : '关'} · {world.thundering ? '雷雨' : world.storm ? '雨' : '晴'} ·{' '}
                {world.entities} 实体
              </div>
              {canUpdate && (
                <div className="mt-2 flex flex-wrap gap-1">
                  <MiniButton onClick={() => worldAction.mutate({ world: world.name, body: { time: 'day' } })}>白天</MiniButton>
                  <MiniButton onClick={() => worldAction.mutate({ world: world.name, body: { time: 'night' } })}>夜晚</MiniButton>
                  <MiniButton onClick={() => worldAction.mutate({ world: world.name, body: { weather: 'clear' } })}>晴天</MiniButton>
                  <MiniButton onClick={() => worldAction.mutate({ world: world.name, body: { weather: 'thunder' } })}>雷雨</MiniButton>
                </div>
              )}
            </div>
          ))}
        </div>
      </section>
    </>
  )
}

function PlayersSection({ instanceId, canUpdate }: SectionProps) {
  const reload = useReloadServerOps(instanceId)
  const players = useQuery({
    queryKey: ['serverops-players', instanceId],
    queryFn: () => call<{ total: number; max: number; players: PlayerRow[] }>(instanceId, 'players'),
    enabled: !!instanceId,
    refetchInterval: 15_000,
  })
  const [pendingPlayerAction, setPendingPlayerAction] = useState<PendingPlayerAction | null>(null)
  const [playerActionReason, setPlayerActionReason] = useState('')
  const action = useMutation({
    mutationFn: async (input: PendingPlayerAction & { reason: string }) => writePlayerAction(instanceId, input),
    onSuccess: () => {
      toast.success('操作已下发')
      setPendingPlayerAction(null)
      setPlayerActionReason('')
      reload()
    },
    onError: (error: Error) => toast.error(error.message),
  })

  if (players.isPending) return <div className="text-xs text-muted-foreground">正在读取在线玩家…</div>
  if (players.isError) return <div className="text-xs text-destructive">{players.error.message}</div>

  return (
    <>
      <section>
        <div className="flex items-center justify-between pb-1">
          <h4 className="text-sm font-medium">在线玩家</h4>
          <span className="text-xs text-muted-foreground">
            {players.data.total} / {players.data.max}
          </span>
        </div>
        {players.data.players.length === 0 ? (
          <div className="rounded-lg border border-dashed p-3 text-xs text-muted-foreground">当前没有玩家在线</div>
        ) : (
          <div className="grid grid-cols-1 gap-2 md:grid-cols-2 xl:grid-cols-3">
            {players.data.players.map((player) => (
              <div key={`${player.name}-${player.world}`} className="rounded-lg border p-2">
                <div className="flex items-center justify-between">
                  <div className="truncate text-sm font-medium">{player.name}</div>
                  <span className={player.ping < 120 ? 'text-xs text-status-success' : 'text-xs text-amber-600'}>
                    {player.ping} ms
                  </span>
                </div>
                <div className="mt-1 text-xs text-muted-foreground">
                  {player.world} · {player.gamemode} · Lv {player.level} · ❤ {player.health.toFixed(1)}
                  {player.op ? ' · OP' : ''}
                </div>
                {canUpdate && (
                  <div className="mt-2 flex gap-2">
                    <button
                      type="button"
                      className="rounded border px-2 py-0.5 text-xs hover:bg-accent"
                      disabled={action.isPending}
                      onClick={() => setPendingPlayerAction({ action: 'kick', player: player.name })}
                    >
                      踢出
                    </button>
                    <button
                      type="button"
                      className="rounded border px-2 py-0.5 text-xs hover:bg-accent"
                      disabled={action.isPending}
                      onClick={() => setPendingPlayerAction({ action: player.op ? 'deop' : 'op', player: player.name })}
                    >
                      {player.op ? '取消 OP' : '设为 OP'}
                    </button>
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </section>

      <Dialog
        open={pendingPlayerAction !== null}
        onOpenChange={(open) => {
          if (!open && !action.isPending) {
            setPendingPlayerAction(null)
            setPlayerActionReason('')
          }
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>确认玩家治理操作</DialogTitle>
            <DialogDescription>
              {pendingPlayerAction
                ? `将对 ${pendingPlayerAction.player} 执行「${playerActionLabel(pendingPlayerAction.action)}」。该操作属于 destructive 级，执行前会由服务端重新评估风险。`
                : ''}
            </DialogDescription>
          </DialogHeader>
          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-xs font-medium text-muted-foreground">操作原因（必填）</span>
            <Input
              value={playerActionReason}
              onChange={(event) => setPlayerActionReason(event.currentTarget.value)}
              placeholder="例如：玩家违规，已核对在线名单"
              disabled={action.isPending}
            />
          </label>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={action.isPending}
              onClick={() => {
                setPendingPlayerAction(null)
                setPlayerActionReason('')
              }}
            >
              取消
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={pendingPlayerAction === null || playerActionReason.trim() === '' || action.isPending}
              onClick={() => {
                if (pendingPlayerAction) {
                  action.mutate({ ...pendingPlayerAction, reason: playerActionReason.trim() })
                }
              }}
            >
              {action.isPending ? '执行中…' : '确认执行'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}

function WhitelistSection({ instanceId, canUpdate }: SectionProps) {
  const { t } = useTranslation()
  const reload = useReloadServerOps(instanceId)
  const whitelist = useQuery({
    queryKey: ['serverops-whitelist', instanceId],
    queryFn: () => call<Whitelist>(instanceId, 'whitelist'),
    enabled: !!instanceId,
  })

  const whitelistAction = useMutation({
    mutationFn: async (input: { action: string; player?: string }) =>
      write(instanceId, 'whitelist.update', input, 'JM 控制台调整白名单'),
    onSuccess: () => {
      toast.success('白名单已更新')
      reload()
    },
    onError: (error: Error) => toast.error(error.message),
  })

  if (whitelist.isPending) return <div className="text-xs text-muted-foreground">正在读取白名单…</div>
  if (whitelist.isError) return <div className="text-xs text-destructive">{whitelist.error.message}</div>

  return (
    <section className={CARD}>
      <div className="flex items-center justify-between">
        <h4 className="text-sm font-medium">白名单</h4>
        <span className={whitelist.data.enabled ? 'text-xs text-status-success' : 'text-xs text-muted-foreground'}>
          {whitelist.data.enabled ? '已开启' : '已关闭'}
        </span>
      </div>
      <div className="mt-2 flex flex-wrap gap-1">
        {canUpdate && (
          <>
            <MiniButton onClick={() => whitelistAction.mutate({ action: 'enable' })}>开启</MiniButton>
            <MiniButton onClick={() => whitelistAction.mutate({ action: 'disable' })}>关闭</MiniButton>
          </>
        )}
        {whitelist.data.players.map((name) => canUpdate ? (
          <button
            key={name}
            type="button"
            className="rounded-full border px-2 py-0.5 text-xs hover:bg-accent"
            title="点击移除"
            onClick={() => whitelistAction.mutate({ action: 'remove', player: name })}
          >
            {name} ×
          </button>
        ) : <span key={name} className="text-xs">{name}</span>)}
        {!!whitelist.data.unresolvedCount && (
          <span role="status" className="text-xs text-status-warning">{t('players.whitelistUnresolved', { count: whitelist.data.unresolvedCount })}</span>
        )}
        {!whitelist.data.unresolvedCount && whitelist.data.players.length === 0 && (
          <span className="text-xs text-muted-foreground">名单为空</span>
        )}
      </div>
    </section>
  )
}

function Stat({ label, value, unit, tone }: { label: string; value: string; unit?: string; tone?: string }) {
  return (
    <div className="rounded-lg border bg-card p-3">
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className={`mt-1 text-lg font-semibold ${tone ?? ''}`}>
        {value}
        {unit !== undefined && <span className="ml-1 text-xs font-normal text-muted-foreground">{unit}</span>}
      </div>
    </div>
  )
}

function MiniButton({ children, onClick }: { children: ReactNode; onClick: () => void }) {
  return (
    <button type="button" className="rounded border px-2 py-0.5 text-xs hover:bg-accent" onClick={onClick}>
      {children}
    </button>
  )
}

/** 运行中设置（内存里正在生效的值，改完立即生效）。 */
function RuntimeSettingsSection({ instanceId, canUpdate, paused }: SectionProps & { paused: boolean }) {
  const client = useQueryClient()
  const settings = useQuery({
    queryKey: ['serverops-settings', instanceId],
    queryFn: () => call<RuntimeSettings>(instanceId, 'settings.runtime'),
    enabled: !paused,
  })
  // 编辑器保留挂载时，enabled 只能阻止新查询，已排队的重试需要显式取消。
  useEffect(() => {
    if (paused) void client.cancelQueries({ queryKey: ['serverops-settings', instanceId] })
  }, [client, instanceId, paused])

  const save = useMutation({
    mutationFn: async (input: { key: string; value: unknown }) =>
      write<Record<string, unknown>>(instanceId, 'setting.set', input, 'JM 控制台修改运行中设置'),
    onSuccess: () => {
      toast.success('已生效')
      void client.invalidateQueries({ queryKey: ['serverops-settings', instanceId] })
      void client.invalidateQueries({ queryKey: ['serverops-status', instanceId] })
    },
    onError: (error: Error) => toast.error(error.message),
  })

  if (settings.isLoading) return <div className="text-xs text-muted-foreground">正在读取运行中设置…</div>
  if (settings.isError) return <div className="text-xs text-destructive">{(settings.error as Error).message}</div>
  const data = settings.data
  if (data === undefined) return null

  return (
    <section className={CARD}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="text-sm font-medium">运行中设置</h4>
        <span className="text-xs text-muted-foreground">内存里正在生效的值；标「不可改」的需要改启动参数或配置文件后重启</span>
      </div>

      <div className="mt-3 grid grid-cols-1 gap-2 md:grid-cols-2">
        {data.server.map((setting) => (
          <RuntimeSettingRow
            key={`${setting.key}:${String(setting.value ?? '')}`}
            setting={setting}
            canUpdate={canUpdate}
            busy={save.isPending}
            onSave={(value) => save.mutate({ key: setting.key, value })}
          />
        ))}
      </div>

      {data.worlds.map((world) => (
        <details key={world.world} className="mt-3 rounded border p-2" open>
          <summary className="cursor-pointer text-xs font-medium">
            世界 · {world.world}（{world.settings.length} 项）
          </summary>
          <div className="mt-2 grid grid-cols-1 gap-2 md:grid-cols-2 xl:grid-cols-3">
            {world.settings.map((setting) => (
              <RuntimeSettingRow
                key={`${world.world}:${setting.key}:${String(setting.value ?? '')}`}
                setting={setting}
                canUpdate={canUpdate}
                busy={save.isPending}
                onSave={(value) => save.mutate({ key: setting.key, value })}
              />
            ))}
          </div>
        </details>
      ))}
    </section>
  )
}

function RuntimeSettingRow({
  setting,
  canUpdate,
  busy,
  onSave,
}: {
  setting: RuntimeSetting
  canUpdate: boolean
  busy: boolean
  onSave: (value: unknown) => void
}) {
  const [draft, setDraft] = useState(String(setting.value ?? ''))

  if (!canUpdate || !setting.editable) {
    return (
      <div className="flex items-center justify-between gap-2 rounded border px-2 py-1">
        <span className="truncate text-xs text-muted-foreground" title={setting.hint}>
          {setting.label}
        </span>
        <span className="flex items-center gap-1 text-xs">
          {String(setting.value ?? '—')}
          <span className="rounded bg-muted px-1 text-[10px] text-muted-foreground">不可改</span>
        </span>
      </div>
    )
  }

  if (setting.type === 'boolean') {
    return (
      <div className="flex items-center justify-between gap-2 rounded border px-2 py-1">
        <span className="text-xs text-muted-foreground" title={setting.hint}>
          {setting.label}
        </span>
        <Checkbox
          checked={setting.value === true}
          disabled={busy}
          onCheckedChange={(v) => onSave(v === true)}
          aria-label={setting.label}
        />
      </div>
    )
  }

  if (setting.type === 'select') {
    return (
      <div className="flex items-center justify-between gap-2 rounded border px-2 py-1">
        <span className="text-xs text-muted-foreground" title={setting.hint}>
          {setting.label}
        </span>
        <NativeSelect
          className="w-auto text-xs"
          size="sm"
          value={String(setting.value ?? '')}
          disabled={busy}
          onChange={(event) => onSave(event.target.value)}
          aria-label={setting.label}
        >
          {setting.options.map((option) => (
            <option key={option} value={option}>
              {option}
            </option>
          ))}
        </NativeSelect>
      </div>
    )
  }

  return (
    <div className="flex items-center gap-2 rounded border px-2 py-1">
      <span className="w-28 shrink-0 truncate text-xs text-muted-foreground" title={setting.hint}>
        {setting.label}
      </span>
      <input
        className="min-w-0 flex-1 rounded border bg-transparent px-1 text-xs"
        value={draft}
        disabled={busy}
        onChange={(event) => setDraft(event.currentTarget.value)}
        aria-label={setting.label}
      />
      <button
        type="button"
        className="rounded border px-1 text-xs hover:bg-accent"
        disabled={busy || draft === String(setting.value ?? '')}
        onClick={() => onSave(draft)}
      >
        保存
      </button>
    </div>
  )
}

/** 配置文件逐项编辑（增删改查）。 */
function ConfigSection({ instanceId, paused, canRead, canSet, canUnset }: {
  paused: boolean
  instanceId: number
  canRead: boolean
  canSet: boolean
  canUnset: boolean
}) {
  const client = useQueryClient()
  const catalog = useQuery({
    queryKey: ['serverops-config-catalog', instanceId],
    queryFn: () => call<{ files: ConfigFileInfo[] }>(instanceId, 'config.catalog'),
    enabled: !paused,
  })
  const [active, setActive] = useState<string | null>(null)
  const files = catalog.data?.files ?? []

  const config = useQuery({
    queryKey: ['serverops-config', instanceId, active],
    queryFn: () => call<ConfigFile>(instanceId, 'config.read', { file: active }),
    enabled: !paused && canRead && active !== null,
  })
  useEffect(() => {
    if (paused) void client.cancelQueries({ queryKey: ['serverops-config-catalog', instanceId] })
    if (paused || !canRead) void client.cancelQueries({ queryKey: ['serverops-config', instanceId] })
  }, [client, instanceId, paused, canRead])

  const save = useMutation({
    mutationFn: async (input: { key: string; value: string }) =>
      write<WriteReceipt>(
        instanceId,
        'config.set',
        { file: active, key: input.key, value: input.value },
        'JM 控制台修改服务器配置',
      ),
    onSuccess: (receipt) => {
      toast.success(`已写入（${receipt.applies === 'restart' ? '重启生效' : '即时生效'}，备份 ${receipt.backup ?? '—'}）`)
      void client.invalidateQueries({ queryKey: ['serverops-config', instanceId, active] })
    },
    onError: (error: Error) => toast.error(error.message),
  })

  const remove = useMutation({
    mutationFn: async (key: string) =>
      write<WriteReceipt>(instanceId, 'config.unset', { file: active, key }, 'JM 控制台删除服务器配置项'),
    onSuccess: () => {
      toast.success('已删除（已留备份）')
      void client.invalidateQueries({ queryKey: ['serverops-config', instanceId, active] })
    },
    onError: (error: Error) => toast.error(error.message),
  })

  return (
    <section className={CARD}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="text-sm font-medium">配置文件（Spigot / Paper / Bukkit）</h4>
        {(canSet || canUnset) && canRead && (
          <span className="text-xs text-muted-foreground">写前自动备份，重启后生效</span>
        )}
      </div>

      {catalog.isError && <div className="mt-2 text-xs text-destructive">{(catalog.error as Error).message}</div>}

      <div className="mt-2 flex flex-wrap gap-1">
        {files.map((file) => (
          <button
            key={file.file}
            type="button"
            disabled={!file.exists || !canRead}
            className={`rounded border px-2 py-0.5 text-xs transition-colors ${
              active === file.file ? 'bg-primary text-primary-foreground' : 'hover:bg-accent'
            } ${file.exists ? '' : 'opacity-50'}`}
            onClick={() => setActive(file.file)}
            title={!canRead ? '探针未提供配置读取能力' : file.exists ? file.note : '文件不存在'}
          >
            {file.label}
          </button>
        ))}
        {catalog.isSuccess && files.length === 0 && <span className="text-xs text-muted-foreground">没有可管理的配置文件</span>}
      </div>

      {canRead && active !== null && (
        <div className="mt-3">
          {config.isLoading && <div className="text-xs text-muted-foreground">正在读取 {active}…</div>}
          {config.isError && <div className="text-xs text-destructive">{(config.error as Error).message}</div>}
          {config.data !== undefined && (
            <>
              <div className="pb-1 text-xs text-muted-foreground">
                {config.data.relative} · {config.data.total} 项{canSet && ' · 修改后点保存'}
              </div>
              <div className="max-h-72 space-y-1 overflow-y-auto pr-1">
                {config.data.entries.map((entry) => (
                  <ConfigRow
                    key={`${entry.path}:${entry.value}`}
                    entry={entry}
                    saving={save.isPending}
                    onSave={canSet ? (value) => save.mutate({ key: entry.path, value }) : undefined}
                    onRemove={canUnset ? () => {
                      if (window.confirm(`删除 ${entry.path}？会先写备份。`)) remove.mutate(entry.path)
                    } : undefined}
                  />
                ))}
              </div>
            </>
          )}
        </div>
      )}
    </section>
  )
}

function ConfigRow({
  entry,
  saving,
  onSave,
  onRemove,
}: {
  entry: ConfigEntry
  saving: boolean
  onSave?: (value: string) => void
  onRemove?: () => void
}) {
  const [draft, setDraft] = useState(entry.value)

  return (
    <div className="flex items-center gap-2">
      <span className="w-64 shrink-0 truncate text-xs text-muted-foreground" title={entry.path}>
        {entry.path}
      </span>
      <input
        className="min-w-0 flex-1 rounded border bg-transparent px-2 py-0.5 text-xs"
        readOnly={!onSave}
        value={onSave ? draft : entry.value}
        onChange={(event) => setDraft(event.currentTarget.value)}
        aria-label={`${entry.path} 的值`}
      />
      {onSave && (
        <button
          type="button"
          className="rounded border px-2 py-0.5 text-xs hover:bg-accent"
          disabled={saving || draft === entry.value}
          onClick={() => onSave(draft)}
        >
          保存
        </button>
      )}
      {onRemove && (
        <button type="button" className="rounded border px-2 py-0.5 text-xs hover:bg-accent" onClick={onRemove}>
          删除
        </button>
      )}
    </div>
  )
}
