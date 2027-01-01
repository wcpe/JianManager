import { useState, type FormEvent, type KeyboardEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Badge } from '@jianmanager/ui/components/badge'
import {
  ScrollableDialogBody,
  scrollableDialogContentClass,
} from '@jianmanager/ui/components/scrollable-dialog'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Button } from '@jianmanager/ui/components/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@jianmanager/ui/components/select'
import type { InstanceLabels } from '@/lib/instances/instance-types'
import { ENV_TAG_PREFIX, hasRouteBinding, isReservedTag } from '@/lib/instances/instance-tags'

/** 内置环境维度选项（复用 Tags 的 env: 约定）。无环境用哨兵值。 */
const ENV_NONE = '__none__'
const ENV_VALUES = ['dev', 'test', 'gateway', 'prod']

/** 
 * 实例标签编辑器：环境维度（dev/test/prod，单选，写为 `env:` 前缀标签）
 * + 自由标签（chip 增删）。保存时合并为标签数组，由外壳持久化。
 *
 * 受控视图：不取数、不发请求、不弹 toast——初始标签经 props 注入，
 * 保存经 `onSave` 上报且**回传合并后的数组**（合并规则属本组件的编辑语义）。
 * 「env: 前缀的草稿归一到环境选择」这条防重复规则也留在组件内。
 */
export interface InstanceTagsDialogProps {
  /** 实例展示名（标题用）。 */
  labels?: InstanceLabels
  instanceName: string
  /** 当前标签集合（含 env: 环境标签 + 自由标签）。 */
  tags: string[]
  /** 只读保留标签（如 region:/zone:）：展示但不可在自由标签区删除，保存时由外层原样保留。 */
  lockedTags?: string[]
  /** 保存在途。 */
  saving?: boolean
  /** 关闭。 */
  onClose: () => void
  /** 保存合并后的标签数组。返回是否成功（成功则由视图关闭）。 */
  onSave: (tags: string[]) => Promise<boolean>
}

