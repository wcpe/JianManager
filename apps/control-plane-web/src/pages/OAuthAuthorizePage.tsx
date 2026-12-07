import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Navigate, useLocation, useSearchParams } from 'react-router'
import api from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import { Panel } from '@jianmanager/ui/components/panel'
import { Button } from '@jianmanager/ui/components/button'

interface OAuthAuthorizeResponse {
  redirect: string
}

/** OAuth 2.1 浏览器授权确认页。 */
export default function OAuthAuthorizePage() {
  const { t } = useTranslation()
  const location = useLocation()
  const [params] = useSearchParams()
  const isAuthenticated = useAuthStore((s) => s.isAuthenticated)
  const [pending, setPending] = useState<'approve' | 'deny' | ''>('')
  const [error, setError] = useState('')
  const clientID = params.get('client_id') ?? ''
  const [clientName, setClientName] = useState(clientID)

  const request = useMemo(() => {
    const keys = [
      'client_id',
      'redirect_uri',
      'response_type',
      'scope',
      'state',
      'code_challenge',
      'code_challenge_method',
      'resource',
    ] as const
    const body = new URLSearchParams()
    for (const key of keys) {
      const value = params.get(key)
      if (value) body.set(key, value)
    }
    return body
  }, [params])

  useEffect(() => {
    if (!clientID) return
    let cancelled = false
    api
      .get<{ clientName?: string }>('/oauth/client-info', { params: { client_id: clientID } })
      .then(({ data }) => {
        if (!cancelled) setClientName(data.clientName || clientID)
      })
      .catch(() => {
        if (!cancelled) setClientName(clientID)
      })
    return () => {
      cancelled = true
    }
  }, [clientID])

  if (!isAuthenticated) {
    const returnTo = `${location.pathname}${location.search}`
    return <Navigate to={`/login?returnTo=${encodeURIComponent(returnTo)}`} replace />
  }

  const invalid = !clientID || !params.get('redirect_uri') || !params.get('code_challenge')

  async function decide(decision: 'approve' | 'deny') {
    setPending(decision)
    setError('')
    try {
      const body = new URLSearchParams(request)
      body.set('decision', decision)
      const { data } = await api.post<OAuthAuthorizeResponse>('/oauth/authorize', body, {
        headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      })
      window.location.assign(data.redirect)
    } catch (err) {
      setError(err instanceof Error ? err.message : t('oauthAuthorize.failed'))
      setPending('')
    }
  }

  return (
    <div className="grid min-h-screen place-items-center p-6">
      <Panel className="w-full max-w-lg">
        <div className="space-y-5 py-4">
          <div className="space-y-2">
            <h1 className="text-xl font-semibold">{t('oauthAuthorize.title')}</h1>
            <p className="text-sm text-muted-foreground">
              {t('oauthAuthorize.subtitle', { name: clientName })}
            </p>
          </div>

          {invalid ? (
            <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive">
              {t('oauthAuthorize.invalid')}
            </div>
          ) : (
            <>
              <div className="space-y-2 rounded-md border p-3 text-sm">
                <div className="flex justify-between gap-4">
                  <span className="text-muted-foreground">{t('oauthAuthorize.client')}</span>
                  <span className="break-all text-right font-medium">{clientName}</span>
                </div>
                <div className="flex justify-between gap-4">
                  <span className="text-muted-foreground">{t('oauthAuthorize.scope')}</span>
                  <span className="break-all text-right">{params.get('scope') || t('oauthAuthorize.defaultScope')}</span>
                </div>
              </div>
              <p className="text-sm text-muted-foreground">{t('oauthAuthorize.warning')}</p>
              {error ? <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive">{error}</div> : null}
              <div className="flex justify-end gap-3">
                <Button variant="outline" disabled={pending !== ''} onClick={() => void decide('deny')}>
                  {pending === 'deny' ? t('oauthAuthorize.denying') : t('oauthAuthorize.deny')}
                </Button>
                <Button disabled={pending !== ''} onClick={() => void decide('approve')}>
                  {pending === 'approve' ? t('oauthAuthorize.approving') : t('oauthAuthorize.approve')}
                </Button>
              </div>
            </>
          )}
        </div>
      </Panel>
    </div>
  )
}
