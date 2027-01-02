import type { DeliveryVerification, GitOpsDeliveryBatch, GitOpsDeliveryTarget } from './gitOpsDeliveries'
import { hasJar, validRuntimeFacts } from './gitOpsJars'

export function verified(batch: GitOpsDeliveryBatch) {
  const v = batch.verification
  if (batch.state !== 'succeeded' || !v || hasJar(batch) || !v.manifestDigest || v.manifestDigest !== batch.manifestDigest ||
      !Number.isFinite(Date.parse(v.checkedAt)) || !Number.isSafeInteger(v.targetCount) || v.targetCount < 1 ||
      !Number.isSafeInteger(v.fileCount) || v.fileCount < v.targetCount || !/^[a-f0-9]{64}$/.test(v.manifestDigest)) return
  if (v.evidenceBatches && !v.evidenceBatches.every(id => Number.isSafeInteger(id) && id > batch.id)) return
  if (v.kind === 'runtime_verified') {
    const started = Date.parse(v.processStartedAt ?? '')
    if (!validRuntimeFacts(v) || !/^[a-f0-9]{64}$/.test(v.generation ?? '') || v.targetCount !== 1 ||
        v.fileCount > (v.platform === 'paper' || v.platform === 'folia' ? 3 : 1) ||
        !(started > Date.parse(batch.updatedAt) && started < Date.parse(v.checkedAt))) return
    return v
  }
  if (v.kind !== 'historical_readback' && v.kind !== 'superseded') return
  if (v.kind === 'historical_readback' && !v.evidenceBatches?.length && !v.evidenceRestricted) return
  if (v.kind === 'superseded' && ((v.evidenceBatches?.length ?? 0) > 1 || !/^[a-f0-9]{64}$/.test(v.generation ?? '') || v.targetCount !== 1 || v.fileCount !== 1)) return
  return v
}

export function verifiedTargets(id: number, candidate: DeliveryVerification, items: GitOpsDeliveryTarget[]) {
  return items.length === candidate.targetCount && items.every(item => item.batchId === id && !item.currentStep && !item.lastError &&
      /^[a-f0-9]{64}$/.test(item.expectedDigest ?? '') && /^[a-f0-9]{64}$/.test(item.appliedDigest ?? '') &&
      (candidate.kind === 'historical_readback' ? item.state === 'activated' :
        item.state === 'readback_ok' && item.expectedDigest === item.appliedDigest))
}
