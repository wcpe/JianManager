import { useState, type FormEvent } from 'react'
import { validatePort } from '@/lib/shared/form-validation'
import { useTranslation } from 'react-i18next'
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
import { FieldLabel } from '@jianmanager/ui/components/field-label'
import { Input } from '@jianmanager/ui/components/input'
import { Combobox, type ComboboxOption } from '@jianmanager/ui/components/combobox'
import { Switch } from '@jianmanager/ui/components/switch'

/** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
export type EditInstanceConfigNotice = (kind: 'success' | 'error', message: string) => void

type ConfigChange = {
  name?: string
  serverPort?: number
  startCommand?: string
  jdkId?: number
  autoRestart?: boolean
  consoleEncoding?: string
}

/**
 * 名称与端口是登记信息，启动参数在下次启动时生效。
 * 重绑 JDK 是「实例未绑定 JDK / Java 版本不符崩溃」的解药——给已建实例补绑合适大版本的 JDK。
 *
 * 受控视图：不取数、不发请求、不弹 toast —— 可绑 JDK 选项由外壳按节点取好注入，
 * 保存经 `onSave` 上报。本地编辑态、「留空=解绑」的语义、成功才关窗留在视图内。
 */
export interface EditInstanceConfigDialogProps {
  instanceName: string
  /** 仅 Minecraft 显示，0 表示未登记。 */
  serverPort?: number
  portEditable?: boolean
  startCommand: string
  /** 当前绑定的 JDK id（0=未绑定/系统默认）。 */
  jdkId: number
  autoRestart: boolean
  /** 控制台编码显式配置（auto/utf8/gbk；缺省按 auto 展示）。 */
  consoleEncoding?: string
  onClose: () => void
  /** 可绑定的 JDK 选项（外壳按实例所属节点取）。 */
  jdkOptions: ComboboxOption[]
  /** 保存。失败请抛错，视图取服务端 message 提示；成功后视图自行关窗。 */
  onSave: (payload: ConfigChange) => Promise<void>
  /** 提示通道。 */
  notify: EditInstanceConfigNotice
}

