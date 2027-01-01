import { useState } from 'react'
import type { GameStep } from '@/api/botGame'
import { defaultStep } from './test-steps'

export function useTestDraft() {
  const [steps, setSteps] = useState<GameStep[]>(() => [defaultStep('connect'), defaultStep('assert_health')])
  const [cleanup, setCleanup] = useState(false)
  return { steps, setSteps, cleanup, setCleanup }
}
