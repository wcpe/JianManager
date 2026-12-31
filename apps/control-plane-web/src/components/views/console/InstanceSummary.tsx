import { useTranslation } from 'react-i18next'
import { ListChecks, Loader2 } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { launchSummary } from '@/lib/instances/launch-summary'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { TASK_KIND_LABEL_KEYS, isTerminalTask, type Task } from '@/lib/tasks/task-status'
import type { InstanceConsoleLinkArgs } from './InstanceConsolePageView'

export interface InstanceTaskProps {
  task?: Task
  taskState?: 'ready' | 'loading' | 'error' | 'hidden'
}

export function InstanceTaskSummary({ task, taskState, link }: InstanceTaskProps & {
  link: (args: InstanceConsoleLinkArgs) => React.ReactNode
}) {
  const { t } = useTranslation()
  if (taskState === 'hidden' || !taskState) return null
  const active = task && !isTerminalTask(task)
  const progress = Math.min(100, Math.max(0, Math.round(task?.progress ?? 0)))
  const kind = task && TASK_KIND_LABEL_KEYS[task.kind]
  const caption = taskState === 'error' ? t('instanceOps.taskFailed')
    : taskState === 'loading' ? t('common.loading')
    : task ? [kind ? t(kind) : t('instanceOps.task'), active ? progress + '%' : t('tasks.state.' + task.state)].join(' ')
    : t('instanceOps.idle')
  const Icon = active ? Loader2 : ListChecks
  return link({
    to: task ? '/tasks?task=' + encodeURIComponent(task.taskId) : '/tasks',
    className: 'ml-auto flex min-w-0 max-w-full items-center rounded px-1 py-1 hover:bg-accent hover:text-primary',
    children: (
      <span
        data-testid="instance-task-summary"
        className={cn('inline-flex min-w-0 items-center gap-1 text-xs tabular-nums', active && 'text-primary', task?.state === 'failed' && 'text-status-danger')}
        title={caption}
      >
        <Icon className={cn('size-3.5 shrink-0', active && 'animate-spin motion-reduce:animate-none')} />
        <span className="truncate">{caption}</span>
        {active && <progress className="hidden h-1.5 w-14 accent-primary sm:block" value={progress} max={100} aria-label={caption} />}
      </span>
    ),
  })
}

export function LaunchSummary({ instance, compact = false }: { instance: InstanceInfo; compact?: boolean }) {
  const { t } = useTranslation()
  const data = launchSummary(instance)
  const java = instance.type === 'minecraft_java'
  const docker = instance.processType === 'docker'
  const heap = [data.minHeap && '-Xms' + data.minHeap, data.maxHeap && '-Xmx' + data.maxHeap].filter(Boolean).join(' ')
  const runtime = data.major ? 'Java ' + data.major
    : instance.jdkId ? t('instanceOps.binding', { id: instance.jdkId }) : t('instanceOps.systemJava')
  const limit = instance.memLimitMb ? instance.memLimitMb + ' MiB' : t('instanceOps.unlimited')
  const onOff = (enabled: boolean) => t(enabled ? 'instanceOps.active' : 'instanceOps.disabled')
  const entries: [string, string][] = [[t('instanceOps.startMode'), instance.processType]]
  if (java && !docker) entries.push([t('instanceOps.runner'), runtime])
  if (docker) {
    entries.push([t('instances.dockerImage'), data.image ?? t('instanceOps.unknown')], [t('instanceOps.memoryLimit'), limit])
  } else if (java) {
    entries.push([t('instanceOps.heap'), heap || t('instanceOps.unknown')], [t('instanceOps.jar'), data.jar ?? t('instanceOps.cli')])
  }
  entries.push([t('instanceOps.restart'), onOff(instance.autoRestart)], [t('instanceOps.boot'), onOff(instance.autoStart)])
  if (instance.status === 'RUNNING' && instance.pid && instance.pid > 0 && !instance.lifecycle?.pendingReason) {
    entries.push([t(instance.processType === 'daemon' ? 'instanceOps.wrapperPid' : 'instanceOps.pid'), String(instance.pid)])
  }
  if (compact) {
    const parts = [instance.processType, docker ? data.image : java ? runtime : instance.type,
      docker ? limit : heap, data.jar, t('instanceOps.restart') + ' ' + onOff(instance.autoRestart)]
    return (
      <div data-testid="instance-launch-compact" aria-label={t('instanceOps.args')} className="flex min-w-0 items-center gap-3 overflow-x-auto whitespace-nowrap text-xs [scrollbar-width:none]">
        {parts.map((part, index) => part && (
          <span key={index} title={part} className={cn(
            index === 2 ? 'shrink-0 font-mono font-medium text-primary' : 'text-muted-foreground',
            index === 3 ? 'min-w-0 truncate' : 'shrink-0', index === 4 && 'max-sm:hidden',
          )}>{part}</span>
        ))}
      </div>
    )
  }
  return (
    <dl data-testid="instance-launch-summary" aria-label={t('instanceOps.staticTitle')} className="grid grid-cols-2 gap-x-3 gap-y-2 text-xs sm:grid-cols-3 xl:grid-cols-6">
      {entries.map(([label, value]) => (
        <div key={label} className="min-w-0">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="mt-0.5 font-medium tabular-nums [overflow-wrap:anywhere]">{value}</dd>
        </div>
      ))}
    </dl>
  )
}
