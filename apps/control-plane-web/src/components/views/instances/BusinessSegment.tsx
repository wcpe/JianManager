import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { newUUID } from '@/lib/shared/uuid'
import { ArrowUp, Boxes, Loader2, Play, ShieldAlert } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import { RefreshButton } from '@jianmanager/ui/components/refresh-button'
import { Input } from '@jianmanager/ui/components/input'
import { Panel } from '@jianmanager/ui/components/panel'
import { cn } from '@jianmanager/ui'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import type { BusinessAction, BusinessResult } from '@/lib/console/business'
import { buildBusinessPayload, isWriteAction } from '@/lib/console/business-actions'

/** 
 * 业务掌控台（JBIS）。
 *
 * manifest 驱动：取探针汇总的业务能力清单动态渲染域 / 动作（不硬编码具体插件），按动作 args 渲染表单，
 * 经 `POST /business` 下发 `domain.action` + payload，透传展示结果。探针未连 / 无业务 Provider 优雅降级。
 * 视觉为靛蓝圆角范式：统一 {@link Panel} 原语、语义图标块、写动作走语义危险色。
 *
 * 布局为分栏：左右 50:50 —— 本页签两侧都是工作区，不同于本批其他页签的
 * 62:38「列表 + 详情」。原先是 `minmax(13rem,17rem)_1fr`：清单被钉死在 272px 只能排成
 * 一条细长单列（域多时纵向拖很远），而下发面板拿着 1600px 去放几个 8 行高的输入框。
 * 均分后清单按域横向铺开（`sm:grid-cols-2`），返回 JSON 也拿到够用的宽度。
 *
 * 注：本页签只渲染能力清单 + 下发面板，不含任何具体业务域的特判（后 JM 不理解业务语义）。
 *
 * 受控视图：不取数——manifest 探测态与域清单由外壳注入，下发经回调上报。
 * 表单状态、写动作二次确认、入参还原与结果展示留在视图内。
 */
export interface BusinessSegmentProps {
  /** manifest 探测中。 */
  manifestLoading?: boolean
  /** manifest 刷新中。 */
  manifestRefreshing?: boolean
  /** 能力是否可用（外壳按 manifest 判定）。 */
  available: boolean
  /** 域 → 动作定义（外壳从 manifest 取出）。 */
  domains: Record<string, { actions?: BusinessAction[] }>
  /** 不可用时的原因文案。 */
  manifestError?: string
  /** 刷新能力清单。 */
  onRefreshManifest: () => void
  /** 下发业务动作（外壳发 POST /business）。失败请抛错，视图取服务端 message 提示。 */
  onDispatch: (payload: {
    domain: string
    action: string
    payload: string
    write: boolean
    operationId: string
    reason?: string
    /** 操作者确认时看到的预览所签发的票据;服务端校验目标与风险绑定,评估漂移即拒绝。 */
    confirmToken?: string
    /** 与票据同源的 requiresReason 标记,供执行链做执行前拦截而不必另取新评估。 */
    previewRequiresReason?: boolean
  }) => Promise<BusinessResult>
  /**
   * 写动作确认前的风险预览(单实例批量通道)。提供时,确认弹窗会先展示服务端裁决的
   * 风险等级——操作者不得在不知情的状态下确认高危写。
   */
  onPreviewWrite?: (input: { domain: string; action: string }) => Promise<{
    level: string
    requiresConfirmation?: boolean
    requiresReason?: boolean
    /** 预览签发的确认票据;执行必须复用它——操作者确认的就是这份评估,不得换成执行期另取的新评估。 */
    confirmToken?: string
  }>
}

