import { useId, useState, type ReactNode, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Copy } from 'lucide-react'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@jianmanager/ui/components/tabs'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { copyToClipboard } from '@/lib/shared/clipboard'

/** 
 * 一次性 enrollment token 的签发结果（本组件所需的最小结构）。
 *
 * 外壳直接传 `@/api/nodes` 的 `IssuedEnrollToken` 会结构兼容，故无需把该 API 类型迁进包。
 */
export interface IssuedEnrollTokenView {
  workerTLS?: boolean
  token: string
  /** 签发时指定的节点名（可空：留空则由 Worker 自动上报）。 */
  nodeName?: string
  /** CP 的 gRPC 地址（手动连接路径用）。 */
  controlPlaneGrpc: string
  /** 安装脚本基址（手动分步下载用）。 */
  scriptBaseUrl: string
  installCommandLinux: string
  installCommandWindows: string
  /** 过期时间（可被 `new Date()` 解析）。 */
  expiresAt: string | number | Date
}

/** 复制按钮：写剪贴板（兼容 HTTP 非安全上下文），结果上报给外壳决定提示。 */
function CopyButton({ text, label, onResult }: { text: string; label: string; onResult?: (ok: boolean) => void }) {
  const copy = async () => {
    const ok = await copyToClipboard(text)
    onResult?.(ok)
  }
  return (
    <Button type="button" variant="outline" size="sm" onClick={() => void copy()} className="shrink-0">
      <Copy className="size-4" /> {label}
    </Button>
  )
}

/** 一键命令展示块：标题 + 等宽命令 + 复制按钮。 */
function CommandBlock({ title, command, onCopyResult }: { title: string; command: string; onCopyResult?: (ok: boolean) => void }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-1">
      <div className="text-xs font-medium text-muted-foreground">{title}</div>
      <div className="flex items-start gap-2 rounded-md border bg-muted/50 p-2">
        <code className="min-w-0 flex-1 break-all font-mono text-xs leading-relaxed">{command}</code>
        <CopyButton text={command} label={t('nodes.enroll.copy', '复制')} onResult={onCopyResult} />
      </div>
    </div>
  )
}

// 节点名常带中文与空格。两种安装方式必须保留为一个参数。
const linuxArg = (value: string) => "'" + value.replaceAll("'", "'\"'\"'") + "'"
const windowsArg = (value: string) => "'" + value.replaceAll("'", "''") + "'"

/** 单条手动步骤：序号说明 + 等宽命令 + 复制按钮（分步兜底，便于先审脚本再执行 / 管道被拦时用）。 */
function ManualStep({ label, command, onCopyResult }: { label: string; command: string; onCopyResult?: (ok: boolean) => void }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-1">
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className="flex items-start gap-2 rounded-md border bg-muted/40 p-2">
        <code className="min-w-0 flex-1 break-all font-mono text-xs leading-relaxed">{command}</code>
        <CopyButton text={command} label={t('nodes.enroll.copy', '复制')} onResult={onCopyResult} />
      </div>
    </div>
  )
}

/** 
 * 手动安装步骤段：把一键命令拆成「下载脚本 → 执行（带参数）」分步兜底。
 * 适用 `curl … | sh` 管道被策略拦截、或运维想先审脚本再执行的场景。
 */
