import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import { Switch } from '@jianmanager/ui/components/switch'
import { Textarea } from '@jianmanager/ui/components/textarea'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import type { BackupStorage } from '@/api/backupStorages'
import { useSaveWorldBackupPolicy, worldBackupErrorCode } from '@/api/worldBackups'
import { needsRetentionConfirmation, parseDirectories, validateWorldPolicy, worldBackupPath, type WorldBackupPolicy } from '@/lib/backups/world-backup'

interface PolicyDialogProps {
  instanceId: number
  instance: { name: string; uuid: string }
  existing: WorldBackupPolicy | null
  choices: Pick<BackupStorage, 'id' | 'name' | 'prefix'>[]
  loading: boolean
  storageError: boolean
  onRetry: () => void
  onClose: () => void
}

export default function WorldBackupPolicyDialog({ instanceId, instance, existing, choices, loading, storageError, onRetry, onClose }: PolicyDialogProps) {
  const { t } = useTranslation()
  const id = useId()
  const [storageId, setStorageId] = useState(existing?.storageId ?? 0)
  const [worlds, setWorlds] = useState(existing?.worldDirs.join('\n') ?? '')
  const [plugins, setPlugins] = useState(existing?.pluginDirs?.join('\n') ?? '')
  const [passwordEnv, setPasswordEnv] = useState(existing?.passwordEnv ?? '')
  const [enabled, setEnabled] = useState(existing?.enabled ?? false)
  const [interval, setIntervalMinutes] = useState(String(existing?.intervalMinutes ?? 1440))
  const [keep, setKeep] = useState(String(existing?.keepLast ?? 0))
  const [confirming, setConfirming] = useState(false)
  const [submitted, setSubmitted] = useState(false)
  const save = useSaveWorldBackupPolicy(instanceId)
  const storage = choices.find((s) => s.id === storageId)
  const settings = {
    revision: existing?.revision ?? 0,
    storageId: storage?.id ?? 0,
    worldDirs: parseDirectories(worlds),
    pluginDirs: parseDirectories(plugins),
    passwordEnv,
    enabled,
    intervalMinutes: Number(interval),
    keepLast: keep === '' ? NaN : Number(keep),
  }
  const invalid = validateWorldPolicy(settings)
  const error = save.isError ? worldBackupErrorCode(save.error) : null

  function submit(confirmed: boolean) {
    setSubmitted(true)
    if (save.isPending || invalid || storageError || loading || !storage) return
    if (!confirmed && needsRetentionConfirmation(existing, settings)) {
      setConfirming(true)
      return
    }
    save.mutate({ ...settings, confirmRetention: confirmed }, {
      onSuccess: () => {
        toast.success(t('worldBackup.saved'))
        onClose()
      },
      onError: (err) => {
        // 渠道的实际落点也可能在后台改变，服务端可要求对当前表单再次确认。
        setConfirming(!confirmed && settings.keepLast > 0 && worldBackupErrorCode(err) === 'RETENTION_CONFIRM_REQUIRED')
      },
    })
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !save.isPending) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-2xl`} showCloseButton={!save.isPending}>
        <DialogHeader>
          <DialogTitle className="break-all pe-4">{t(existing ? 'worldBackup.edit' : 'worldBackup.configure')} · {instance.name}</DialogTitle>
          <DialogDescription>{t('worldBackup.stopHint')}</DialogDescription>
        </DialogHeader>
        <ScrollableDialogBody>
          <form id={id} noValidate onSubmit={(e) => { e.preventDefault(); submit(false) }}>
            <fieldset disabled={save.isPending} className="min-w-0 space-y-4 py-1">
              <div className="space-y-1.5">
                <Label htmlFor={`${id}-storage`}>{t('worldBackup.storage')}</Label>
                <NativeSelect id={`${id}-storage`} value={storage?.id ?? ''} onChange={(e) => setStorageId(Number(e.target.value))} disabled={loading || storageError}>
                  <option value="">{t(loading ? 'common.loading' : 'worldBackup.chooseStorage')}</option>
                  {choices.map((choice) => <option key={choice.id} value={choice.id}>{choice.name}</option>)}
                </NativeSelect>
                {storageError ? (
                  <div role="alert" className="flex items-center gap-1 text-xs text-destructive">
                    {t('worldBackup.storageFailed')}
                    <Button type="button" variant="outline" size="sm" onClick={onRetry}>{t('common.retry')}</Button>
                  </div>
                ) : !loading && !choices.length ? (
                  <Link className="text-xs text-primary underline" to="/backup-storages">{t('worldBackup.noStorage')}</Link>
                ) : (
                  <p className="text-xs text-muted-foreground">{t('worldBackup.storageHint')}</p>
                )}
                {storage && <code className="block select-all break-all rounded-md bg-muted px-2 py-1 text-xs">{worldBackupPath(storage.prefix, instance.uuid)}</code>}
              </div>
              <div className="space-y-1.5">
                <Label htmlFor={`${id}-password`}>{t('worldBackup.passwordEnv')}</Label>
                <Input id={`${id}-password`} value={passwordEnv} autoComplete="off" spellCheck={false} placeholder="JM_WORLD_BACKUP_EXAMPLE"
                  className="font-mono" onChange={(e) => setPasswordEnv(e.target.value)} aria-describedby={`${id}-passwordHint`} />
                <p id={`${id}-passwordHint`} className="text-xs text-muted-foreground">{t('worldBackup.passwordHint')}</p>
              </div>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor={`${id}-worlds`}>{t('worldBackup.worlds')}</Label>
                  <Textarea id={`${id}-worlds`} value={worlds} rows={3} className="font-mono" spellCheck={false} placeholder={'world\nworld_nether'}
                    onChange={(e) => setWorlds(e.target.value)} aria-describedby={`${id}-worldHint`} />
                  <p id={`${id}-worldHint`} className="text-xs text-muted-foreground">{t('worldBackup.worldHint')}</p>
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor={`${id}-plugins`}>{t('worldBackup.plugins')}</Label>
                  <Textarea id={`${id}-plugins`} value={plugins} rows={3} className="font-mono" spellCheck={false} placeholder="plugins/Map/tiles"
                    onChange={(e) => setPlugins(e.target.value)} aria-describedby={`${id}-pluginsHint`} />
                  <p id={`${id}-pluginsHint`} className="text-xs text-muted-foreground">{t('worldBackup.pluginHint')}</p>
                </div>
              </div>
              <div className="grid gap-3 border-t pt-3 sm:grid-cols-3">
                <div className="flex items-center gap-2">
                  <Switch id={`${id}-enabled`} checked={enabled} onCheckedChange={setEnabled} />
                  <Label htmlFor={`${id}-enabled`}>{t('worldBackup.schedule')}</Label>
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor={`${id}-interval`}>{t('worldBackup.interval')}</Label>
                  <Input id={`${id}-interval`} type="number" min={15} max={43200} value={interval} onChange={(e) => setIntervalMinutes(e.target.value)} />
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor={`${id}-keep`}>{t('worldBackup.keepLast')}</Label>
                  <Input id={`${id}-keep`} type="number" min={0} max={1000} value={keep} onChange={(e) => setKeep(e.target.value)} />
                </div>
              </div>
              <p className="text-xs text-muted-foreground">{t('worldBackup.retentionHint')}</p>
            </fieldset>
          </form>
        </ScrollableDialogBody>
        {submitted && invalid ? (
          <p role="alert" className="text-sm text-destructive">{t(`worldBackup.validation.${invalid}`)}</p>
        ) : error && !confirming && <p role="alert" className="text-sm text-destructive">{t([`worldBackup.errors.${error}`, 'worldBackup.errors.INTERNAL_ERROR'])}</p>}
        <DialogFooter>
          <Button variant="outline" disabled={save.isPending} onClick={onClose}>{t('common.cancel')}</Button>
          <Button type="submit" form={id} disabled={loading || storageError || !choices.length || save.isPending || error === 'POLICY_CHANGED'}>
            {t('common.save')}
          </Button>
        </DialogFooter>
      </DialogContent>
      <DangerConfirm
        open={confirming}
        title={t('worldBackup.confirmTitle')}
        description={t('worldBackup.confirmScope', { name: instance.name, storage: storage?.name, count: settings.keepLast })}
        confirmLabel={t('worldBackup.confirmSave')}
        pending={save.isPending}
        onCancel={() => { if (!save.isPending) setConfirming(false) }}
        onConfirm={() => submit(true)}
      />
    </Dialog>
  )
}