export default function BusinessSegment({
  manifestLoading = false,
  manifestRefreshing = false,
  available,
  domains,
  manifestError,
  onRefreshManifest,
  onDispatch,
  onPreviewWrite,
}: BusinessSegmentProps) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<{ domain: string; action: BusinessAction } | null>(null)
  const [args, setArgs] = useState<Record<string, string>>({})
  const [reason, setReason] = useState('')
  const [result, setResult] = useState<BusinessResult | null>(null)
  const [dispatching, setDispatching] = useState(false)
  const [dispatchError, setDispatchError] = useState('')
  const dispatchPanel = useRef<HTMLDivElement>(null)
  const activeButton = useRef<HTMLButtonElement>(null)
  const [previewing, setPreviewing] = useState(false)
  const busy = previewing || dispatching

  // 上下排布时，选择清单前几项后仍要直接看到表单。返回入口保留原来的焦点位置。
  useEffect(() => {
    if (!selected || window.matchMedia?.('(min-width: 1280px)').matches) return
    dispatchPanel.current?.scrollIntoView?.({ block: 'start' })
  }, [selected, result, dispatchError])
  // 写动作二次确认弹窗；非 null 时展示，确认后才真正下发。
  const [confirmOpen, setConfirmOpen] = useState(false)
  // 幂等键按「逻辑操作」持有：收到服务端终态（无论成败）后轮换；网络层丢响应时保留，
  // 这样人工重试复用同一 requestId，服务端幂等去重，不会把已生效的写再执行一遍。
  const operationIdRef = useRef(newUUID())
  // 上次实际下发内容的规范化快照：幂等键轮换按「内容是否真变」在下发时判定——
  // 输入处即时轮换会把排版/空白差异放大成新操作（重复执行已生效的写），
  // 而只按结果轮换又会让改参后的新操作被服务端同键拒绝、永远发不出去。
  const lastPayloadKeyRef = useRef<string | null>(null)

  // 确认弹窗展示的服务端风险等级与票据；null 表示尚未预览/预览失败。
  // 票据必须随确认一路带到执行:操作者认可的是这份评估,执行期重新预览的评估未经确认不得使用。
  const [writeRisk, setWriteRisk] = useState<{ level: string; confirmToken?: string; requiresReason?: boolean } | null>(null)


  const domainEntries = Object.entries(domains)
  const domainCount = domainEntries.length
  const availableDomainCount = domainEntries.filter(([, def]) => (def.actions?.length ?? 0) > 0).length
  const actionCount = domainEntries.reduce((total, [, def]) => total + (def.actions?.length ?? 0), 0)
  const writeActionCount = domainEntries.reduce(
    (total, [, def]) => total + (def.actions ?? []).filter((action) => !action.readOnly).length,
    0,
  )

  const pick = useCallback((domain: string, action: BusinessAction) => {
    setSelected({ domain, action })
    setArgs(Object.fromEntries((action.args ?? []).map((a) => [a, ''])))
    setReason('')
    setResult(null)
    setDispatchError('')
    setWriteRisk(null)
    operationIdRef.current = newUUID()
  }, [])

  // 真正执行下发：写动作注入幂等键（稳定 operationId）+ 操作原因。
  const doDispatch = useCallback(async () => {
    if (!selected || dispatching) return
    setDispatching(true)
    setResult(null)
    setDispatchError('')
    const write = isWriteAction(selected.action)
    // 内容快照判定：与上次实际下发逐字节一致 = 同一次逻辑操作（沿用键让服务端去重）；
    // 有任何差异 = 新操作（轮换键）。空白/排版差异无法证明语义等价，按新操作处理是
    // 保守方向——其代价（极端下重复执行天然幂等的写）远小于新参数永远发不出去。
    const payloadKey = JSON.stringify({
      d: selected.domain,
      a: selected.action.action,
      args,
      r: reason.trim(),
    })
    if (payloadKey !== lastPayloadKeyRef.current) {
      operationIdRef.current = newUUID()
      lastPayloadKeyRef.current = payloadKey
    }
    try {
      const res = await onDispatch({
        domain: selected.domain,
        action: selected.action.action,
        // 对象/数组入参还原为真嵌套结构后下发，避免探针 getObject 拿不到对象；标量保持字符串。
        payload: buildBusinessPayload(args),
        write,
        operationId: operationIdRef.current,
        reason: reason.trim() || undefined,
        confirmToken: writeRisk?.confirmToken,
        previewRequiresReason: writeRisk?.requiresReason,
      })
      setResult(res)
      // 拿到服务端**确定**终态才视为本次逻辑操作结束并轮换幂等键;
      // 超时(结果未知)保留原键——命令可能已送达,重试必须让服务端按同键去重,否则重复执行。
      if (!res.outcomeUnknown) {
        operationIdRef.current = newUUID()
      }
    } catch (err: unknown) {
      // 异常路径不换键：无法区分「没下发」与「下发了但响应丢失」，保守复用让服务端去重。
      const respMsg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
      const errMsg = err instanceof Error && !respMsg ? err.message : ''
      setDispatchError(respMsg || errMsg || t('business.dispatchFailed'))
    } finally {
      setDispatching(false)
    }
  }, [selected, args, reason, onDispatch, writeRisk, dispatching, t])

  // 「下发」入口：写动作先预览风险再弹二次确认(确认时知情),读动作直接下发。
  // 普通函数而非 useCallback:内嵌异步预览链使手工依赖与编译器推断无法对齐,
  // 点击处理本身无 memo 价值。
  const run = () => {
    if (!selected || busy) return
    if (isWriteAction(selected.action)) {
      if (!onPreviewWrite) {
        setConfirmOpen(true)
        return
      }
      setPreviewing(true)
      setResult(null)
      setDispatchError('')
      setWriteRisk(null)
      void onPreviewWrite({ domain: selected.domain, action: selected.action.action })
        .then((preview) => {
          setWriteRisk({ level: preview.level, confirmToken: preview.confirmToken, requiresReason: preview.requiresReason })
          setConfirmOpen(true)
        })
        .catch((err: unknown) => {
          const respMsg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
          setDispatchError(respMsg || t('business.dispatchFailed'))
        })
        .finally(() => setPreviewing(false))
      return
    }
    void doDispatch()
  }

  return (
    <div className="flex min-w-0 shrink-0 flex-col gap-2">
      {/* 头部：图标块 + 标题 + 刷新能力清单（flex-none：常驻可点，不随清单滚走） */}
      <div className="flex flex-none items-center gap-2.5">
        <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-accent text-primary">
          <Boxes className="size-4" />
        </span>
        <div className="min-w-0">
          <h3 className="text-sm font-semibold">{t('business.title')}</h3>
          <p className="truncate text-xs text-muted-foreground">{t('business.subtitle')}</p>
        </div>
        {/* 刷新按钮改用包内原语：在途旋转 + 禁用由 `pending` 统一表达。
            胶囊外观与紧凑高度是本处特有诉求，故用 className 覆盖（原 h-7 rounded-full px-3 保留）。 */}
        <RefreshButton
          variant="outline"
          iconSize="size-3.5"
          pending={manifestRefreshing || busy}
          onClick={onRefreshManifest}
          label={t('business.refresh')}
          className="ml-auto h-7 rounded-full px-3 text-xs"
        />
      </div>

      {manifestLoading && (
        <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <Loader2 className="size-3.5 animate-spin" />
          {t('common.loading')}
        </div>
      )}

      {!manifestLoading && (
        <div className="grid shrink-0 grid-cols-2 gap-1.5 sm:grid-cols-4" aria-label={t('business.summary', '业务概览')}>
          {[
            [t('business.domains', '业务域'), String(domainCount), t('business.domainsHint', '探针上报')],
            [t('business.available', '可用域'), String(availableDomainCount), t('business.availableHint', '可执行')],
            [t('business.actions', '动作总数'), String(actionCount), t('business.actionsHint', '已发现能力')],
            [t('business.writeActions', '写入动作'), String(writeActionCount), t('business.writeActionsHint', '需要确认')],
          ].map(([label, value, hint]) => (
            <div key={label} className="flex min-w-0 items-center justify-between gap-2 rounded-md border bg-card px-2 py-1.5 sm:px-3">
              <div className="text-[11px] text-muted-foreground">{label}</div>
              <div className="mt-1 flex items-end justify-between gap-2">
                <strong className="text-base leading-none">{value}</strong>
                <span className="hidden text-[10px] text-muted-foreground xl:inline">{hint}</span>
              </div>
            </div>
          ))}
        </div>
      )}

      {/* 能力不可用：探针未连 / 无业务 Provider */}
      {!manifestLoading && (!available || domainEntries.length === 0) && (
        <div className="rounded-xl border bg-muted/30 p-4 text-xs text-muted-foreground shadow-soft">
          {manifestError || t('business.unavailable')}
        </div>
      )}

      {/* manifest 驱动的能力清单 + 下发面板 */}
      {!manifestLoading && available && domainEntries.length > 0 && (
        <div className="flex min-h-0 flex-1 flex-col gap-2 xl:flex-row">
          {/* 桌面均分宽度，窄屏纵向排列，清单按可用宽度分列。 */}
          <div className="flex min-w-0 flex-none flex-col xl:min-h-0 xl:flex-1">
            {/* 内容驱动 + 栏高封顶：域少时贴合内容，多时撑到栏高上限后卡内滚（spec §3.2）。 */}
            <Panel
              className="max-h-full min-h-0 flex-none"
              title={t('business.capabilities')}
              icon={<Boxes className="size-3.5" />}
              bodyClassName="min-h-0 overflow-auto p-2"
            >
              {/* 域块横向铺开：单列细长清单只会把右边空着、把自己拖长。
                  items-start：动作数不等的域并排时，短域不被长域拉平（spec §3.2）。 */}
              <div className={cn('grid grid-cols-1 items-start gap-3', domainCount > 1 && 'sm:grid-cols-2')}>
                {domainEntries.map(([domain, def]) => (
                  <div key={domain}>
                    <div className="mb-1 px-1 text-meta font-semibold uppercase tracking-wide text-muted-foreground">
                      {domain}
                    </div>
                    <ul className={cn('grid gap-1', domainCount === 1 && 'grid-cols-[repeat(auto-fit,minmax(min(13rem,100%),1fr))]')}>
                      {(def.actions ?? []).map((action) => {
                        const active = selected?.domain === domain && selected.action.action === action.action
                        return (
                          <li key={action.action} className="min-w-0">
                            {/* 动作条目是整行可点的列表项，选中态靠底色表达，故 invisible + auto */}
                            <Button
                              type="button"
                              ref={active ? activeButton : undefined}
                              aria-pressed={active}
                              disabled={busy}
                              variant="invisible"
                              size="auto"
                              className={cn(
                                'flex w-full items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors duration-200 max-sm:min-h-10',
                                active ? 'bg-accent font-medium text-primary' : 'hover:bg-accent/60',
                              )}
                              onClick={() => pick(domain, action)}
                            >
                              <span className="truncate font-mono">{action.action}</span>
                              {action.readOnly ? (
                                <span className="ml-auto shrink-0 rounded-full bg-muted px-1.5 py-px text-micro text-muted-foreground">
                                  {t('business.readOnly')}
                                </span>
                              ) : (
                                <ShieldAlert className="ml-auto size-3 shrink-0 text-status-danger" aria-hidden />
                              )}
                            </Button>
                          </li>
                        )
                      })}
                    </ul>
                  </div>
                ))}
              </div>
            </Panel>
          </div>

          {/* 右栏 50%：下发面板（表单字段 + 返回 JSON，JSON 超宽时 pre 内部横向滚） */}
          <div ref={dispatchPanel} className="flex min-w-0 flex-none flex-col xl:min-h-0 xl:flex-1">
            <Panel
              className="max-h-full min-h-0 flex-none"
              actions={selected && (
                <Button size="sm" variant="ghost" className="xl:hidden" disabled={busy} onClick={() => {
                  activeButton.current?.focus({ preventScroll: true })
                  activeButton.current?.scrollIntoView?.({ block: 'center' })
                }}>
                  <ArrowUp className="size-3.5" /> {t('business.backToActions')}
                </Button>
              )}
              title={selected ? `${selected.domain}.${selected.action.action}` : t('business.dispatchPanel')}
              icon={<Play className="size-3.5" />}
              tone={selected && isWriteAction(selected.action) ? 'danger' : 'primary'}
              bodyClassName="min-h-0 overflow-auto p-4"
            >
              {!selected ? (
                <div className="text-xs text-muted-foreground">{t('business.pickAction')}</div>
              ) : (
                <div className="flex flex-col gap-2.5">
                  {isWriteAction(selected.action) && (
                    <span className="inline-flex w-fit items-center gap-1 rounded-full bg-status-danger/12 px-2 py-0.5 text-micro font-medium text-status-danger">
                      <ShieldAlert className="size-3" aria-hidden />
                      {t('business.writeAction')}
                    </span>
                  )}
                  {(selected.action.args ?? []).map((arg) => (
                    <label key={arg} className="flex flex-col gap-0.5 text-xs">
                      <span className="text-muted-foreground">{arg}</span>
                      <Input
                        disabled={busy}
                        value={args[arg] ?? ''}
                        onChange={(e) => setArgs((prev) => ({ ...prev, [arg]: e.target.value }))}
                        className="h-8 text-xs"
                      />
                    </label>
                  ))}
                  {/* 写动作可选「原因」，透传进插件流水 + JM 审计。 */}
                  {isWriteAction(selected.action) && (
                    <label className="flex flex-col gap-0.5 text-xs">
                      <span className="text-muted-foreground">{t('business.reason')}</span>
                      <Input
                        disabled={busy}
                        value={reason}
                        onChange={(e) => setReason(e.target.value)}
                        placeholder={t('business.reasonPlaceholder')}
                        className="h-8 text-xs"
                      />
                    </label>
                  )}
                  <Button
                    size="sm"
                    variant={isWriteAction(selected.action) ? 'destructive' : 'default'}
                    className="h-8 self-start rounded-full px-4 text-xs max-sm:h-10 max-sm:w-full"
                    onClick={run}
                    disabled={busy}
                  >
                    {busy ? (
                      <Loader2 className="mr-1 size-3.5 animate-spin" />
                    ) : (
                      <Play className="mr-1 size-3.5" />
                    )}
                    {t('business.dispatch')}
                  </Button>

                  {dispatchError && <div className="text-xs text-status-danger">{dispatchError}</div>}
                  {result && (
                    <div role="status" className="mt-1 flex min-w-0 flex-col gap-1">
                      {!result.available && (
                        <div className="text-xs text-status-danger">
                          {result.error || t('business.dispatchFailed')}
                        </div>
                      )}
                      {result.available && (
                        <pre className="overflow-auto rounded-lg bg-muted/50 p-2.5 text-meta whitespace-pre-wrap [overflow-wrap:anywhere]">
                          {JSON.stringify(result.output, null, 2)}
                        </pre>
                      )}
                    </div>
                  )}
                </div>
              )}
            </Panel>
          </div>
        </div>
      )}

      {/* 写动作二次确认：高危业务写须确认后下发，避免误操作刷钱/吞物品。 */}
      <DangerConfirm
        open={confirmOpen}
        title={t('business.confirmWriteTitle')}
        description={`${t('business.confirmWriteDesc', {
          domain: selected?.domain ?? '',
          action: selected?.action.action ?? '',
        })}${writeRisk ? ` ${t('business.confirmWriteRisk', { level: writeRisk.level })}` : ''}`}
        confirmLabel={t('business.confirmWrite')}
        scope="group"
        onConfirm={() => {
          setConfirmOpen(false)
          void doDispatch()
        }}
        onCancel={() => {
          setConfirmOpen(false)
          setWriteRisk(null)
        }}
      />
    </div>
  )
}
