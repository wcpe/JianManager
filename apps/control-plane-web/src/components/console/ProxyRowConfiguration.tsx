import { useCallback, useState } from 'react'
import { useInstanceMetrics } from '@/api/metrics'
import { readInstanceCpu } from '@/lib/instances/instance-metrics'
import { RowConfiguration, type RowConfigurationProps } from '@/components/views/instances/RowConfiguration'

/** 未安装探针的代理没有堆和 CPU 时序。仅在可见时复用详情读数，不把进程内存写回堆指标。 */
export function ProxyRowConfiguration({ inst, metrics }: RowConfigurationProps) {
  const [visible, setVisible] = useState(false)
  const observe = useCallback((element: HTMLDivElement | null) => {
    if (!element || typeof IntersectionObserver === 'undefined') return
    const observer = new IntersectionObserver(([entry]) => setVisible(Boolean(entry?.isIntersecting)))
    observer.observe(element)
    return () => observer.disconnect()
  }, [])
  const missing = metrics?.cpuPct == null || metrics.memUsedBytes == null
  const { data, isError } = useInstanceMetrics(inst.id, visible && missing)
  const current = !isError && visible ? data : undefined
  // Worker 未读到进程内存时实时接口也会返回 0。批量时序有独立缺测标记，保留其中的零值。
  const mb = current?.memoryMb
  return (
    <div ref={observe}>
      <RowConfiguration
        inst={inst}
        metrics={{
          cpuPct: metrics?.cpuPct ?? readInstanceCpu(current) ?? null,
          memUsedBytes: metrics?.memUsedBytes ?? (mb != null && Number.isFinite(mb) && mb > 0 ? mb * 1024 * 1024 : null),
        }}
      />
    </div>
  )
}
