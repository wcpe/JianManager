import api from '@/api/client'

/** 
 * JBIS 业务对接：业务能力清单 + 业务命令下发。
 * CP 插件无关，仅转发信封；具体业务语义由探针侧 per-plugin Provider 解释。
 */

// 业务动作契约已回迁应用侧（受控视图与业务页面共用）；此处原样再导出，调用点无需改动。
// 本地绑定供本文件的函数签名使用。
import type { BusinessAction, BusinessManifest, BusinessResult, BusinessWriteOptions } from '@/lib/console/business'
export type { BusinessAction, BusinessManifest, BusinessResult, BusinessWriteOptions } from '@/lib/console/business'

/** 
 * 取某实例的业务能力清单（JBIS 元查询，GET /business/manifest）。
 * 成功时 output 为探针原样返回的 JSON（CP 不解析其结构，也不假设任何具体业务域）。
 */
export async function fetchBusinessManifest(
  instanceId: number,
): Promise<BusinessResult<BusinessManifest>> {
  const { data } = await api.get<BusinessResult<BusinessManifest>>(
    `/instances/${instanceId}/business/manifest`,
  )
  // ServerProbe 的 JBIS manifest 使用 `name`、`risk`、`inputSchema` 字段，
  // 控制台内部契约使用 `action`、`readOnly`、`args`。统一在 API 边界归一化，
  // 避免业务页显示空动作名，也避免把只读动作误当成写动作。
  if (data.output?.domains) {
    const domains = Object.fromEntries(
      Object.entries(data.output.domains).map(([domain, definition]) => [
        domain,
        {
          ...definition,
          // 缺少动作数组表示旧版清单未知，只有显式空数组才能表示没有动作。
          actions: definition.actions?.map((raw) => {
            const source = raw as BusinessAction & {
              name?: string
              risk?: string
              inputSchema?: string | null
            }
            let args = source.args
            if ((!args || args.length === 0) && source.inputSchema) {
              try {
                const schema = JSON.parse(source.inputSchema) as { properties?: Record<string, unknown> }
                args = Object.keys(schema.properties ?? {})
              } catch {
                args = undefined
              }
            }
            return {
              ...source,
              action: source.action || source.name || '',
              args,
              readOnly: source.readOnly ?? source.risk === 'READ',
            }
          }),
        },
      ]),
    )
    return { ...data, output: { ...data.output, domains } }
  }
  return data
}

/** 
 * 业务写动作的横切硬化参数。
 * 仅写动作（manifest `readOnly=false`）需要：CP 据此走高危写权限、注入幂等键/操作者上下文、记审计。
 */
// `BusinessWriteOptions` 的定义已随契约归包（见上方 re-export）。

/** 
 * 下发一条业务命令（POST /business）。
 * @param payload 结构化业务参数 JSON 字符串（CP 不解析，原样下发）。
 * @param opts 写动作的横切硬化参数；只读动作省略。
 */
export async function dispatchBusiness(
  instanceId: number,
  domain: string,
  action: string,
  payload: string,
  opts?: BusinessWriteOptions,
): Promise<BusinessResult> {
  const { data } = await api.post<BusinessResult>(`/instances/${instanceId}/business`, {
    domain,
    action,
    payload,
    write: opts?.write ?? false,
    operationId: opts?.operationId,
    reason: opts?.reason,
  })
  return data
}
