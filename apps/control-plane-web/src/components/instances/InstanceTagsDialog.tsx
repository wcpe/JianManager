import { editableTagsOf, lockedTagsOf, mergeEditedTags } from '@/lib/instances/instance-tags'
import type { InstanceLabels } from '@/lib/instances/instance-types'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useUpdateInstance } from '@/api/instances'
import InstanceTagsDialogView from '@/components/views/instances/InstanceTagsDialog'

/**
 * 实例标签编辑器的应用接线层。
 *
 * 编辑器本体是受控视图（见 components/views）；本层只做一件事：把合并好的标签数组持久化并提示。
 * 保留同路径的默认导出与同一套 props，调用点无需改动。
 */
export default function InstanceTagsDialog({
  labels,
  instanceId,
  instanceName,
  tags,
  onClose,
}: {
  labels?: InstanceLabels
  instanceId: number
  instanceName: string
  /** 当前标签集合（含 env: 环境标签 + 自由标签）。 */
  tags: string[]
  onClose: () => void
}) {
  const { t } = useTranslation()
  const update = useUpdateInstance()

  return (
    <InstanceTagsDialogView
      instanceName={instanceName}
      labels={labels}
      tags={editableTagsOf(tags)}
      lockedTags={lockedTagsOf(tags)}
      saving={update.isPending}
      onClose={onClose}
      onSave={async (merged) => {
        try {
          await update.mutateAsync({ id: instanceId, body: { tags: mergeEditedTags(tags, merged), expectedTags: tags } })
          toast.success(t('grouping.tagsSaved'))
          return true
        } catch {
          return false
        }
      }}
    />
  )
}
