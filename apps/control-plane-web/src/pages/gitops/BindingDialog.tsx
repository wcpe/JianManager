import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { GitBranch, Search } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { bindingOf, sourceErrorCode, useGitHubBranches, useSaveGitHubSource, type GitHubBinding } from '@/api/gitHubSource'

const INITIAL: GitHubBinding = {
  revision: 0, owner: '', repo: '', branch: '', enabled: true, pollSeconds: 300, tokenEnv: '', webhookEnv: '',
}

/** 绑定编辑器使用独立草稿，后台刷新只在用户明确重新加载时才可改写草稿。 */
interface BindingDialogProps {
  initial: GitHubBinding | null
  onClose: () => void
  onReload: () => Promise<GitHubBinding | null | undefined>
}

export default function BindingDialog({ initial, onClose, onReload }: BindingDialogProps) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState(() => initial ? bindingOf(initial) : INITIAL)
  const [page, setPage] = useState<number | null>(null)
  const [reloading, setReloading] = useState(false)
  const save = useSaveGitHubSource()
  const errorCode = save.isError ? sourceErrorCode(save.error) : null
  const conflict = errorCode === 'SOURCE_CHANGED'
  const busy = save.isPending || reloading
  const { owner, repo, tokenEnv, webhookEnv, branch, pollSeconds } = draft
  const ownerOk = /^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$/.test(owner)
  const repoOk = /^[A-Za-z0-9_.-]{1,100}$/.test(repo) && repo !== '.' && repo !== '..'
  const tokenOk = !tokenEnv || (tokenEnv.length <= 255 && /^JM_GITOPS_TOKEN_[A-Z0-9_]+$/.test(tokenEnv))
  const webhookOk = !webhookEnv || (webhookEnv.length <= 255 && /^JM_GITOPS_WEBHOOK_[A-Z0-9_]+$/.test(webhookEnv))
  const pollOk = Number.isInteger(pollSeconds) && pollSeconds >= 30 && pollSeconds <= 3600
  const branchOk = new TextEncoder().encode(branch).length <= 255 && branch !== '@' &&
    !/\s|\.\.|@\{|[:~^?*[\\]|^-|\.$/.test(branch) &&
    branch.split('/').every(part => part && !part.startsWith('.') && !part.endsWith('.lock'))
  const canQuery = ownerOk && repoOk && tokenOk
  const canSave = canQuery && branchOk && pollOk && webhookOk && !busy && !conflict
  const branches = useGitHubBranches(page && canQuery ? { owner, repo, tokenEnv, page } : null)

  function update(patch: Partial<GitHubBinding>) {
    if ('owner' in patch || 'repo' in patch || 'tokenEnv' in patch) setPage(null)
    if (save.isError && !conflict) save.reset()
    setDraft({ ...draft, ...patch })
  }

  async function reload() {
    setReloading(true)
    const current = await onReload()
    setReloading(false)
    if (current === undefined) return
    setPage(null)
    setDraft(current ? bindingOf(current) : INITIAL)
    save.reset()
  }

  return (
    <Dialog open onOpenChange={open => { if (!open && !busy) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-xl`} showCloseButton={!busy}>
        <DialogHeader className="text-left">
          <DialogTitle>{t(draft.revision ? 'gitHubSource.edit' : 'gitHubSource.bind')}</DialogTitle>
          <DialogDescription>{t('gitHubSource.dialogHint')}</DialogDescription>
        </DialogHeader>
        <ScrollableDialogBody>
          <form id="source-binding" onSubmit={event => {
            event.preventDefault()
            if (canSave) save.mutate(draft, { onSuccess: onClose })
          }}>
            <fieldset disabled={busy} className="min-w-0 space-y-4 pb-1">
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="source-owner">{t('gitHubSource.owner')}</Label>
                  <Input id="source-owner" required autoComplete="off" placeholder="my-team" value={owner}
                    aria-invalid={!!owner && !ownerOk} onChange={e => update({ owner: e.target.value })} />
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="source-repo">{t('gitHubSource.repo')}</Label>
                  <Input id="source-repo" required autoComplete="off" placeholder="game-config" value={repo}
                    aria-invalid={!!repo && !repoOk} onChange={e => update({ repo: e.target.value })} />
                </div>
              </div>
              {((owner && !ownerOk) || (repo && !repoOk)) && (
                <p className="text-xs text-danger-ink">{t('gitHubSource.invalidRepo')}</p>
              )}
              <div className="space-y-1.5">
                <Label htmlFor="source-token">{t('gitHubSource.tokenEnv')}</Label>
                <Input id="source-token" value={tokenEnv} onChange={e => update({ tokenEnv: e.target.value })}
                  placeholder="JM_GITOPS_TOKEN_READ" autoComplete="off" spellCheck={false} aria-invalid={!tokenOk}
                  aria-describedby="source-token-hint" />
                <p id="source-token-hint" className={tokenOk ? 'text-xs text-muted-foreground' : 'text-xs text-danger-ink'}>
                  {t(tokenOk ? 'gitHubSource.tokenHint' : 'gitHubSource.invalidToken')}
                </p>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="source-branch">{t('gitHubSource.branch')}</Label>
                <div className="flex gap-2">
                  <Input id="source-branch" required placeholder="release/main" autoComplete="off" value={branch}
                    aria-invalid={!!branch && !branchOk} onChange={e => update({ branch: e.target.value })} />
                  <Button type="button" size="sm" variant="outline" disabled={!canQuery || branches.isFetching}
                    onClick={() => page === 1 ? void branches.refetch() : setPage(1)}>
                    <Search aria-hidden />{t('gitHubSource.lookup')}
                  </Button>
                </div>
                <p className={branch && !branchOk ? 'text-xs text-danger-ink' : 'text-xs text-muted-foreground'}>
                  {t(branch && !branchOk ? 'gitHubSource.invalidBranch' : 'gitHubSource.branchHint')}
                </p>
                {page !== null && (
                  <div className="rounded-md border" aria-live="polite">
                    {branches.isFetching ? (
                      <p className="p-2 text-xs text-muted-foreground">{t('common.loading')}</p>
                    ) : branches.isError ? (
                      <p role="alert" className="p-2 text-xs text-danger-ink">{t(`gitHubSource.errors.${sourceErrorCode(branches.error)}`)}</p>
                    ) : branches.data?.branches.length ? (
                      <div className="max-h-36 overflow-y-auto p-1">
                        {branches.data.branches.map(name => (
                          <Button key={name} type="button" variant={name === branch ? 'secondary' : 'ghost'}
                            size="sm" aria-pressed={name === branch} onClick={() => { update({ branch: name }); setPage(null) }}
                            className="h-auto w-full justify-start py-1.5 text-left font-mono text-xs whitespace-normal">
                            <GitBranch aria-hidden /><span className="break-all">{name}</span>
                          </Button>
                        ))}
                      </div>
                    ) : <p className="p-2 text-xs text-muted-foreground">{t('gitHubSource.noBranches')}</p>}
                    {(page > 1 || branches.data?.hasMore) && (
                      <div className="flex items-center justify-between gap-1 border-t p-1">
                        <Button type="button" size="sm" variant="ghost" disabled={page === 1 || branches.isFetching}
                          onClick={() => setPage(page - 1)}>{t('common.prevPage')}</Button>
                        <span className="text-xs tabular-nums">{t('gitHubSource.page', { page })}</span>
                        <Button type="button" size="sm" variant="ghost" disabled={!branches.data?.hasMore || branches.isFetching}
                          onClick={() => setPage(page + 1)}>{t('common.nextPage')}</Button>
                      </div>
                    )}
                  </div>
                )}
              </div>
              <div className="grid gap-3 sm:grid-cols-[1fr_2fr]">
                <div className="space-y-1.5">
                  <Label htmlFor="source-poll">{t('gitHubSource.pollSeconds')}</Label>
                  <Input id="source-poll" type="number" required min={30} max={3600} step={1} value={pollSeconds || ''}
                    onChange={e => update({ pollSeconds: Number(e.target.value) })} aria-invalid={!pollOk} />
                  <p className={pollOk ? 'text-xs text-muted-foreground' : 'text-xs text-danger-ink'}>30 – 3600</p>
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="source-webhook">{t('gitHubSource.webhookEnv')}</Label>
                  <Input id="source-webhook" value={webhookEnv} onChange={e => update({ webhookEnv: e.target.value })}
                    placeholder="JM_GITOPS_WEBHOOK_PUSH" autoComplete="off" spellCheck={false} aria-invalid={!webhookOk}
                    aria-describedby="source-webhook-hint" />
                  <p id="source-webhook-hint" className={webhookOk ? 'text-xs text-muted-foreground' : 'text-xs text-danger-ink'}>
                    {t(webhookOk ? 'gitHubSource.webhookHint' : 'gitHubSource.invalidWebhook')}
                  </p>
                </div>
              </div>
              {webhookEnv && webhookOk && (
                <p className="text-xs text-muted-foreground">{t('gitHubSource.webhookSetup')}{' '}
                  <code className="break-all">/api/v1/gitops/github/webhook</code>
                </p>
              )}
              {!draft.enabled && <p className="text-xs text-warning-ink">{t('gitHubSource.staysDisabled')}</p>}
            </fieldset>
          </form>
        </ScrollableDialogBody>
        {errorCode && <p role="alert" className="text-sm text-danger-ink">{t(`gitHubSource.errors.${errorCode}`)}</p>}
        <DialogFooter className="flex-row justify-end">
          <Button type="button" variant="outline" onClick={onClose} disabled={busy}>{t('common.cancel')}</Button>
          {conflict && <Button type="button" variant="outline" onClick={reload} disabled={busy}>{t('gitHubSource.reload')}</Button>}
          <Button type="submit" form="source-binding" disabled={!canSave}>{t(save.isPending ? 'common.saving' : 'common.save')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
