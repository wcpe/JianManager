import { useId, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Segment, Segments } from '@jianmanager/ui/components/layout'
import { capBytesToGiB, describeCap, parseCacheLimit } from '@/lib/artifacts/artifact-cache'
import DangerConfirm from '@/components/views/common/DangerConfirm'

export function CacheLimitEditor({ cap, used, saving, onSave, children }: {
  cap: number
  used: number
  saving: boolean
  onSave: (bytes: number) => Promise<boolean>
  children?: ReactNode
}) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState<string | null>(null)
  const [pending, setPending] = useState<number | null>(null)
  const errorId = useId()
  const bytes = draft === null ? cap : parseCacheLimit(draft)
  const commit = async (value: number) => {
    if (await onSave(value)) setDraft(null)
    setPending(null)
  }

  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2 max-sm:[&_button]:min-h-9">
      <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
        {t('artifactCache.capInputLabel')}
        <Input
          value={draft ?? (cap > 0 ? capBytesToGiB(cap) : '')}
          onChange={(e) => setDraft(e.target.value)}
          inputMode="decimal"
          placeholder={t('artifactCache.capUnlimited')}
          className="h-9 w-20 text-sm"
          aria-label={t('artifactCache.capInputLabel')}
          aria-invalid={bytes === null}
          aria-describedby={bytes === null ? errorId : undefined}
          disabled={saving}
        />
      </label>
      <Button size="sm" type="button" variant="outline"
        disabled={saving || bytes === null || bytes === cap}
        onClick={() => {
          if (bytes === null) return
          if (bytes > 0 && bytes < used) setPending(bytes)
          else void commit(bytes)
        }}>
        {t('common.save')}
      </Button>
      {children}
      {bytes === null && <p role="alert" id={errorId} className="basis-full text-xs text-destructive">{t('nodes.invalidCacheLimit')}</p>}
      <DangerConfirm
        open={pending !== null}
        pending={saving}
        title={t('nodes.confirmCacheLimit')}
        description={t('nodes.cacheLimitEffect', { used: describeCap(used), cap: describeCap(pending ?? 0) })}
        confirmLabel={t('common.save')}
        onCancel={() => { if (!saving) setPending(null) }}
        onConfirm={() => { if (!saving && pending !== null) void commit(pending) }}
      />
    </div>
  )
}

interface ProxySettings {
  mode: 'inherit' | 'custom'
  url: string
  noProxy: string
  globalDefaultUrl: string
}
export type SaveNodeProxy = (body: {
  mode: 'inherit' | 'custom'
  url?: string
  noProxy?: string
  keepUrl?: boolean
}) => Promise<boolean>

function validProxyURL(value: string) {
  if (!/^(?:https?|socks5h?):\/\//i.test(value)) return false
  try {
    const url = new URL(value)
    return Boolean(url.hostname) && !url.hash && !url.search && (!url.pathname || url.pathname === '/')
  } catch {
    return false
  }
}

export function NodeProxyEditor({ current, saving, onSave, children }: {
  current: ProxySettings
  saving: boolean
  onSave: SaveNodeProxy
  children?: ReactNode
}) {
  const { t } = useTranslation()
  const id = useId()
  // 编辑过程中使用打开时的地址，避免后台刷新把另一版本的值混入草稿。
  const [draft, setDraft] = useState<(ProxySettings & { sourceUrl: string }) | null>(null)
  const state = draft ?? { ...current, sourceUrl: current.url }
  const { mode, url, noProxy } = state
  const custom = mode === 'custom'
  const valid = !custom || validProxyURL(url.trim())
  const keepUrl = !!state.sourceUrl && state.sourceUrl === url.trim()
  const changed = mode !== current.mode || (custom && (!keepUrl || current.noProxy !== noProxy.trim()))
  const save = async () => {
    if (!valid || !changed || saving) return
    const ok = await onSave(custom ? { mode, url: url.trim(), noProxy: noProxy.trim(), keepUrl } : { mode })
    if (ok) setDraft(null)
  }
  return (
    <div className="min-w-0 space-y-3 text-xs">
      <Segments aria-label={t('nodeProxy.mode')}>
        {(['inherit', 'custom'] as const).map((m) => (
          <Segment key={m} active={mode === m} disabled={saving} onClick={() => setDraft({ ...state, mode: m })}>
            {t(`nodeProxy.${m}`)}
          </Segment>
        ))}
      </Segments>
      {custom ? (
        <>
          <div className="grid min-w-0 gap-2 lg:grid-cols-2">
            <label className="min-w-0 space-y-1 font-medium">
              {t('nodeProxy.url')}
              <Input value={url} disabled={saving} onChange={(e) => setDraft({ ...state, url: e.target.value })}
                autoComplete="off" placeholder={t('nodeProxy.urlPlaceholder')} aria-invalid={!valid}
                aria-describedby={!valid ? id : undefined} className="h-9 min-w-0 text-xs" />
            </label>
            <label className="min-w-0 space-y-1 font-medium">
              {t('nodeProxy.noProxy')}
              <Input value={noProxy} disabled={saving} onChange={(e) => setDraft({ ...state, noProxy: e.target.value })}
                placeholder={t('nodeProxy.noProxyPlaceholder')} className="h-9 min-w-0 text-xs" />
            </label>
          </div>
          {!valid && <p id={id} role="alert" className="text-destructive">{t('nodes.invalidProxyAddress')}</p>}
          <p className="text-muted-foreground">{t('nodeProxy.maskedHint')}</p>
        </>
      ) : (
        <p className="text-muted-foreground [overflow-wrap:anywhere]">
          {t('nodeProxy.inheritHint')} · {current.globalDefaultUrl || t('nodeProxy.globalNone')}
        </p>
      )}
      <div className="flex items-center justify-end gap-2 max-sm:[&_button]:min-h-9">
        {children}
        <Button size="sm" type="button" onClick={() => void save()} disabled={saving || !valid || !changed}>
          {saving ? t('common.saving', '保存中…') : t('common.save')}
        </Button>
      </div>
    </div>
  )
}
