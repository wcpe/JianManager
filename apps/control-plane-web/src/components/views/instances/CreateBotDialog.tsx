import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { BehaviorFields } from '@/components/views/bots/BehaviorFields'
import { normalizedTarget, validTarget } from '@/lib/bots/bot-control'
import type { useBotEntry } from '@/lib/bot-load/use-bot-entry'
import { customEndpoint, targetGate } from '@/lib/bot-load/target-gate'
import { TargetNotice } from '@/components/bot-load/TargetNotice'
import { BotEntry } from '@/components/bot-load/BotEntry'
import { useState, type FormEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { FieldLabel, FieldError } from '@jianmanager/ui/components/field-label'
import { validateRequired, validateHost, validatePort, validateFields, hasErrors } from '@/lib/shared/form-validation'

/** 创建结果：成功；或「创建成功但委托 Worker 失败」（需留在弹窗内显示可操作原因）。 */
export type CreateBotOutcome = { ok: true } | { ok: false; error: string }

/** 
 * 控制台 Bot 段「新建 Bot」对话框。
 * 实例 id 由当前工作区实例预填（不可改），连接地址用「所在节点 host + 默认端口」预填且可改。
 *
 * 受控视图：不取数、不发请求——归属实例名与建议连接地址由外壳算好注入
 * （它们要查实例与节点），创建经 `onCreate` 上报。
 *
 * 创建结果的**两段语义**留在视图内：真机上出现过「Bot 已创建、但委托 Worker 失败」，
 * 若一律关窗就会留下一个永远 pending 的 Bot（两侧零反馈）。故 `onCreate` 用 `ok:false`
 * 区分这种情形，视图据此留在弹窗内显示原因而非静默关闭。
 */
/** 实例选择器插槽参数（无预设实例的场景，如全局 Bot 管理页）。 */
export interface CreateBotInstancePickerArgs {
  value: number | null
  /** 选中实例时一并回传其 serverPort，用于自动填充端口。 */
  onChange: (id: number | null, inst?: { nodeId?: number; serverPort?: number }) => void
}

export interface CreateBotDialogProps {
  targetStatus?: string
  entry?: ReturnType<typeof useBotEntry>
  open: boolean
  onOpenChange: (open: boolean) => void
  /** 归属实例的展示名（只读展示）；提供 `renderInstancePicker` 时忽略。 */
  instanceName?: string
  /** 建议的连接地址（外壳按节点 host 与实例端口算出）。 */
  suggestedServer: string
  /** 建议的端口。 */
  suggestedPort: number
  /** 创建在途。 */
  creating?: boolean
  /** 创建 Bot。 */
  onCreate: (payload: {
    name: string
    server: string
    port: number
    auth: string
    behavior: string
    version?: string
    proxyId?: number
    proxyAlias?: string
    target?: string
  }) => Promise<CreateBotOutcome>
  /** 
   * 实例选择器插槽：提供时替代只读实例名（全局 Bot 管理页需先选实例）。
   * 千级实例须走服务端搜索，故由外壳注入。
   */
  renderInstancePicker?: (args: CreateBotInstancePickerArgs) => ReactNode
  /** 插槽场景下实例是否已选（参与必填校验）。 */
  instanceSelected?: boolean
  /** 插槽场景下的当前实例 id（受控，由外壳持有）。 */
  instanceId?: number | null
  /** 插槽选中实例时回调（外壳据此更新实例 id 与建议连接地址）。 */
  onInstancePick?: (id: number | null, inst?: { nodeId?: number; serverPort?: number }) => void
}

export default function CreateBotDialog({
  entry,
  open,
  onOpenChange,
  instanceName,
  targetStatus,
  suggestedServer,
  suggestedPort,
  creating = false,
  onCreate,
  renderInstancePicker,
  instanceSelected = true,
  instanceId = null,
  onInstancePick,
}: CreateBotDialogProps) {
  const { t } = useTranslation()

  const [name, setName] = useState('')
  const [target, setTarget] = useState('')
  const [version, setVersion] = useState('')
  const [auth, setAuth] = useState('offline')
  const [behavior, setBehavior] = useState('idle')
  const [error, setError] = useState('')
  // server/port 用户覆盖值：null 表示未改，跟随建议值显示（避免在 effect 里同步 props）
  const [serverOverride, setServerOverride] = useState<string | null>(null)
  const [portOverride, setPortOverride] = useState<string | null>(null)

  const wrongNode = !!entry?.route?.localNodeId && entry.route.localNodeId !== entry.route.backendNodeId
  const server = entry?.proxyId ? entry.route?.server ?? '' : serverOverride ?? suggestedServer
  const port = entry?.proxyId ? String(entry.route?.port ?? '') : portOverride ?? String(suggestedPort)

  const errors = validateFields(
    { name, server, port },
    {
      name: [validateRequired],
      server: [validateRequired, validateHost],
      port: [validateRequired, validatePort],
    },
  )

  const gate = targetGate(targetStatus, !entry?.proxyId && customEndpoint(server, Number(port), suggestedServer, suggestedPort))
  const disabled = creating || (!!entry && (gate === 'blocked' || gate === 'unknown')) || wrongNode || entry?.blocked || !instanceSelected || hasErrors(errors)
    || !validTarget(behavior, target) || !/^[a-zA-Z0-9_]{1,16}$/.test(name)

  const resetForm = () => {
    setName('')
    setTarget('')
    setVersion('')
    setAuth('offline')
    entry?.select(null)
    setBehavior('idle')
    setError('')
    setServerOverride(null)
    setPortOverride(null)
  }

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault()
    if (disabled) return
    setError('')
    const outcome = await onCreate({
      name, server, port: Number(port), auth: entry?.proxyId ? 'offline' : auth, behavior,
      target: normalizedTarget(behavior, target) || undefined,
      version: version.trim() || undefined, proxyId: entry?.route?.proxyId, proxyAlias: entry?.route?.alias,
    })
    if (!outcome.ok) {
      // 创建成功但委托失败：留在弹窗内显示可操作原因，不静默关窗。
      setError(outcome.error)
      return
    }
    onOpenChange(false)
    resetForm()
  }

  return (
    <Dialog open={open} onOpenChange={value => {
      if (creating) return
      if (!value) resetForm()
      onOpenChange(value)
    }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-md`}>
        <DialogHeader>
          <DialogTitle>{t('bots.createBot')}</DialogTitle>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="flex min-h-0 flex-1 flex-col">
          <ScrollableDialogBody className="space-y-3 py-1">
            {error && (
              <div className="p-2 text-sm text-destructive bg-destructive/10 rounded">{error}</div>
            )}

            <div className="space-y-1">
              <FieldLabel required={!!renderInstancePicker}>{t('bots.instance')}</FieldLabel>
              {renderInstancePicker ? (
                renderInstancePicker({
                  value: instanceId,
                  onChange: (id, inst) => {
                    setVersion('')
                    setAuth('offline')
                    setServerOverride(null)
                    setPortOverride(null)
                    setError('')
                    entry?.select(null)
                    onInstancePick?.(id, inst)
                  },
                })
              ) : (
                <Input value={instanceName ?? ''} disabled readOnly />
              )}
              {renderInstancePicker && !instanceSelected && (
                <FieldError error={t('validation.required')} />
              )}
            </div>

            <div className="space-y-1">
              <FieldLabel required>{t('bots.name')}</FieldLabel>
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                aria-label={t('bots.name')}
                maxLength={16}
                placeholder="GuardBot"
                aria-invalid={!!errors.name}
              />
              <FieldError error={errors.name || (name && !/^[a-zA-Z0-9_]{1,16}$/.test(name) ? t('botControl.invalidName') : undefined)} />
            </div>

            {!!instanceId && entry && <TargetNotice gate={gate} />}
            {instanceId && entry && <BotEntry entry={entry} disabled={creating} onChange={() => setError('')} />}
            {wrongNode && <p role="alert" className="text-sm text-destructive">{t('botPath.wrongNode')}</p>}
            <div className="grid grid-cols-3 gap-3">
              <div className="col-span-2 space-y-1">
                <FieldLabel required>{t('bots.serverAddr')}</FieldLabel>
                <Input
                  readOnly={!!entry?.proxyId}
                  value={server}
                  onChange={(e) => setServerOverride(e.target.value)}
                  placeholder="mc.example.com"
                  aria-invalid={!!errors.server}
                />
                <FieldError error={errors.server} />
              </div>
              <div className="space-y-1">
                <FieldLabel required>{t('bots.port')}</FieldLabel>
                <Input
                  readOnly={!!entry?.proxyId}
                  value={port}
                  onChange={(e) => setPortOverride(e.target.value)}
                  type="number"
                  aria-invalid={!!errors.port}
                />
                <FieldError error={errors.port} />
              </div>
            </div>

            <div className="grid grid-cols-2 gap-3 text-sm">
              <label className="space-y-1">{t('botsLoad.mcVersion')}
                <Input value={version} placeholder="1.20.1" maxLength={32} onChange={e => setVersion(e.target.value)} />
              </label>
              <div className="space-y-1">
                <span>{t('bots.authMethod')}</span>
                <Select value={entry?.proxyId ? 'offline' : auth} disabled={!!entry?.proxyId} onValueChange={setAuth}>
                  <SelectTrigger className="w-full" aria-label={t('bots.authMethod')}><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="offline">{t('bots.offline')}</SelectItem>
                    <SelectItem value="online">{t('botControl.onlineAuth')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className="space-y-1">
              <FieldLabel>{t('bots.initialBehavior')}</FieldLabel>
              <BehaviorFields behavior={behavior} target={target} onChange={setBehavior} onTarget={setTarget} />
            </div>
          </ScrollableDialogBody>

          <DialogFooter className="pt-4">
            <Button
              type="button"
              variant="outline"
              disabled={creating}
              onClick={() => {
                onOpenChange(false)
                resetForm()
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={disabled}>
              {creating ? t('common.creating') : t('common.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
