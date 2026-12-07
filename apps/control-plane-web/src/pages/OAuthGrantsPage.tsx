import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { KeyRound, ShieldOff } from 'lucide-react'
import { useOAuthGrants, useRevokeOAuthGrant, errMsg, type OAuthGrant } from '@/api/oauthGrants'
import { Panel } from '@jianmanager/ui/components/panel'
import { Button } from '@jianmanager/ui/components/button'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@jianmanager/ui/components/table'

/**
 * OAuth 授权管理。
 *
 * 回答一个问题：「有哪些外部客户端正在代表我访问 JM，我要不要收回」。
 *
 * 为什么必须能撤销：OAuth 的授权是委派性质——用户把一部分访问能力交给第三方，
 * 但必须保留随时收回的权利。撤销后该客户端的刷新令牌立即失效、无法续期，
 * 已签发的短时访问令牌最长一小时后自然过期（无状态 JWT 的既定语义，
 * 不做黑名单，成本与收益不成正比）。
 */
export default function OAuthGrantsPage() {
  const { t } = useTranslation()
  const listQ = useOAuthGrants()
  const revokeM = useRevokeOAuthGrant()
  const [revokeTarget, setRevokeTarget] = useState<OAuthGrant | null>(null)

  const grants = listQ.data ?? []

  function handleRevoke() {
    if (!revokeTarget) return
    revokeM.mutate(revokeTarget.clientId, {
      onSuccess: () => {
        toast.success(t('oauthGrants.revoked'))
        setRevokeTarget(null)
      },
      onError: (e) => {
        toast.error(errMsg(e) || t('oauthGrants.revokeFailed'))
      },
    })
  }

  return (
    <div data-page="oauth-grants" className="jm-page-stack space-y-4">
      <div className="jm-page-header">
        <div>
          <h1 className="jm-page-title">{t('oauthGrants.title')}</h1>
          <p className="jm-page-subtitle">{t('oauthGrants.subtitle')}</p>
        </div>
      </div>

      {listQ.isLoading ? (
        <p className="text-muted-foreground">{t('common.loading')}</p>
      ) : listQ.isError ? (
        <Panel>
          <p className="py-6 text-center text-sm text-muted-foreground">
            {errMsg(listQ.error) || t('oauthGrants.loadFailed')}
          </p>
        </Panel>
      ) : grants.length === 0 ? (
        <Panel>
          <div className="flex flex-col items-center gap-2 py-10 text-center">
            <KeyRound className="size-8 text-muted-foreground" />
            <p className="text-sm font-medium">{t('oauthGrants.empty')}</p>
            <p className="max-w-md text-xs text-muted-foreground">{t('oauthGrants.emptyHint')}</p>
          </div>
        </Panel>
      ) : (
        <Panel>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('oauthGrants.client')}</TableHead>
                <TableHead>{t('oauthGrants.scope')}</TableHead>
                <TableHead>{t('oauthGrants.authorizedAt')}</TableHead>
                <TableHead>{t('oauthGrants.expiresAt')}</TableHead>
                <TableHead className="text-right">{t('oauthGrants.actions')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {grants.map((g) => (
                <TableRow key={g.clientId} data-testid={`oauth-grant-${g.clientId}`}>
                  <TableCell>
                    <div className="flex flex-col">
                      <span className="font-medium">{g.clientName}</span>
                      <span className="font-mono text-[11px] text-muted-foreground">{g.clientId}</span>
                    </div>
                  </TableCell>
                  <TableCell>
                    <StatusBadge level="info" label={g.scope || '—'} />
                  </TableCell>
                  <TableCell className="text-xs text-muted-foreground">
                    {formatTime(g.createdAt)}
                  </TableCell>
                  <TableCell className="text-xs text-muted-foreground">
                    {formatTime(g.expiresAt)}
                  </TableCell>
                  <TableCell className="text-right">
                    <Button
                      variant="outline"
                      size="sm"
                      data-testid={`revoke-${g.clientId}`}
                      onClick={() => setRevokeTarget(g)}
                    >
                      <ShieldOff className="size-4" /> {t('oauthGrants.revoke')}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Panel>
      )}

      <DangerConfirm
        open={revokeTarget !== null}
        title={t('oauthGrants.revokeTitle')}
        description={t('oauthGrants.revokeBody', { name: revokeTarget?.clientName ?? '' })}
        confirmLabel={t('oauthGrants.revoke')}
        onConfirm={handleRevoke}
        onCancel={() => setRevokeTarget(null)}
        pending={revokeM.isPending}
      />
    </div>
  )
}

/** 时间展示：本地化到分钟，无效值显示占位符而非 Invalid Date。 */
function formatTime(raw: string): string {
  if (!raw) return '—'
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toLocaleString()
}
