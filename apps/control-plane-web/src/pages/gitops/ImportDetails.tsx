import { useTranslation } from 'react-i18next'
import { importErrorKey } from '@/api/gitOpsImport'

/** 对话框与列表共用同一套安全错误文案。 */
export function ImportAlert({ error }: { error: unknown }) {
  const { t } = useTranslation()
  return <p role="alert" className="rounded-md bg-danger-weak px-3 py-2 text-sm text-danger-ink">{t(importErrorKey(error))}</p>
}

/** 时间不在服务端转换；保留原始采样时刻，按当前界面语言显示。 */
export function ImportTime({ value }: { value: string }) {
  const { i18n } = useTranslation()
  if (!Number.isFinite(Date.parse(value))) return <>—</>
  return <time className="tabular-nums" dateTime={value}>{new Date(value).toLocaleString(i18n.language)}</time>
}

/** 列表按需展开完整摘要；裁决面板直接展示全文。 */
export function ImportHash({ value, label }: { value?: string; label: string }) {
  if (!value) return <span>{label} —</span>
  return (
    <details className="min-w-0 text-xs text-muted-foreground">
      <summary className="cursor-pointer break-all hover:text-foreground">{label} <code>{value.slice(0, 12)}…</code></summary>
      <code className="break-all select-all text-foreground">{value}</code>
    </details>
  )
}