function ManualInstallSection({ issued, onCopyResult }: { issued: IssuedEnrollTokenView; onCopyResult?: (ok: boolean) => void }) {
  const { t } = useTranslation()
  const base = issued.scriptBaseUrl
  const grpc = issued.controlPlaneGrpc
  const token = issued.token
  const name = issued.nodeName

  const linuxDownload = `curl -fsSL ${linuxArg(base + '/install-worker.sh')} -o install-worker.sh`
  const linuxRun = `sh install-worker.sh --control-plane ${linuxArg(grpc)} --token ${token}${name ? ` --name ${linuxArg(name)}` : ''}`
  const winDownload = `iwr ${windowsArg(base + '/install-worker.ps1')} -UseBasicParsing -OutFile install-worker.ps1`
  const winRun = `.\\install-worker.ps1 -ControlPlane ${windowsArg(grpc)} -Token ${token}${name ? ` -Name ${windowsArg(name)}` : ''}`

  return (
    <details className="rounded-md border bg-muted/20 p-2">
      <summary className="cursor-pointer text-xs font-medium text-muted-foreground hover:text-foreground">
        {t('nodes.enroll.manualTitle', '手动安装步骤（分步兜底 / 先审脚本）')}
      </summary>
      <div className="space-y-3 pt-2">
        <div className="space-y-2">
          <div className="text-xs font-medium">{t('nodes.enroll.linux', 'Linux / macOS')}</div>
          <ManualStep label={t('nodes.enroll.manualStep1', '① 下载脚本')} command={linuxDownload} onCopyResult={onCopyResult} />
          <ManualStep label={t('nodes.enroll.manualStep2', '② 执行（带参数）')} command={linuxRun} onCopyResult={onCopyResult} />
        </div>
        <div className="space-y-2">
          <div className="text-xs font-medium">{t('nodes.enroll.windows', 'Windows (PowerShell)')}</div>
          <ManualStep label={t('nodes.enroll.manualStep1', '① 下载脚本')} command={winDownload} onCopyResult={onCopyResult} />
          <ManualStep label={t('nodes.enroll.manualStep2', '② 执行（带参数）')} command={winRun} onCopyResult={onCopyResult} />
        </div>
      </div>
    </details>
  )
}

/** 自动安装 Tab：一键脚本（Linux/Windows）+ 手动分步兜底 + 公网源未配置提示。 */
function AutoInstallTab({ issued, onCopyResult }: { issued: IssuedEnrollTokenView; onCopyResult?: (ok: boolean) => void }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-3">
      <p className="text-xs text-muted-foreground">{t('nodes.enroll.tabAutoDesc')}</p>
      <CommandBlock title={t('nodes.enroll.linux', 'Linux / macOS')} command={issued.installCommandLinux} onCopyResult={onCopyResult} />
      <CommandBlock title={t('nodes.enroll.windows', 'Windows (PowerShell)')} command={issued.installCommandWindows} onCopyResult={onCopyResult} />
      <ManualInstallSection issued={issued} onCopyResult={onCopyResult} />
      {/*
        【为什么这一处不换成 Alert 的 warning 档】原样式虽有 status-warning 的淡底与描边，但文字是
        `text-muted-foreground`（灰字）而非 status-warning——**这是刻意的**：换 Alert 会把文字一并染成
        琥珀色，让它从「补充说明」升级成「警告」，凭空提高这条信息的优先级。
        内容也印证这个判断：这句讲的是"万一公网源没配好可以怎么办"（追加 --binary 参数），
        是前置条件说明而非错误或风险告警；上方那两条一键命令才是本 Tab 的主体。
        Alert 组件没有「淡底 + 灰字」这一档，硬套只能在 warning 上再改回灰字，
        等于把变体的语义又抹掉——所以保留手写块，仅记录判断依据避免后续反复。
      */}
      <div className="rounded-md border border-status-warning/40 bg-status-warning/10 p-2 text-xs text-muted-foreground">
        {t('nodes.enroll.hint', '公网下载源未配置时，请先把 Worker 二进制拷到目标机器，并在命令末尾追加 --binary <路径>（Windows 用 -Binary <路径>）。')}
      </div>
    </div>
  )
}

/** 
 * 手动连接 Tab：面向「Worker 二进制已自行部署」的场景。
 * 展示 CP 地址 + 一次性 token + 启动命令，复用同一签发结果，不走安装脚本。
 */
