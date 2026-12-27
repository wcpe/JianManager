import type { TFunction } from 'i18next'
import { useMemo, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { toast } from 'sonner'
import { Copy, Plus, Terminal } from 'lucide-react'
import {
  useUserTokens,
  useCreateUserToken,
  useRevokeUserToken,
  userTokenStatus,
  errMsg,
  type UserTokenInfo,
  type CreateUserTokenPayload,
} from '@/api/userTokens'
import { copyToClipboard } from '@/lib/shared/clipboard'
import { CAPABILITY_OPTIONS } from '@/api/agentTokens'
import { parseIdInput } from '@/components/views/agent/AgentTokensPageView'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { userTokenStatusLevel } from '@/lib/auth/status'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { Panel } from '@jianmanager/ui/components/panel'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@jianmanager/ui/components/table'

/**
 * 我的令牌。
 *
 * 与「Agent Token」页的区别：这里是**用户自助**的人类凭证（`jmut_`），
 * 任何登录用户都能看到自己名下的令牌并吊销；Agent Token 那页仅平台管理员可见。
 *
 * 明文只在创建成功后展示一次，关闭对话框即不可再查看——这是后端的硬约束，
 * 前端用一次性的 state 承载，不做持久化。
 */
export default function UserTokensPage() {
  const { t } = useTranslation()
  const listQ = useUserTokens()
  const createM = useCreateUserToken()
  const revokeM = useRevokeUserToken()

  const [showCreate, setShowCreate] = useState(false)
  const [revokeTarget, setRevokeTarget] = useState<UserTokenInfo | null>(null)
  /** 创建成功后的一次性明文；关闭对话框时清空。 */
  const [createdPlaintext, setCreatedPlaintext] = useState<string>('')

  const tokens = useMemo(() => listQ.data ?? [], [listQ.data])

  function handleCreate(payload: CreateUserTokenPayload) {
    createM.mutate(payload, {
      onSuccess: (res) => {
        setCreatedPlaintext(res.plaintext)
        toast.success(t('userTokens.created'))
      },
      onError: (e) => {
        toast.error(errMsg(e, t('userTokens.createFailed')))
      },
    })
  }

  function handleRevoke() {
    if (!revokeTarget) return
    revokeM.mutate(revokeTarget.id, {
      onSuccess: () => {
        toast.success(t('userTokens.revoked'))
        setRevokeTarget(null)
      },
      onError: (e) => {
        toast.error(errMsg(e, t('userTokens.revokeFailed')))
      },
    })
  }

  function closeCreate() {
    setShowCreate(false)
    setCreatedPlaintext('')
  }

  return (
    <div data-page="user-tokens" className="jm-page-stack space-y-4">
      <div className="jm-page-header">
        <div>
          <h1 className="jm-page-title">{t('userTokens.title')}</h1>
          <p className="jm-page-subtitle">{t('userTokens.subtitle')}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Link to="/approvals?view=mine" className="text-sm text-primary underline-offset-4 hover:underline">
            {t('approvals.mine')}
          </Link>
          <Button variant="outline" size="sm" onClick={() => setShowCreate(true)}>
            <Terminal className="size-4" /> {t('userTokens.cliHint')}
          </Button>
          <Button onClick={() => setShowCreate(true)}>
            <Plus className="size-4" /> {t('userTokens.create')}
          </Button>
        </div>
      </div>

      {listQ.isLoading ? (
        <p className="text-muted-foreground">{t('common.loading')}</p>
      ) : listQ.isError ? (
        <Panel>
          <p className="py-6 text-center text-sm text-muted-foreground">
            {errMsg(listQ.error, t('userTokens.loadFailed'))}
          </p>
        </Panel>
      ) : tokens.length === 0 ? (
        <Panel>
          <p className="py-6 text-center text-sm text-muted-foreground">{t('userTokens.empty')}</p>
        </Panel>
      ) : (
        <Panel bodyClassName="p-0">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('userTokens.col.name')}</TableHead>
                <TableHead>{t('userTokens.col.device')}</TableHead>
                <TableHead>{t('userTokens.col.prefix')}</TableHead>
                <TableHead>{t('userTokens.col.expires')}</TableHead>
                <TableHead>{t('userTokens.col.lastUsed')}</TableHead>
                <TableHead>{t('userTokens.col.status')}</TableHead>
                <TableHead className="w-28 text-right">{t('common.actions')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {tokens.map((tok) => {
                const status = userTokenStatus(tok)
                return (
                  <TableRow key={tok.id}>
                    <TableCell className="font-medium">{displayTokenName(tok.name, t)}</TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {tok.deviceLabel || '—'}
                    </TableCell>
                    <TableCell>
                      <code className="font-mono text-xs">{tok.tokenPrefix}…</code>
                    </TableCell>
                    <TableCell className="whitespace-nowrap text-xs tabular-nums">
                      {tok.expiresAt ? new Date(tok.expiresAt).toLocaleString() : '—'}
                    </TableCell>
                    <TableCell className="whitespace-nowrap text-xs tabular-nums text-muted-foreground">
                      {tok.lastUsedAt ? new Date(tok.lastUsedAt).toLocaleString() : '—'}
                    </TableCell>
                    <TableCell>
                      <StatusBadge level={userTokenStatusLevel(status)} label={t(`userTokens.status.${status}`)} />
                    </TableCell>
                    <TableCell className="text-right">
                      {status === 'active' && (
                        <Button
                          variant="outline"
                          size="sm"
                          className="text-destructive"
                          onClick={() => setRevokeTarget(tok)}
                        >
                          {t('userTokens.revoke')}
                        </Button>
                      )}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </Panel>
      )}

      <CreateUserTokenDialog
        open={showCreate}
        pending={createM.isPending}
        plaintext={createdPlaintext}
        onClose={closeCreate}
        onSubmit={handleCreate}
      />

      <DangerConfirm
        open={revokeTarget !== null}
        title={t('userTokens.revokeTitle')}
        description={t('userTokens.revokeBody', { name: revokeTarget?.name ?? '' })}
        confirmText={t('userTokens.revoke')}
        pending={revokeM.isPending}
        onCancel={() => setRevokeTarget(null)}
        onConfirm={handleRevoke}
      />
    </div>
  )
}

/** 状态到 StatusBadge 档位映射。 */
/** 令牌名展示：后端设备授权默认名存可本地化标记 `device:<label>`，按 UI 语言渲染。 */
function displayTokenName(name: string, t: TFunction): string {
  if (name === 'device:cli') return t('userTokens.deviceNameCli')
  if (name.startsWith('device:')) return t('userTokens.deviceName', { label: name.slice(7) })
  return name
}

/** 创建令牌对话框；创建成功后原地切换为「明文展示」视图。 */
function CreateUserTokenDialog({
  open,
  pending,
  plaintext,
  onClose,
  onSubmit,
}: {
  open: boolean
  pending: boolean
  plaintext: string
  onClose: () => void
  onSubmit: (payload: CreateUserTokenPayload) => void
}) {
  const { t } = useTranslation()
  const [name, setName] = useState('')
  const [capabilities, setCapabilities] = useState<string[]>([])
  const [nodeScope, setNodeScope] = useState('')
  const [instScope, setInstScope] = useState('')

  function toggleCapability(v: string, on: boolean) {
    setCapabilities((cur) => (on ? [...cur, v] : cur.filter((x) => x !== v)))
  }

  function handleSubmit(e: FormEvent) {
    e.preventDefault()
    const trimmed = name.trim()
    const nodeIds = parseIdInput(nodeScope)
    const instIds = parseIdInput(instScope)
    onSubmit({
      name: trimmed || t('userTokens.defaultName'),
      // 空数组 = 不限定（继承用户全部权限）；勾选后收窄为所选能力的交集。
      ...(capabilities.length ? { capabilities } : {}),
      ...(nodeIds.length ? { scopedNodeIds: nodeIds } : {}),
      ...(instIds.length ? { scopedInstanceIds: instIds } : {}),
    })
  }

  async function copyPlaintext() {
    const ok = await copyToClipboard(plaintext)
    toast[ok ? 'success' : 'error'](t(ok ? 'userTokens.copied' : 'userTokens.copyFailed'))
  }

  // 创建成功：只展示明文，不再显示表单。
  if (plaintext) {
    return (
      <Dialog open={open} onOpenChange={(v) => !v && onClose()}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('userTokens.createdTitle')}</DialogTitle>
            <DialogDescription>{t('userTokens.createdBody')}</DialogDescription>
          </DialogHeader>
          <div className="space-y-3">
            <div className="flex items-center gap-2">
              <code className="flex-1 break-all rounded-md border bg-muted px-3 py-2 font-mono text-xs">
                {plaintext}
              </code>
              <Button variant="outline" size="sm" onClick={copyPlaintext}>
                <Copy className="size-4" />
              </Button>
            </div>
            <p className="text-xs text-muted-foreground">{t('userTokens.onceOnly')}</p>
            <div className="rounded-md border bg-muted/40 p-3">
              <p className="mb-1 text-xs font-medium">{t('userTokens.usageTitle')}</p>
              <code className="block whitespace-pre-wrap font-mono text-[11px] text-muted-foreground">
                {'jm auth login --url <CP 地址>\n# 或\nexport JM_TOKEN=<上面这串>'}
              </code>
            </div>
          </div>
          <DialogFooter>
            <Button onClick={onClose}>{t('common.close')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    )
  }

  return (
    <Dialog open={open} onOpenChange={(v) => !v && onClose()}>
      <DialogContent>
        <form onSubmit={handleSubmit}>
          <DialogHeader>
            <DialogTitle>{t('userTokens.createTitle')}</DialogTitle>
            <DialogDescription>{t('userTokens.createBody')}</DialogDescription>
          </DialogHeader>
          <div className="space-y-3 py-3">
            <div className="space-y-1.5">
              <Label htmlFor="user-token-name">{t('userTokens.nameLabel')}</Label>
              <Input
                id="user-token-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('userTokens.namePlaceholder')}
                maxLength={128}
              />
              <p className="text-xs text-muted-foreground">{t('userTokens.nameHint')}</p>
            </div>
            <div className="space-y-1.5">
              <Label>{t('userTokens.capabilitiesLabel')}</Label>
              <p className="text-xs text-muted-foreground">{t('userTokens.capabilitiesHint')}</p>
              <div className="grid max-h-40 grid-cols-2 gap-x-3 gap-y-1 overflow-y-auto rounded-md border p-2">
                {CAPABILITY_OPTIONS.map((opt) => (
                  <label key={opt.value} className="flex items-center gap-1.5 text-xs">
                    <Checkbox
                      checked={capabilities.includes(opt.value)}
                      onCheckedChange={(v) => toggleCapability(opt.value, v === true)}
                      aria-label={t(opt.labelKey)}
                    />
                    <span>{t(opt.labelKey)}</span>
                  </label>
                ))}
              </div>
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label htmlFor="user-token-scope-nodes">{t('userTokens.scopeNodes')}</Label>
                <Input
                  id="user-token-scope-nodes"
                  value={nodeScope}
                  onChange={(e) => setNodeScope(e.target.value)}
                  placeholder={t('userTokens.scopePlaceholder')}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="user-token-scope-instances">{t('userTokens.scopeInstances')}</Label>
                <Input
                  id="user-token-scope-instances"
                  value={instScope}
                  onChange={(e) => setInstScope(e.target.value)}
                  placeholder={t('userTokens.scopePlaceholder')}
                />
              </div>
            </div>
            <p className="text-xs text-muted-foreground">{t('userTokens.scopeHint')}</p>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose} disabled={pending}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={pending}>
              {pending ? t('common.saving') : t('userTokens.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

