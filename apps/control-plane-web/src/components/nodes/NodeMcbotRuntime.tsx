import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { isAxiosError } from 'axios'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'
import { useMcbotRuntime, type McbotTarget } from '@/api/mcbot'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import type { NodeInfo } from '@/lib/nodes/node-types'
import { usePermissionsStore } from '@/stores/permissions'

/** 节点详情按节点 ID 重新挂载，避免跨节点复用上次确认的摘要。 */
export default function NodeMcbotRuntime({ node }: { node: NodeInfo }) {
  const { t } = useTranslation()
  const canManage = usePermissionsStore(s => s.hasPerm('node.manage'))
  const { data, mutate, isPending, error, variables } = useMcbotRuntime(node.id)
  const [target, setTarget] = useState<McbotTarget | null>(null)
  const online = node.status === 1
  const enabled = online && canManage
  const message = isAxiosError(error) && typeof error.response?.data?.message === 'string'
    ? error.response.data.message
    : t('nodes.runtime.mcbot.failed')
  const waiting = variables ? t('nodes.runtime.mcbot.installing') : t('nodes.runtime.mcbot.checking')

  return (
    <Panel title={t('nodes.runtime.mcbot.title')}>
      <div className="space-y-4">
        <p className="text-sm text-muted-foreground">{t('nodes.runtime.mcbot.help')}</p>
        {!canManage && <p role="status">{t('nodes.runtime.mcbot.noAccess')}</p>}
        {canManage && !online && <p role="status">{t('nodes.runtime.mcbot.offline')}</p>}
        {enabled && error && <p role="alert" className="break-words text-sm text-destructive">{message}</p>}
        {enabled && data && (
          <div className="space-y-3">
            <dl className="grid gap-3 rounded-lg border p-4 text-sm sm:grid-cols-3">
              {[
                [t('nodes.runtime.mcbot.platform'), data.platform],
                [t('nodes.runtime.mcbot.current'), data.currentVersion],
                [t('nodes.runtime.mcbot.latest'), data.latestVersion],
              ].map(([label, value]) => (
                <div key={label}><dt className="text-muted-foreground">{label}</dt><dd className="font-mono">{value}</dd></div>
              ))}
              <div className="min-w-0 sm:col-span-3">
                <dt className="text-muted-foreground">SHA-256</dt>
                <dd className="break-all font-mono text-xs">{data.sha256}</dd>
              </div>
            </dl>
            <p role="status" className="text-sm">
              {data.updated ? t('nodes.runtime.mcbot.updated') : data.busy
                ? t('nodes.runtime.mcbot.busy') : data.updateAvailable
                  ? t('nodes.runtime.mcbot.available') : t('nodes.runtime.mcbot.currentOk')}
            </p>
          </div>
        )}
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" disabled={!enabled || isPending} onClick={() => mutate(null)}>
            {isPending ? waiting : t('nodes.runtime.mcbot.check')}
          </Button>
          {enabled && data?.updateAvailable && (
            <Button disabled={isPending || data.busy} onClick={() => setTarget({ version: data.latestVersion, sha256: data.sha256 })}>
              {t('nodes.runtime.mcbot.update')}
            </Button>
          )}
        </div>
      </div>
      <DangerConfirm
        open={target !== null && enabled}
        title={t('nodes.runtime.mcbot.update')}
        description={t('nodes.runtime.mcbot.confirm', { name: node.name, version: target?.version })}
        confirmLabel={t('nodes.runtime.mcbot.confirmButton')}
        pending={isPending}
        onCancel={() => setTarget(null)}
        onConfirm={() => {
          if (target && enabled && !isPending) {
            mutate(target)
            setTarget(null)
          }
        }}
      />
    </Panel>
  )
}
