import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Label } from '@jianmanager/ui/components/label'
import { RadioGroup, RadioGroupItem } from '@jianmanager/ui/components/radio-group'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { Textarea } from '@jianmanager/ui/components/textarea'
import { importErrorCode, useResolveImportConflict, type ImportConflict, type ConflictDecision, type Resolution } from '@/api/gitOpsImport'
import { ImportAlert } from './ImportDetails'

/** 每次只裁决一条；没有默认赢家，内容不在预览和裁决回执里回显。 */
interface ImportConflictDialogProps {
  conflict: ImportConflict
  onClose: () => void
  onInvalid: (code: string) => void
}

const SOURCES = ['git', 'legacy', 'instance', 'target'] as const

export default function ImportConflictDialog({ conflict, onClose, onInvalid }: ImportConflictDialogProps) {
  const { t } = useTranslation()
  const [decision, setDecision] = useState<ConflictDecision | ''>('')
  const [content, setContent] = useState('')
  const resolve = useResolveImportConflict(conflict)
  const revision = conflict.revision
  const input: Resolution | null = decision === 'manual' ? { revision, decision, content }
    : decision && conflict[`${decision}Hash`] ? { revision, decision } : null
  const encoder = new TextEncoder()
  const tooLarge = decision === 'manual' && (encoder.encode(content).length > 512 * 1024 || encoder.encode(JSON.stringify(input)).length > 1024 * 1024)
  const ready = !!input && !resolve.isPending && !tooLarge && (decision !== 'manual' || !!content.trim())

  return (
    <Dialog open onOpenChange={open => { if (!open && !resolve.isPending) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-2xl`} showCloseButton={!resolve.isPending}>
        <DialogHeader className="text-left">
          <DialogTitle className="break-all">{t('gitOpsImport.resolve', { path: conflict.path })}</DialogTitle>
          <DialogDescription>{t('gitOpsImport.resolveHint')}</DialogDescription>
        </DialogHeader>
        <ScrollableDialogBody className="space-y-3">
          <RadioGroup aria-label={t('gitOpsImport.source')} className="gap-2" value={decision} disabled={resolve.isPending}
            onValueChange={value => { setDecision(value as ConflictDecision); resolve.reset() }}>
            {SOURCES.map(key => {
              const digest = conflict[`${key}Hash`]
              return (
                <div key={key} className="flex min-w-0 flex-wrap items-center gap-2 rounded-md border p-2 has-[[data-state=checked]]:border-primary">
                  <Label className="w-36" htmlFor={`decision-${key}`}>
                    <RadioGroupItem id={`decision-${key}`} value={key} disabled={!digest} />{t(`gitOpsImport.sourceLabel.${key}`)}
                  </Label>
                  <code className="min-w-40 flex-1 text-xs break-all text-muted-foreground select-all">{digest || t('gitOpsImport.absent')}</code>
                </div>
              )
            })}
            <Label className="p-2" htmlFor="decision-manual">
              <RadioGroupItem id="decision-manual" value="manual" />{t('gitOpsImport.sourceLabel.manual')}
            </Label>
          </RadioGroup>
          {decision === 'manual' && (
            <div className="space-y-1.5">
              <Label htmlFor="merge-text">{t('gitOpsImport.content')}</Label>
              <Textarea id="merge-text" rows={6} className="font-mono" autoComplete="off" spellCheck={false} value={content}
                disabled={resolve.isPending} onChange={e => { setContent(e.target.value); resolve.reset() }} />
              <p className="text-xs text-muted-foreground">{t('gitOpsImport.manualHint')}</p>
              {tooLarge && <ImportAlert error="PAYLOAD_TOO_LARGE" />}
            </div>
          )}
        </ScrollableDialogBody>
        {resolve.isError && <ImportAlert error={resolve.error} />}
        <DialogFooter>
          <Button variant="outline" disabled={resolve.isPending} onClick={onClose}>{t('common.cancel')}</Button>
          <Button disabled={!ready} onClick={() => {
            if (!ready || !input) return
            resolve.mutate(input, {
              onSuccess: onClose,
              onError: error => {
                const code = importErrorCode(error)
                if (['FORBIDDEN', 'UNAUTHORIZED', 'SOURCE_CHANGED', 'REVISION_CONFLICT', 'NOT_FOUND'].includes(code)) onInvalid(code)
              },
            })
          }}>{t(resolve.isPending ? 'gitOpsImport.resolving' : 'gitOpsImport.saveResolution')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