function ManualConnectTab({ issued, onCopyResult }: { issued: IssuedEnrollTokenView; onCopyResult?: (ok: boolean) => void }) {
  const { t } = useTranslation()
  const grpc = issued.controlPlaneGrpc
  const token = issued.token
  const name = issued.nodeName

  // 与 install 脚本最终调起的 worker 参数一致：直接以 CP 地址 + token 启动即注册上线。
  const linuxRun = `worker --control-plane ${linuxArg(grpc)} --token ${token}${name ? ` --name ${linuxArg(name)}` : ''}`
  const winRun = `.\\worker.exe --control-plane ${windowsArg(grpc)} --token ${token}${name ? ` --name ${windowsArg(name)}` : ''}`

  return (
    <div className="space-y-3">
      <p className="text-xs text-muted-foreground">{t('nodes.enroll.tabManualDesc')}</p>
      <CommandBlock title={t('nodes.enroll.manualConnectStep1')} command={grpc} onCopyResult={onCopyResult} />
      <CommandBlock title={t('nodes.enroll.manualConnectStep2')} command={token} onCopyResult={onCopyResult} />
      <div className="space-y-2">
        <div className="text-xs font-medium text-muted-foreground">{t('nodes.enroll.manualConnectStep3')}</div>
        <CommandBlock title={t('nodes.enroll.linux', 'Linux / macOS')} command={linuxRun} onCopyResult={onCopyResult} />
        <CommandBlock title={t('nodes.enroll.windows', 'Windows (PowerShell)')} command={winRun} onCopyResult={onCopyResult} />
      </div>
      {/* 同 AutoInstallTab 的判断：token 有效期属操作前提说明（灰字），不是警告，保留手写块不套 warning。 */}
      <div className="rounded-md border border-status-warning/40 bg-status-warning/10 p-2 text-xs text-muted-foreground">
        {t('nodes.enroll.manualConnectHint')}
      </div>
    </div>
  )
}

/** 
 * 「添加节点」向导对话框：签发一次性 enrollment token，提供「自动安装 / 手动连接」两条上线路径。
 *
 * 受控视图：**不取数、不发请求、不弹 toast**。
 * - 签发经 `onIssue` 上报，且**回传签发结果**——一次性凭据要交回视图才能展示（关掉就再也看不到）；
 * - 「生成中 / 已签发」两态与节点名、有效期草稿都留在组件内（纯 UI 状态）；
 * - 复制反馈经 `onCopyResult` 上报，提示文案由外壳决定。
 */
export interface AddNodeDialogProps {
  /** 是否打开。 */
  open: boolean
  /** 关闭回调（视图会先重置自身草稿）。 */
  onClose: () => void
  /** 签发一次性安装凭据。成功回传结果；失败回 null（视图保持表单态）。 */
  onIssue: (req: { nodeName?: string; ttlMinutes: number }) => Promise<IssuedEnrollTokenView | null>
  /** 复制结果上报（由外壳决定提示文案）。 */
  onCopyResult?: (ok: boolean) => void
  /** 签发在途：禁用提交按钮。 */
  issuing?: boolean
  pendingEnrollments?: ReactNode
  secure?: boolean
}

