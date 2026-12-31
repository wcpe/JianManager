import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@jianmanager/ui/components/table'
import {
  ScrollableDialogBody,
  scrollableDialogContentClass,
} from '@jianmanager/ui/components/scrollable-dialog'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Button } from '@jianmanager/ui/components/button'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Combobox, type ComboboxOption } from '@jianmanager/ui/components/combobox'
import { FieldLabel, FieldError } from '@jianmanager/ui/components/field-label'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { validateHost } from '@/lib/shared/form-validation'
import type { ProxyRegistration, ProxyResyncResult, RegisterProxyBackendPayload } from '@/lib/instances/proxy-registration'

/** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
export type ProxyNotice = (kind: 'success' | 'warning' | 'error', message: string) => void

/** 可选后端（外壳已排除已注册的）。 */
export interface BackendCandidate {
  id: number
  name: string
  serverPort?: number
}

/** 
 * 代理后端注册管理：把已有 backend 注册进代理，编辑 alias/priority/forced-host，并可 resync。
 *
 * 受控视图：不取数、不发请求、不弹 toast —— 注册项与候选后端由外壳注入，
 * 三个动作经回调上报。错误码到文案的映射（ALIAS_CONFLICT / ALREADY_REGISTERED）与
 * 表单校验这些**本组件自己的语义**留在视图内。
 */
export interface ProxyRegistrationsDialogProps {
  proxyName: string
  onClose: () => void
  /** 已注册后端（含后端名回填）。 */
  registrations: ProxyRegistration[]
  /** 可选后端。 */
  candidates: BackendCandidate[]
  /** 注册后端；成功可回 warning，失败抛错（视图按 error 码映射文案）。 */
  onRegister: (payload: RegisterProxyBackendPayload) => Promise<{ warning?: string }>
  /** 取消注册。 */
  onUnregister: (registrationId: number) => Promise<void>
  /** 重新同步。 */
  onResync: () => Promise<ProxyResyncResult>
  /** 提示通道。 */
  notify: ProxyNotice
}

