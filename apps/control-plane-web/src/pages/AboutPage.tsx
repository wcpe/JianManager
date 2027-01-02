import { ArrowRight, Blocks, ChevronDown, Copy, Monitor, Scale, Server } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { Card } from '@jianmanager/ui/components/card'
import { PageHeader, PageShell } from '@jianmanager/ui/components/layout'
import { useSystemInfo } from '@/api/systemInfo'
import { copyToClipboard } from '@/lib/shared/clipboard'
import { isPlatformAdmin } from '@/lib/shared/roles'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import license from '../../../../LICENSE?raw'

/** 开发版、分支构建和已带 v 的版本保留原始标记。 */
function versionLabel(version: string) {
  return /^\d+\./.test(version) ? 'v' + version : version
}

export default function AboutPage({ embedded = false }: { embedded?: boolean } = {}) {
  const { t } = useTranslation()
  const { data, isLoading } = useSystemInfo()
  const role = useAuthStore(s => s.role)
  const canReadLicenses = usePermissionsStore(s => s.loaded ? s.isPlatformAdmin : isPlatformAdmin(role))
  const versions = [
    { label: t('about.panelVersion'), version: data?.version, Icon: Server },
    { label: t('about.webVersion'), version: __APP_VERSION__, Icon: Monitor },
  ]

  async function copyVersion(value: string) {
    if (await copyToClipboard(value)) toast.success(t('common.copied'))
    else toast.error(t('common.copyFailed'))
  }

  const content = (
    <div data-slot="about-content" className="mx-auto w-full min-w-0 max-w-3xl space-y-6 pb-4">
      <Card className="gap-0 overflow-hidden p-0">
        <div className="flex items-center gap-4 bg-linear-to-r from-primary/10 via-primary/5 to-transparent px-4 py-6 sm:px-6 sm:py-8">
          <div className="grid size-14 shrink-0 place-items-center rounded-2xl border border-border/60 bg-card shadow-sm sm:size-16">
            <img src="/brand/jianmanager-mark.svg" alt="" className="size-10 sm:size-12" />
          </div>
          <div className="min-w-0">
            <h2 className="text-xl font-semibold tracking-tight sm:text-2xl">JianManager</h2>
            <p className="mt-1 text-sm text-muted-foreground">{t('about.subtitle')}</p>
          </div>
        </div>
        <dl className="divide-y divide-border/70 px-4 sm:px-6">
          {versions.map(({ label, version, Icon }) => (
            <div key={label} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 py-3 sm:grid-cols-[auto_minmax(0,1fr)_auto] sm:gap-x-6">
              <dt className="flex items-center gap-2 text-sm font-medium">
                <Icon className="size-4 text-muted-foreground" aria-hidden="true" />
                {label}
              </dt>
              <dd className="col-start-1 mt-1 min-w-0 text-sm sm:col-start-2 sm:mt-0 sm:text-right">
                {version ? (
                  <code className="select-text font-mono text-[13px] [overflow-wrap:anywhere]">{versionLabel(version)}</code>
                ) : (
                  <span className="text-muted-foreground">{t(isLoading ? 'common.loading' : 'about.unavailable')}</span>
                )}
              </dd>
              {version && (
                <dd className="col-start-2 row-span-2 row-start-1 sm:col-start-3 sm:row-span-1">
                  <Button variant="ghost" size="icon" aria-label={t('about.copyVersion', { label })}
                    title={t('about.copyVersion', { label })} onClick={() => void copyVersion(version)}>
                    <Copy className="size-4" />
                  </Button>
                </dd>
              )}
            </div>
          ))}
        </dl>
      </Card>

      <Button asChild variant="outline"><Link to="/whats-new">{t('consoleUX.updates')}<ArrowRight/></Link></Button>
      <section aria-labelledby="about-license-heading" className="space-y-2">
        <h2 id="about-license-heading" className="text-sm font-semibold">{t('licenses.entry')}</h2>
        <Card className="gap-0 divide-y divide-border/70 overflow-hidden p-0">
          <details className="group">
            <summary className="flex cursor-pointer list-none items-center gap-3 px-4 py-4 transition-colors hover:bg-muted/60 sm:px-6 [&::-webkit-details-marker]:hidden">
              <Scale className="size-5 shrink-0 text-primary" aria-hidden="true" />
              <span className="min-w-0 flex-1">
                <span className="block text-sm font-medium">MIT License</span>
                <span className="mt-1 block text-xs text-muted-foreground">{t('about.projectLicense')}</span>
              </span>
              <ChevronDown className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-180 motion-reduce:transition-none" aria-hidden="true" />
            </summary>
            <pre lang="en" className="mx-4 mb-4 select-text rounded-md bg-muted/50 p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] sm:mx-6">{license.trim()}</pre>
          </details>
          {canReadLicenses && (
            <Link to="/licenses" className="flex items-center gap-3 px-4 py-4 transition-colors hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset sm:px-6">
              <Blocks className="size-5 shrink-0 text-primary" aria-hidden="true" />
              <span className="min-w-0 flex-1">
                <span className="block text-sm font-medium">{t('about.thirdParty')}</span>
                <span className="mt-1 block text-xs text-muted-foreground">{t('about.dependencies')}</span>
              </span>
              <ArrowRight className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
            </Link>
          )}
        </Card>
      </section>
    </div>
  )
  if (embedded) return content
  return (
    <PageShell data-page="about">
      <PageHeader title={t('nav.about')} />
      {content}
    </PageShell>
  )
}