export default function AddNodeDialog({ open, onClose, onIssue, onCopyResult, issuing = false, pendingEnrollments, secure }: AddNodeDialogProps) {
  const { t } = useTranslation()
  const [nodeName, setNodeName] = useState('')
  const id = useId()
  const [ttl, setTtl] = useState('30')
  const ttlMinutes = Number(ttl)
  const validTTL = Number.isInteger(ttlMinutes) && ttlMinutes >= 1 && ttlMinutes <= 1440
  const [issued, setIssued] = useState<IssuedEnrollTokenView | null>(null)

  const reset = () => {
    setNodeName('')
    setTtl('30')
    setIssued(null)
  }

  const handleClose = () => {
    if (issuing) return
    reset()
    onClose()
  }

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault()
    if (issuing || !validTTL) return
    const res = await onIssue({ nodeName: nodeName.trim() || undefined, ttlMinutes })
    // 失败时保持表单态，用户可修正后重试（提示由外壳给出）。
    if (res) setIssued(res)
  }

  return (
    <Dialog open={open} onOpenChange={(v: boolean) => { if (!v) handleClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-2xl`}>
        {issued === null ? (
          <form onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
            <DialogHeader>
              <DialogTitle>{t('nodes.enroll.addTitle', '添加节点')}</DialogTitle>
              <DialogDescription>
                {secure ? t('guide.tlsTip') : t('nodes.enroll.addDesc', '签发一次性安装凭据，在目标机器粘贴执行一键命令即可自动注册上线。')}
              </DialogDescription>
            </DialogHeader>
            <ScrollableDialogBody className="space-y-3 py-2">
              <div className="space-y-1">
                <label htmlFor={id + '-name'} className="text-sm font-medium">{t('nodes.enroll.nodeName', '节点名（可选）')}</label>
                <Input
                  id={id + '-name'}
                  maxLength={128}
                  disabled={issuing}
                  value={nodeName}
                  onChange={(e) => setNodeName(e.target.value)}
                  placeholder={t('nodes.enroll.nodeNamePlaceholder', '留空则由 Worker 自动上报')}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor={id + '-ttl'} className="text-sm font-medium">{t('nodes.enroll.ttl', '有效期（分钟）')}</label>
                <Input
                  id={id + '-ttl'}
                  type="number"
                  inputMode="numeric"
                  required
                  disabled={issuing}
                  aria-invalid={!validTTL}
                  aria-describedby={id + '-range'}
                  min={1}
                  max={1440}
                  value={ttl}
                  onChange={(e) => setTtl(e.target.value)}
                />
                <p id={id + '-range'} className={validTTL ? 'text-xs text-muted-foreground' : 'text-xs text-destructive'}>
                  {t('nodes.enrollTimeRange')}
                </p>
              </div>
              {pendingEnrollments}
            </ScrollableDialogBody>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={handleClose} disabled={issuing}>
                {t('common.cancel', '取消')}
              </Button>
              <Button type="submit" disabled={issuing || !validTTL}>
                {secure ? t('guide.issue') : t('nodes.enroll.generate', '生成一键命令')}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <>
            <DialogHeader>
              <DialogTitle>{issued.workerTLS ? t('guide.setup') : t('nodes.enroll.resultTitle', '一键安装命令（仅此一次）')}</DialogTitle>
              <DialogDescription>
                {issued.workerTLS ? t('guide.tlsTip') : t('nodes.enroll.resultDesc', '请立即复制保存。凭据一次性且限时，关闭后无法再次查看完整命令。')}
              </DialogDescription>
            </DialogHeader>
            <ScrollableDialogBody className="space-y-3 py-1">
              <div className="break-all text-xs text-muted-foreground">
                {t('nodes.enroll.expiresAt', '过期时间')}: {new Date(issued.expiresAt).toLocaleString()}
                {issued.nodeName && <> · {t('nodes.enroll.nodeName', '节点名')}: {issued.nodeName}</>}
              </div>
              {issued.workerTLS ? <SecureConnect issued={issued} onCopyResult={onCopyResult} /> : <Tabs defaultValue="auto" className="gap-3">
                <TabsList className="self-start">
                  <TabsTrigger value="auto">{t('nodes.enroll.tabAuto')}</TabsTrigger>
                  <TabsTrigger value="manual">{t('nodes.enroll.tabManual')}</TabsTrigger>
                </TabsList>
                <TabsContent value="auto">
                  <AutoInstallTab issued={issued} onCopyResult={onCopyResult} />
                </TabsContent>
                <TabsContent value="manual">
                  <ManualConnectTab issued={issued} onCopyResult={onCopyResult} />
                </TabsContent>
              </Tabs>}
            </ScrollableDialogBody>
            <DialogFooter>
              <Button onClick={handleClose}>{t('common.close', '关闭')}</Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}

function SecureConnect({ issued, onCopyResult }: { issued: IssuedEnrollTokenView; onCopyResult?: (ok: boolean) => void }) {
  const { t } = useTranslation()
  const [privateCA, setPrivateCA] = useState(false)
  const ca = privateCA ? ' --grpc-tls-ca-file panel-ca.pem' : ''
  const flags = (quote: (v: string) => string) => ' --grpc-tls' + ca + ' --control-plane ' + quote(issued.controlPlaneGrpc) +
    (issued.nodeName ? ' --name ' + quote(issued.nodeName) : '')
  return <div className="space-y-3 text-sm">
    <p>{t('guide.stepOne')}</p>
    <code className="break-all">{issued.controlPlaneGrpc}</code>
    <label className="flex items-center gap-2">
      <input type="checkbox" checked={privateCA} onChange={e => setPrivateCA(e.target.checked)} />{t('guide.privateCA')}
    </label>
    {privateCA && <p>{t('guide.cafile')}</p>}
    <p>{t('guide.stepTwo')}</p>
    <CommandBlock title={t('nodes.enroll.linux')} command={'./worker' + flags(linuxArg)} onCopyResult={onCopyResult} />
    <CommandBlock title={t('nodes.enroll.windows')} command={'.\\worker.exe' + flags(windowsArg)} onCopyResult={onCopyResult} />
    <p>{t('guide.stepThree')}</p>
    <CopyButton text={issued.token} label={t('guide.copyOnce')} onResult={onCopyResult} />
    <p>{t('guide.stepFour')}</p>
  </div>
}