export default function InstanceTagsDialog({
  instanceName,
  labels,
  tags,
  lockedTags = [],
  saving = false,
  onClose,
  onSave,
}: InstanceTagsDialogProps) {
  const { t } = useTranslation()

  // 拆分既有标签为「环境」与「自由标签」两部分分别编辑。
  const existingEnv = tags.find((tg) => tg.startsWith(ENV_TAG_PREFIX))?.slice(ENV_TAG_PREFIX.length) ?? ''
  const [env, setEnv] = useState<string>(existingEnv || ENV_NONE)
  const [freeTags, setFreeTags] = useState<string[]>(tags.filter((tg) => !tg.startsWith(ENV_TAG_PREFIX)))
  const [draft, setDraft] = useState('')

  const bound = labels?.deployment === 'production' || hasRouteBinding(lockedTags) || !!labels?.namespace || labels?.purpose === 'simulation'
  const visibleLocked = labels ? lockedTags.filter((tag) => !hasRouteBinding([tag])) : lockedTags
  const options = ENV_VALUES.filter((item) => {
    if (labels?.deployment === 'production') return item === 'prod'
    return labels?.deployment !== 'development' || item !== 'prod'
  })
  const rejected = isReservedTag(draft) && (
    bound || !draft.trim().startsWith(ENV_TAG_PREFIX) ||
    !options.includes(draft.trim().slice(ENV_TAG_PREFIX.length))
  )

  // 保存和「添加」对草稿做同样的归一化，手机上直接点保存也不会丢掉最后一个标签。
  const mergeDraft = () => {
    const value = draft.trim()
    if (value.startsWith(ENV_TAG_PREFIX)) {
      return { env: value.slice(ENV_TAG_PREFIX.length) || ENV_NONE, tags: freeTags }
    }
    return { env, tags: value && !freeTags.includes(value) ? [...freeTags, value] : freeTags }
  }

  const addDraft = () => {
    if (rejected) return
    const next = mergeDraft()
    setEnv(next.env)
    setFreeTags(next.tags)
    setDraft('')
  }

  const onDraftKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing) return
    if (e.key === 'Enter' || e.key === ',') {
      e.preventDefault()
      addDraft()
    }
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (saving || rejected) return
    const next = mergeDraft()
    const merged = next.env === ENV_NONE ? next.tags : [`${ENV_TAG_PREFIX}${next.env}`, ...next.tags]
    void onSave(merged).then((ok) => {
      if (ok) onClose()
    })
  }

  return (
    <Dialog open onOpenChange={(next) => { if (!next) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-md`}>
        <DialogHeader>
          <DialogTitle>{t('grouping.tagsTitle', { name: instanceName })}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
          <ScrollableDialogBody className="space-y-4">
            {labels && (
              <div className="rounded-md border bg-muted/30 p-3 text-sm">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">{t('grouping.purpose')}</span>
                  <Badge variant="secondary">{t(`grouping.purpose_${labels.purpose}`)}</Badge>
                </div>
                {bound && (
                  <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
                    <dt className="text-muted-foreground">{t('grouping.environment')}</dt>
                    <dd className="break-all text-right font-mono">{labels.environment || '—'}</dd>
                    <dt className="text-muted-foreground">{t('grouping.namespace')}</dt>
                    <dd className="break-all text-right font-mono">{labels.namespace || '—'}</dd>
                  </dl>
                )}
              </div>
            )}
            {!bound && <div>
              <label className="text-sm font-medium">{t('grouping.environment')}</label>
              <Select value={env} onValueChange={setEnv}>
                <SelectTrigger aria-label={t('grouping.environment')} className="w-full mt-1">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value={ENV_NONE}>{t('grouping.envNone')}</SelectItem>
                  {options.map((e) => (
                    <SelectItem key={e} value={e}>
                      {t(`grouping.env_${e}`, { defaultValue: e })}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>}

            {visibleLocked.length > 0 && (
              <div>
                <label className="text-sm font-medium">{t('grouping.preservedTags')}</label>
                <div className="mt-1 flex flex-wrap gap-1" data-testid="tags-dialog-locked">
                  {visibleLocked.map((tg) => (
                    <Badge key={tg} variant="outline" className="font-normal text-muted-foreground">
                      {tg}
                    </Badge>
                  ))}
                </div>
              </div>
            )}

            <div>
              <label className="text-sm font-medium">{t('grouping.freeTags')}</label>
              <div className="mt-1 flex flex-wrap gap-1 min-h-8">
                {freeTags.length === 0 && <span className="text-xs text-muted-foreground py-1">{t('grouping.noTags')}</span>}
                {freeTags.map((tg) => (
                  <Badge key={tg} variant="secondary" className="font-normal gap-1">
                    {tg}
                    {/* 标签内的删除叉：尺寸必须贴合 Badge 行高，故用 invisible + auto 保留原样。
                        显式写 text-xs（= Badge 的字号）：Button 基础类带 text-sm，
                        不覆盖会让「×」比标签文字明显大一圈、顶高 Badge。 */}
                    <Button
                      type="button"
                      variant="invisible"
                      size="auto"
                      onClick={() => setFreeTags((prev) => prev.filter((x) => x !== tg))}
                      className="text-xs text-muted-foreground hover:text-foreground"
                      aria-label={t('grouping.removeTag')}
                    >
                      ×
                    </Button>
                  </Badge>
                ))}
              </div>
              <div className="mt-2 flex gap-2">
                <input
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                  onKeyDown={onDraftKey}
                  placeholder={t('grouping.addTagPlaceholder')}
                  aria-label={t('grouping.freeTags')}
                  className="min-w-0 flex-1 rounded-md border bg-background px-3 py-2 text-sm"
                />
                <Button type="button" variant="outline" onClick={addDraft} disabled={rejected}>
                  {t('grouping.addTag')}
                </Button>
              </div>
              {rejected && <p role="alert" className="mt-1 text-xs text-destructive">{t('grouping.reservedTag')}</p>}
            </div>
          </ScrollableDialogBody>

          <DialogFooter className="pt-4">
            <Button type="button" variant="outline" onClick={onClose}>
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              disabled={saving || rejected}
            >
              {saving ? t('common.saving') : t('common.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
