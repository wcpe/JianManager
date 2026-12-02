import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Info, Plus, RotateCcw, X } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Panel } from '@jianmanager/ui/components/panel'
import { cn } from '@jianmanager/ui'

/**
 * 事件主题订阅编辑器（PUT /instances/:id/bridge/subscription）。
 *
 * ## 它改的是「上报多少」，不是「实例配置」
 *
 * 契约把这些语义讲得很清楚，UI 必须如实转达，否则运维会误判风险：
 *   - **未设置过订阅**：探针全量上报
 *   - **设置后**：只上报匹配 topics/domains 的事件，**外加所有非业务事件**
 *     （connected / heartbeat / bridge_status 不受过滤影响）
 *   - **空数组 = 订阅全部**（不是「什么都不订阅」）
 *
 * 第三点最容易搞反：一个空列表直觉上像「全部屏蔽」，实际是「不过滤」。
 * 所以空列表时在输入框下方显式说明，而不是让人猜。
 *
 * 受控视图：不取数；`onSubmit` 由外壳注入，提交前后的 loading/错误由外壳处理。
 */
export interface BridgeSubscriptionEditorProps {
  /** 已生效的 topics（来自后端回显）；未设置过时为空数组。 */
  appliedTopics: string[]
  /** 已生效的 domains。 */
  appliedDomains: string[]
  /**
   * 「已生效值」本身是否未知。
   *
   * 协议上没有任何一方能读出探针当前的订阅（只有 PUT，没有查询），
   * 所以外壳在本次会话未提交过时无从得知。为真时界面必须说明
   * 「下方列表是空起点，不代表探针当前真实订阅」，否则运维会把它当权威状态。
   */
  appliedUnknown?: boolean
  /** 提交中。 */
  submitting?: boolean
  /** 提交回调。 */
  onSubmit: (input: { topics: string[]; domains: string[] }) => void
  /** 外壳追加的尺寸约束。 */
  className?: string
}

/** 一个可编辑的字符串列表（chips + 输入框）。 */
function StringListEditor({
  label,
  hint,
  values,
  onChange,
  placeholder,
  disabled,
}: {
  label: string
  hint: string
  values: string[]
  onChange: (next: string[]) => void
  placeholder: string
  disabled?: boolean
}) {
  const [draft, setDraft] = useState('')

  const add = () => {
    const v = draft.trim()
    if (v === '') return
    if (values.includes(v)) {
      setDraft('')
      return
    }
    onChange([...values, v])
    setDraft('')
  }

  return (
    <div className="space-y-1.5">
      <div className="text-xs font-medium text-foreground">{label}</div>
      <div className="text-[11px] text-muted-foreground">{hint}</div>
      <div className="flex flex-wrap gap-1.5">
        {values.length === 0 ? (
          <span className="text-xs italic text-muted-foreground">{placeholder}</span>
        ) : (
          values.map((v) => (
            <span
              key={v}
              className="inline-flex items-center gap-1 rounded-full border border-border/70 bg-muted/40 px-2 py-0.5 text-xs"
            >
              <span className="font-mono">{v}</span>
              <button
                type="button"
                aria-label={`remove ${v}`}
                className="text-muted-foreground hover:text-destructive disabled:opacity-50"
                disabled={disabled}
                onClick={() => onChange(values.filter((x) => x !== v))}
              >
                <X className="size-3" />
              </button>
            </span>
          ))
        )}
      </div>
      <div className="flex gap-1.5">
        <Input
          value={draft}
          disabled={disabled}
          placeholder={placeholder}
          className="h-8 text-xs"
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              add()
            }
          }}
        />
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-8"
          disabled={disabled || draft.trim() === ''}
          onClick={add}
        >
          <Plus className="size-3.5" />
        </Button>
      </div>
    </div>
  )
}

