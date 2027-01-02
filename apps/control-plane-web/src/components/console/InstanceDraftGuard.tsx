import { useBeforeUnload, useBlocker } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { leavingInstanceWorkspace, pendingInstanceDrafts } from '@/lib/console/console-draft-registry'
import { useAuthStore } from '@/stores/auth'

/** 只有整个工作区卸载才询问。每个保活实例各自拦截会重复弹窗或覆盖另一个拦截器。 */
export default function InstanceDraftGuard() {
  const { t } = useTranslation()
  const blocker = useBlocker(({ currentLocation, nextLocation }) =>
    useAuthStore.getState().isAuthenticated &&
    leavingInstanceWorkspace(currentLocation.pathname, nextLocation.pathname),
  )
  useBeforeUnload((event) => {
    if (useAuthStore.getState().isAuthenticated && pendingInstanceDrafts()) {
      event.preventDefault()
      event.returnValue = true
    }
  })
  if (blocker.state !== 'blocked') return null
  return (
    <Dialog open onOpenChange={open => { if (!open) blocker.reset() }}>
      <DialogContent data-testid="instance-draft-guard">
        <DialogHeader>
          <DialogTitle>{t('opsDetail.leaveTitle')}</DialogTitle>
          <DialogDescription>{t('opsDetail.leaveNote', { count: pendingInstanceDrafts() })}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={blocker.reset}>{t('opsDetail.stay')}</Button>
          <Button variant="destructive" onClick={blocker.proceed}>{t('opsDetail.leave')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
