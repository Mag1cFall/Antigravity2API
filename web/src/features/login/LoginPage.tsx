import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useForm } from 'react-hook-form'
import { Navigate, useNavigate, useSearchParams } from 'react-router'
import { z } from 'zod'

import { Header } from '@/app/Header'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Field } from '@/components/ui/field'
import { Input, PasswordInput } from '@/components/ui/input'
import { Loading } from '@/components/ui/states'
import { sessionKey, useSession } from '@/features/service/queries'
import type { Session } from '@/features/service/types'
import { api, ApiError } from '@/lib/api'
import { fill, useMessages } from '@/lib/i18n'

// LoginPage 是远程访问时的管理登录
export function LoginPage() {
  const m = useMessages('login')
  const app = useMessages('app')
  const client = useQueryClient()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const session = useSession()
  const rawNext = params.get('next') ?? '/'
  const next = rawNext.startsWith('/') && !rawNext.startsWith('//') ? rawNext : '/'
  const schema = z.object({
    username: z.string().trim().min(1, m.required),
    password: z.string().min(1, m.required),
  })
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: { username: '', password: '' },
  })
  const login = useMutation({
    mutationFn: (credentials: z.infer<typeof schema>) =>
      api<Session>('/api/session', { method: 'POST', json: credentials }),
    onSuccess: async (result) => {
      client.setQueryData(sessionKey, result)
      await navigate(next, { replace: true })
    },
    onError: (error) => {
      const message =
        error instanceof ApiError && error.status === 401
          ? m.invalid
          : error instanceof ApiError && error.status === 429
            ? m.limited
            : fill(m.failed, { message: error.message })
      form.setError('root', { message })
      if (error instanceof ApiError && error.status === 401) {
        form.setFocus('password', { shouldSelect: true })
      }
    },
  })
  if (session.isPending) return <Loading label={app.loading} />
  if (session.data?.authenticated) return <Navigate to={next} replace />
  const errors = form.formState.errors
  return (
    <div className="flex min-h-dvh flex-col safe-x">
      <Header minimal />
      <main className="flex flex-1 items-start justify-center px-4 pt-16 pb-16">
        <div className="flex w-full max-w-login flex-col gap-6 rounded-lg bg-surface p-8 shadow-raised max-sm:p-6">
          <div>
            <h1 className="text-2xl font-semibold">{m.title}</h1>
            <p className="mt-1 text-sm text-foreground-muted">{m.description}</p>
          </div>
          {session.data?.enabled === false ? (
            <Callout tone="muted" role="status">
              <div className="flex flex-col gap-2">
                <p>{m.disabled}</p>
                <p>{m.disabledDocker}</p>
                <pre className="overflow-x-auto rounded-sm bg-muted px-3 py-2 font-mono text-xs select-all">
                  {'ADMIN_AUTH_ENABLED=true\nADMIN_USERNAME=admin\nADMIN_PASSWORD=<password>'}
                </pre>
              </div>
            </Callout>
          ) : (
            <form
              noValidate
              className="flex flex-col gap-4"
              onSubmit={(event) =>
                void form.handleSubmit((credentials) => {
                  login.mutate(credentials)
                })(event)
              }
            >
              <Field id="username" label={m.username} error={errors.username?.message}>
                <Input
                  id="username"
                  autoComplete="username"
                  autoCapitalize="none"
                  spellCheck={false}
                  aria-invalid={errors.username ? true : undefined}
                  aria-describedby={errors.username ? 'username-error' : undefined}
                  {...form.register('username')}
                />
              </Field>
              <Field id="password" label={m.password} error={errors.password?.message}>
                <PasswordInput
                  id="password"
                  showLabel={m.showPassword}
                  hideLabel={m.hidePassword}
                  autoComplete="current-password"
                  aria-invalid={errors.password ? true : undefined}
                  aria-describedby={errors.password ? 'password-error' : undefined}
                  {...form.register('password')}
                />
              </Field>
              <p
                role={errors.root ? 'alert' : undefined}
                className="min-h-[20px] text-sm text-error-text"
              >
                {errors.root?.message ?? ''}
              </p>
              <Button type="submit" variant="primary" size="lg" loading={login.isPending}>
                {m.submit}
              </Button>
            </form>
          )}
        </div>
      </main>
    </div>
  )
}