export function BridgeSubscriptionEditor({
  appliedTopics,
  appliedDomains,
  appliedUnknown,
  submitting,
  onSubmit,
  className,
}: BridgeSubscriptionEditorProps) {
  const { t } = useTranslation()
  const [topics, setTopics] = useState<string[]>(appliedTopics)
  const [domains, setDomains] = useState<string[]>(appliedDomains)

  // 变更判定：只在真的不同时允许提交，避免「点一下也发一次 PUT」。
  // 顺序无关——订阅是集合语义，`[a,b]` 与 `[b,a]` 等价。
  const changed = useMemo(() => {
    // 已生效值未知时没有「与现状相同」的基准:此时两列表只是空起点,
    // 而提交空数组正是清除既有过滤的唯一途径——必须允许发送,不得按「无变更」禁用。
    if (appliedUnknown) return true
    const norm = (xs: string[]) => [...xs].sort().join('\u0000')
    return norm(topics) !== norm(appliedTopics) || norm(domains) !== norm(appliedDomains)
  }, [topics, domains, appliedTopics, appliedDomains, appliedUnknown])

  const bothEmpty = topics.length === 0 && domains.length === 0

  return (
    <Panel
      title={t('bridgeSubscription.title')}
      className={className}
    >
      <div className="space-y-4">
        {/* 语义说明：空数组 = 全部上报，这一点最容易搞反 */}
        <div className="flex items-start gap-2 rounded-md border border-border/70 bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
          <Info className="mt-0.5 size-3.5 shrink-0" />
          <div className="space-y-1">
            <div>{t('bridgeSubscription.semantics')}</div>
            <div>{t('bridgeSubscription.nonBusinessNote')}</div>
          </div>
        </div>

        {/* 已生效值未知时必须说清：下面两个列表是空起点，不是探针的当前状态。
            协议上只有 PUT 没有查询，任何「当前订阅」的展示都只能是本会话提交过的那份。 */}
        {appliedUnknown ? (
          <div className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-400">
            <Info className="mt-0.5 size-3.5 shrink-0" />
            <div>{t('bridgeSubscription.unknownNotice')}</div>
          </div>
        ) : null}

        <StringListEditor
          label={t('bridgeSubscription.topicsLabel')}
          hint={t('bridgeSubscription.topicsHint')}
          values={topics}
          onChange={setTopics}
          placeholder={t('bridgeSubscription.topicsPlaceholder')}
          disabled={submitting}
        />

        <StringListEditor
          label={t('bridgeSubscription.domainsLabel')}
          hint={t('bridgeSubscription.domainsHint')}
          values={domains}
          onChange={setDomains}
          placeholder={t('bridgeSubscription.domainsPlaceholder')}
          disabled={submitting}
        />

        {bothEmpty ? (
          <div className="rounded-md border border-border/70 bg-background px-3 py-2 text-xs">
            {t('bridgeSubscription.allNote')}
          </div>
        ) : null}

        {/* 变更预览：提交前让人看到「从什么改成什么」 */}
        {changed ? (
          <div className="rounded-md border border-border/70 bg-muted/20 px-3 py-2 text-xs">
            <div className="mb-1 font-medium">{t('bridgeSubscription.pendingChange')}</div>
            <div className="space-y-0.5 font-mono text-[11px] text-muted-foreground">
              <div>topics: [{appliedTopics.join(', ')}] → [{topics.join(', ')}]</div>
              <div>domains: [{appliedDomains.join(', ')}] → [{domains.join(', ')}]</div>
            </div>
          </div>
        ) : null}

        <div className="flex items-center gap-2">
          <Button
            type="button"
            size="sm"
            disabled={submitting || !changed}
            onClick={() => onSubmit({ topics, domains })}
          >
            {t('bridgeSubscription.apply')}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            disabled={submitting || !changed}
            className={cn('gap-1')}
            onClick={() => {
              setTopics(appliedTopics)
              setDomains(appliedDomains)
            }}
          >
            <RotateCcw className="size-3.5" />
            {t('bridgeSubscription.reset')}
          </Button>
        </div>
      </div>
    </Panel>
  )
}

export default BridgeSubscriptionEditor
