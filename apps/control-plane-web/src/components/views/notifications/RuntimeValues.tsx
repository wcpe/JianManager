import { useTranslation } from 'react-i18next'
import { validRuntimeFacts, type RuntimeFacts } from '@/api/gitOpsJars'

export function RuntimeValues(values: RuntimeFacts) {
  const { t } = useTranslation()
  if (!validRuntimeFacts(values)) return null
  const platform = values.platform === 'paper' ? 'Paper' : values.platform === 'folia' ? 'Folia' : ''
  return <>{platform
    ? t('gitOpsDeliveries.backendMax', { platform, value: values.observedMax })
    : t('gitOpsDeliveries.observedMax', { value: values.observedMax })}
    {values.motdVerified && ` · ${t('gitOpsDeliveries.motdVerified')}`}</>
}
