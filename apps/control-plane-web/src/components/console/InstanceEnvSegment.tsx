import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { useInstanceEnv, useUpdateInstance } from '@/api/instances'
import InstanceEnvSegmentView from '@/components/views/instances/InstanceEnvSegment'

/**
 * 环境变量页签的应用接线层。
 *
 * 页签本体是受控视图（见 components/views，不取数、不弹 toast）；本层取三份环境数据并承接保存与提示。
 * 保留同路径的默认导出，调用点无需改动。
 */
export default function InstanceEnvSegment({ instanceId }: { instanceId: number }) {
  const { t } = useTranslation()
  const { data: env, isError, refetch } = useInstanceEnv(instanceId)
  const update = useUpdateInstance()

  // 首次读取前没有可供比较的配置，不能把加载中的空表当作已保存的环境变量。
  if (!env) {
    if (isError) {
      return (
        <div role="alert" className="flex items-center gap-2 text-sm">
          {t('common.error')}
          <Button size="sm" variant="outline" onClick={() => void refetch()}>{t('common.retry')}</Button>
        </div>
      )
    }
    return <p role="status" className="text-sm text-muted-foreground">{t('common.loading')}</p>
  }

  return (
    <InstanceEnvSegmentView
      configured={env.configured}
      runtime={env.runtime}
      runtimeAvailable={env.runtimeAvailable}
      note={env.note}
      saving={update.isPending}
      onSave={async (envVars) => {
        try {
          await update.mutateAsync({ id: instanceId, body: { envVars } })
          toast.success(t('env.saved'))
          return true
        } catch {
          return false
        }
      }}
    />
  )
}
