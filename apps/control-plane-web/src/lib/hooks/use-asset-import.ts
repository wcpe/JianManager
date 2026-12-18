import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { isAxiosError } from 'axios'
import { useImportAsset, type AssetInfo, type ImportAssetPayload } from '@/api/runtimeAssets'

/** 资产总览和版本目录共用上传进度、成功提醒与失败时保留草稿的行为。 */
export function useAssetImport(onImported?: (asset: AssetInfo) => void) {
  const { t } = useTranslation()
  const upload = useImportAsset()
  async function onImportAsset({ onSettled, ...payload }: ImportAssetPayload & { onSettled: () => void }) {
    try {
      const asset = await upload.mutateAsync(payload)
      toast.success(t('runtimeAssets.importDone'))
      onImported?.(asset)
      return true
    } catch (error) {
      const message = isAxiosError<{ message?: string }>(error) && error.response?.data?.message
      toast.error(message || t('runtimeAssets.importFailed'))
      return false
    } finally {
      onSettled()
    }
  }
  return { importing: upload.isPending, onImportAsset }
}