export default function EditInstanceConfigDialog({
  instanceName,
  serverPort,
  portEditable = false,
  startCommand,
  jdkId,
  autoRestart,
  consoleEncoding,
  onClose,
  jdkOptions,
  onSave,
  notify,
}: EditInstanceConfigDialogProps) {
  const { t } = useTranslation()

  const [name, setName] = useState(instanceName)
  const [port, setPort] = useState(serverPort ? String(serverPort) : '')
  const [saveError, setSaveError] = useState('')
  const [cmd, setCmd] = useState(startCommand)
  const [jdk, setJdk] = useState(jdkId ? String(jdkId) : '')
  const [restart, setRestart] = useState(autoRestart)
  const [encoding, setEncoding] = useState(consoleEncoding || 'auto')
  const [saving, setSaving] = useState(false)

  // 轮询期间实例配置可能被其他人更新，未触碰的字段不能用打开对话框时的快照回写。
  const changes: ConfigChange = {}
  if (name.trim() !== instanceName) changes.name = name.trim()
  if (portEditable && serverPort !== undefined && Number(port) !== serverPort) changes.serverPort = Number(port)
  if (cmd !== startCommand) changes.startCommand = cmd
  if (Number(jdk) !== jdkId) changes.jdkId = Number(jdk)
  if (restart !== autoRestart) changes.autoRestart = restart
  if (encoding !== (consoleEncoding || 'auto')) changes.consoleEncoding = encoding

  // 镜像的 entrypoint 可自行启动；已有非空命令不能意外清空。
  const cmdEmpty = !cmd.trim() && !!startCommand.trim()
  const invalidPort = portEditable && (!!validatePort(port) || (!!serverPort && !port.trim()))
  const canSubmit = Object.keys(changes).length > 0 && !!name.trim() && !cmdEmpty && !invalidPort && !saving

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!canSubmit) return
    setSaving(true)
    setSaveError('')
    try {
      await onSave(changes)
      notify('success', t('instances.configSaved'))
      onClose()
    } catch (err) {
      const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
      const message = msg || t('instances.configSaveFailed')
      setSaveError(message)
      notify('error', message)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open onOpenChange={(next) => { if (!next && !saving) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-lg`}>
        <DialogHeader>
          <DialogTitle className="min-w-0 pr-5 text-left leading-snug [overflow-wrap:anywhere]">{t('instances.editConfigTitle', { name: instanceName })}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
          <ScrollableDialogBody className="space-y-4">
            <div className={serverPort === undefined ? '' : 'grid grid-cols-1 gap-3 sm:grid-cols-[1fr_8rem]'}>
              <div className="min-w-0">
                <FieldLabel htmlFor="edit-instance-name">{t('instances.instanceName')}</FieldLabel>
                <Input
                  id="edit-instance-name" value={name} maxLength={128}
                  aria-required="true" aria-invalid={!name.trim()}
                  onChange={event => setName(event.target.value)} className="mt-1"
                />
                {!name.trim() && <p className="mt-1 text-xs text-status-danger">{t('validation.required')}</p>}
              </div>
              {serverPort !== undefined && (
                <div>
                  <FieldLabel htmlFor="edit-instance-port">{t('instances.serverPort')}</FieldLabel>
                  <Input
                    id="edit-instance-port" inputMode="numeric" value={port} placeholder="25565"
                    className="mt-1 tabular-nums" disabled={!portEditable}
                    onChange={event => setPort(event.target.value)}
                    aria-invalid={invalidPort} aria-describedby="edit-instance-port-hint"
                  />
                </div>
              )}
            </div>
            {serverPort !== undefined && (
              <p id="edit-instance-port-hint" className={invalidPort ? 'text-xs text-status-danger' : 'text-xs text-muted-foreground'}>
                {invalidPort ? t('instances.serverPortInvalid') : portEditable ? t('instances.editPortHint') : t('instances.stopBeforeEditPort')}
              </p>
            )}
            <div>
              <FieldLabel htmlFor="edit-instance-command">{t('instanceDetail.startCommand')}</FieldLabel>
              <Input
                id="edit-instance-command"
                value={cmd}
                onChange={(e) => setCmd(e.target.value)}
                className="mt-1 w-full font-mono text-sm"
                placeholder="java -Xmx2G -jar server.jar nogui"
                aria-invalid={cmdEmpty || undefined}
                aria-describedby={cmdEmpty ? 'edit-instance-cmd-error' : undefined}
              />
              {cmdEmpty && (
                <p id="edit-instance-cmd-error" className="mt-1 text-xs text-status-danger">
                  {t('instances.startCommandRequired', '启动命令不能为空，否则实例无法启动')}
                </p>
              )}
            </div>
            <div>
              <FieldLabel>{t('instances.jdkBinding')}</FieldLabel>
              <div className="mt-1">
                <Combobox
                  options={[{ value: '0', label: t('instances.jdkSystemDefault') }, ...jdkOptions]}
                  value={jdk}
                  onChange={setJdk}
                  allowCustom={false}
                  placeholder={t('instances.jdkSystemDefault')}
                />
              </div>
              <p className="mt-1 text-xs text-muted-foreground">{t('instances.jdkBindingHint')}</p>
            </div>
            <div>
              <FieldLabel>{t('instances.consoleEncoding', '控制台编码')}</FieldLabel>
              <div className="mt-1">
                <Combobox
                  options={[
                    { value: 'auto', label: t('instances.consoleEncodingAuto', '自动（类型记忆 + 自动判定）') },
                    { value: 'utf8', label: 'UTF-8' },
                    { value: 'gbk', label: 'GBK' },
                  ]}
                  value={encoding}
                  onChange={setEncoding}
                  allowCustom={false}
                />
              </div>
              <p className="mt-1 text-xs text-muted-foreground">
                {t('instances.consoleEncodingHint', '老中文服控制台乱码时选 GBK；同类型服务器的判定结论会被记忆，通常无需逐台配置。变更对下次启动生效。')}
              </p>
            </div>
            <div className="flex items-center gap-2 text-sm">
              {/* 开关语义（启用/禁用）用 Switch；标签用 id + aria-labelledby 关联，
                  不再依赖 label 包裹——Radix Switch 渲染的是 button，包在 label 里点文字不会翻转。 */}
              <Switch id="edit-instance-auto-restart" checked={restart} onCheckedChange={setRestart} />
              <label htmlFor="edit-instance-auto-restart" className="cursor-pointer">
                {t('instanceDetail.autoRestart')}
              </label>
            </div>
          </ScrollableDialogBody>
          {saveError && <p role="alert" className="mt-2 break-words text-sm text-status-danger">{saveError}</p>}
          <DialogFooter className="pt-4">
            <Button type="button" variant="outline" disabled={saving} onClick={onClose}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={!canSubmit}>
              {saving ? t('common.saving') : t('common.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
