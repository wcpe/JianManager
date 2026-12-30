import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { usePermissionsStore } from '@/stores/permissions'
import { Link } from 'react-router'

import BcSegment from '@/components/views/console/BcSegment'
import { useTopology } from '@/api/topology'

const Registrations = lazy(() => import('@/components/instances/ProxyRegistrationsDialog'))

/**
 * BC 子服拓扑分段接线层：从 `/topology` 取数并按 instanceId 过滤后注入，
 * 并注入子服链接的渲染（包内不依赖路由库）。消费方（InstanceConsolePage）零改动。
 */
export default function BcSegmentConnected({ instanceId }: { instanceId: number }) {
  const { t } = useTranslation()
  const [manage, setManage] = useState(false)
  const canWrite = usePermissionsStore((s) => s.hasPerm('network.manage'))
  const { data: topology, isLoading, isError, refetch } = useTopology()
  const proxy = topology?.proxies.find((p) => p.id === instanceId)
  if (isLoading) return <p className="p-4 text-sm" role="status">{t('common.loading')}</p>
  if (isError) return <div role="alert" className="flex items-center justify-between p-3 text-sm">
    {t('instanceOps.topologyError')}<Button variant="outline" size="sm" onClick={() => void refetch()}>{t('grouping.retry')}</Button>
  </div>
  return (
    <>
      <BcSegment
        actions={canWrite && <Button size="sm" onClick={() => setManage(true)}>{t('proxy.manageBackends')}</Button>}
        registrations={proxy?.registrations}
        renderBackendLink={({ backendId, name }) => (
          <Link to={`/instances/${backendId}`} className="min-w-0 truncate font-medium text-primary hover:underline">
            {name}
          </Link>
        )}
      />
      {manage && <Suspense fallback={null}>
        <Registrations proxyId={instanceId} proxyName={proxy?.name ?? '#' + instanceId} onClose={() => setManage(false)} />
      </Suspense>}
    </>
  )
}