export default function ProxyRegistrationsDialog({
  proxyName,
  onClose,
  registrations,
  candidates,
  onRegister,
  onUnregister,
  onResync,
  notify,
}: ProxyRegistrationsDialogProps) {
  const { t } = useTranslation()

  const [backendId, setBackendId] = useState('')
  const [alias, setAlias] = useState('')
  const [forcedHost, setForcedHost] = useState('')
  const [restricted, setRestricted] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [resyncing, setResyncing] = useState(false)

  const [removing, setRemoving] = useState<ProxyRegistration | null>(null)
  const [unregistering, setUnregistering] = useState(false)
  const busy = resyncing || submitting || unregistering
  const unregister = async () => {
    if (!removing || busy) return
    setUnregistering(true)
    try {
      await onUnregister(removing.id)
      notify('success', t('proxy.unregistered'))
      setRemoving(null)
    } catch (err) {
      const body = (err as { response?: { data?: { message?: string } } })?.response?.data
      notify('error', body?.message || t('proxy.unregisterFailed'))
    } finally {
      setUnregistering(false)
    }
  }

  const backendOptions: ComboboxOption[] = candidates.map((b) => ({
    value: String(b.id),
    label: `${b.name} (:${b.serverPort})`,
  }))
  const forcedHostError = validateHost(forcedHost)

  const add = async (e: FormEvent) => {
    e.preventDefault()
    if (busy || !backendOptions.some(option => option.value === backendId) || forcedHostError) return
    setSubmitting(true)
    try {
      const resp = await onRegister({
        backendId: Number(backendId),
        alias: alias.trim() || undefined,
        forcedHost: forcedHost.trim() || undefined,
        restricted,
      })
      notify('success', t('proxy.registered'))
      if (resp?.warning) notify('warning', resp.warning)
      setBackendId(''); setAlias(''); setForcedHost(''); setRestricted(false)
    } catch (err) {
      const body = (err as { response?: { data?: { error?: string; message?: string } } })?.response?.data
      const code = body?.error
      notify(
        'error',
        code === 'ALIAS_CONFLICT'
          ? t('proxy.aliasConflict')
          : code === 'ALREADY_REGISTERED'
            ? t('proxy.alreadyRegistered')
            : body?.message || t('common.error'),
      )
    } finally {
      setSubmitting(false)
    }
  }

  const doResync = async () => {
    if (busy) return
    setResyncing(true)
    try {
      const data = await onResync()
      if (data.secretConsistent === false) notify('warning', t('proxy.secretInconsistent'))
      else notify('success', t('proxy.resynced'))
      ;(data.warnings || []).forEach((w) => notify('warning', w))
    } catch {
      notify('error', t('proxy.resyncFailed'))
    } finally {
      setResyncing(false)
    }
  }

  return (
    <Dialog open onOpenChange={(next) => { if (!next) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-2xl`} showCloseButton={false}>
        <DialogHeader>
          <div className="flex flex-col items-stretch gap-2 sm:flex-row sm:items-center sm:justify-between">
            <DialogTitle className="min-w-0 text-left leading-snug [overflow-wrap:anywhere]">{t('proxy.manageTitle', { name: proxyName })}</DialogTitle>
            <div className="flex shrink-0 items-center justify-between gap-3 max-sm:[&_button]:min-h-9">
              <Button type="button" size="xs" variant="outline" onClick={doResync} disabled={busy}>
                {t('proxy.resync')}
              </Button>
              <Button type="button" size="xs" variant="ghost" onClick={onClose} className="text-muted-foreground">
                {t('common.close')}
              </Button>
            </div>
          </div>
        </DialogHeader>

        <ScrollableDialogBody className="space-y-4 py-2">
          <div className="mb-4 rounded-md border">
            <Table className="table-fixed max-sm:block">
              <TableHeader className="bg-muted/50 max-sm:hidden">
                <TableRow>
                  <TableHead>{t('proxy.alias')}</TableHead>
                  <TableHead>{t('proxy.backend')}</TableHead>
                  <TableHead className="w-20">{t('proxy.priority')}</TableHead>
                  <TableHead>{t('proxy.forcedHost')}</TableHead>
                  <TableHead className="w-24 text-right">{t('common.actions')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody className="max-sm:block">
                {registrations.map((r) => (
                  <TableRow
                    key={r.id}
                    className="max-sm:grid max-sm:grid-cols-[minmax(0,1fr)_auto] max-sm:items-center max-sm:gap-x-2 max-sm:p-3 max-sm:[&_td]:h-auto max-sm:[&_td]:border-0 max-sm:[&_td]:p-0 [&_td]:whitespace-normal [&_td]:[overflow-wrap:anywhere]"
                  >
                    <TableCell className="font-medium">{r.alias}</TableCell>
                    <TableCell className="max-sm:col-start-1 max-sm:text-muted-foreground">
                      <span className="mr-1 sm:hidden">{t('proxy.backend')}</span>
                      {r.backend?.name || `#${r.backendId}`}
                    </TableCell>
                    <TableCell className="max-sm:col-start-1 max-sm:text-muted-foreground">
                      <span className="mr-1 sm:hidden">{t('proxy.priority')}</span>{r.priority}
                    </TableCell>
                    <TableCell className="text-muted-foreground max-sm:col-span-2">
                      <span className="mr-1 sm:hidden">{t('proxy.forcedHost')}</span>
                      {r.forcedHost || '--'}
                    </TableCell>
                    <TableCell className="text-right max-sm:col-start-2 max-sm:row-span-2 max-sm:row-start-1">
                      <Button
                        type="button" variant="ghost" size="sm" disabled={busy}
                        className="h-9 px-2 text-status-danger hover:text-status-danger"
                        onClick={() => setRemoving(r)}
                      >
                        {t('proxy.unregister')}
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
                {registrations.length === 0 && (
                  <TableRow className="max-sm:block">
                    <TableCell colSpan={5} className="text-center text-muted-foreground max-sm:block">{t('proxy.noBackends')}</TableCell>
                  </TableRow>
                )}
              </TableBody>
            </Table>
          </div>

          <h3 className="text-sm font-medium mb-2">{t('proxy.registerBackend')}</h3>
          <form onSubmit={add} className="grid grid-cols-1 items-start gap-3 sm:grid-cols-2">
            <div>
              <FieldLabel required className="text-xs text-muted-foreground font-normal">{t('proxy.backend')}</FieldLabel>
              <div className="mt-1">
                <Combobox
                  options={backendOptions}
                  value={backendId}
                  onChange={setBackendId}
                  allowCustom={false}
                  placeholder={t('proxy.selectBackend')}
                />
              </div>
            </div>
            <div>
              <FieldLabel className="text-xs text-muted-foreground font-normal">{t('proxy.alias')} ({t('proxy.aliasOptional')})</FieldLabel>
              <input aria-label={t('proxy.alias')} value={alias} onChange={(e) => setAlias(e.target.value)}
                className="w-full mt-1 px-3 py-2 border rounded-md bg-background text-sm" placeholder="lobby" />
            </div>
            <div>
              <FieldLabel className="text-xs text-muted-foreground font-normal">{t('proxy.forcedHost')}</FieldLabel>
              <input aria-label={t('proxy.forcedHost')} value={forcedHost} onChange={(e) => setForcedHost(e.target.value)}
                aria-invalid={!!forcedHostError}
                className="w-full mt-1 px-3 py-2 border rounded-md bg-background text-sm aria-invalid:border-destructive" placeholder="play.example.com" />
              <FieldError error={forcedHostError} />
            </div>
            <div className="flex items-center justify-between sm:pt-6">
              <label className="flex items-center gap-2 text-sm">
                <Checkbox checked={restricted} onCheckedChange={(v) => setRestricted(v === true)} aria-label={t('proxy.restricted')} />
                {t('proxy.restricted')}
              </label>
              <Button type="submit" size="sm" className="max-sm:h-10 max-sm:min-w-24" disabled={busy || !backendOptions.some(option => option.value === backendId) || !!forcedHostError}>
                {t('proxy.register')}
              </Button>
            </div>
          </form>
        </ScrollableDialogBody>
      </DialogContent>
      {removing && (
        <DangerConfirm
          open
          title={t('proxy.unregisterTitle', { name: removing.alias })}
          description={t('proxy.unregisterHint', { proxy: proxyName })}
          confirmLabel={t('proxy.confirmUnregister')}
          pending={unregistering}
          onCancel={() => { if (!unregistering) setRemoving(null) }}
          onConfirm={() => void unregister()}
        />
      )}
    </Dialog>
  )
}
