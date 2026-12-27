import { useId, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { Textarea } from '@jianmanager/ui/components/textarea'
import { maskReferences, validConfigText, workspaceErrorCode, type GitOpsDifference } from '@/api/gitOpsWorkspace'

export function WorkspaceError({ error }: { error: unknown }) {
  const { t } = useTranslation()
  if (!error) return null
  const code = workspaceErrorCode(error)
  return <p role="alert" className="rounded-md bg-danger-weak px-3 py-2 text-sm text-danger-ink">
    {t([`gitOps.errors.${code}`, `gitHubSource.errors.${code}`, 'gitHubSource.errors.UNKNOWN'])}
  </p>
}

/** 编辑器挂载时复制草稿和修订；异步失败时保持弹窗打开。 */
interface WorkspaceDialogProps {
  title: string
  description: string
  onClose: () => void
  submit?: { label: string; disabled?: boolean; onClick: () => void }
  pending?: boolean
  error?: unknown
  wide?: boolean
  children: ReactNode
}

export function WorkspaceDialog({ title, description, onClose, submit, pending, error, wide, children }: WorkspaceDialogProps) {
  const { t } = useTranslation()
  return <Dialog open onOpenChange={open => { if (!open && !pending) onClose() }}>
    <DialogContent className={`${scrollableDialogContentClass} ${wide ? 'sm:max-w-4xl' : 'sm:max-w-xl'}`}>
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription className="break-all">{description}</DialogDescription>
      </DialogHeader>
      <ScrollableDialogBody className="space-y-4">{children}</ScrollableDialogBody>
      <WorkspaceError error={error} />
      <DialogFooter>
        <Button variant="outline" disabled={pending} onClick={onClose}>{t(submit ? 'common.cancel' : 'common.close')}</Button>
        {submit && <Button disabled={pending || submit.disabled} onClick={submit.onClick}>
          {pending ? t('common.loading') : submit.label}
        </Button>}
      </DialogFooter>
    </DialogContent>
  </Dialog>
}

/** 对话框中的单项输入；不可改名的基线路径和环境只读展示。 */
interface FieldProps {
  label: string
  value: string
  onChange: (value: string) => void
  disabled?: boolean
  placeholder?: string
}

export function Field({ label, value, onChange, disabled, placeholder }: FieldProps) {
  const id = useId()
  return <div className="min-w-0 space-y-2">
    <Label htmlFor={id}>{label}</Label>
    <Input id={id} value={value} disabled={disabled} placeholder={placeholder} autoComplete="off" spellCheck={false}
      onChange={event => onChange(event.target.value)} />
  </div>
}

export function ManagedText({ label, value, onChange, disabled }: FieldProps) {
  const { t } = useTranslation()
  const id = useId()
  return <div className="space-y-2">
    <Label htmlFor={id}>{label}</Label>
    <Textarea id={id} value={value} disabled={disabled} rows={10} spellCheck={false} autoComplete="off" className="min-h-48 font-mono text-sm"
      aria-invalid={!validConfigText(value)} onChange={event => onChange(event.target.value)} />
    <p className={validConfigText(value) ? 'text-xs text-muted-foreground' : 'text-xs text-danger-ink'}>
      {t(validConfigText(value) ? 'gitOps.contentHint' : 'gitOps.errors.INVALID_REFERENCE')}
    </p>
  </div>
}

export function TextPreview({ text }: { text: string }) {
  return <pre className="max-h-80 min-h-12 max-w-full overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-5 whitespace-pre-wrap break-all">{maskReferences(text)}</pre>
}

export function Difference({ item }: { item: GitOpsDifference }) {
  const { t } = useTranslation()
  return <div className="grid min-w-0 gap-3 md:grid-cols-2">
    <div className="min-w-0 space-y-1">
      <span className="text-xs font-medium text-danger-ink">{t('gitOps.before')}</span>
      <TextPreview text={item.before} />
    </div>
    <div className="min-w-0 space-y-1">
      <span className="text-xs font-medium text-success-ink">{t('gitOps.after')}</span>
      <TextPreview text={item.after} />
    </div>
  </div>
}

/** 分支按上游 hasMore 翻页，工作区按总条数翻页。 */
interface PagerProps { page: number; hasMore: boolean; onPage: (page: number) => void; disabled?: boolean }

export function Pager({ page, hasMore, onPage, disabled }: PagerProps) {
  const { t } = useTranslation()
  if (page === 1 && !hasMore) return null
  return <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
    <Button size="sm" variant="outline" disabled={disabled || page === 1} onClick={() => onPage(page - 1)}>{t('common.prevPage')}</Button>
    {t('gitHubSource.page', { page })}
    <Button size="sm" variant="outline" disabled={disabled || !hasMore} onClick={() => onPage(page + 1)}>{t('common.nextPage')}</Button>
  </div>
}
