import { useRef, useState, type FormEvent } from 'react'
import { Navigate, useLocation } from 'react-router-dom'
import { Eye, EyeOff } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { ThemeControls } from '@/app/theme-controls'
import { Button, IconButton, TextInput } from '@/shared/components/primitives'
import { GitHubMark } from '@/shared/components/github-mark'
import './page.css'

const destinations = new Set(['/', '/channels', '/models', '/model-monitor', '/client-keys', '/plugins', '/playground', '/usage', '/media', '/settings'])

function returnDestination(state: unknown): string {
  if (!state || typeof state !== 'object' || !('returnTo' in state) || typeof state.returnTo !== 'string') return '/'
  const destination = state.returnTo
  return destinations.has(destination.split(/[?#]/, 1)[0]) ? destination : '/'
}

export function LoginPage() {
  const session = useOperatorSession()
  const location = useLocation()
  const [token, setToken] = useState('')
  const [visible, setVisible] = useState(false)
  const [validation, setValidation] = useState('')
  const input = useRef<HTMLInputElement>(null)
  const submitting = useRef(false)
  const error = validation || session.connectionError

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting.current || session.connecting) return
    const value = token.trim()
    if (new TextEncoder().encode(value).length < 32) {
      setValidation('请输入至少 32 字节的管理令牌。')
      input.current?.focus()
      return
    }
    submitting.current = true
    setValidation('')
    setVisible(false)
    setToken('')
    try { await session.connect(value) } finally { submitting.current = false }
  }

  if (session.connected) return <Navigate to={returnDestination(location.state)} replace />

  return <div className="m2-login-page">
    <header className="m2-login-header">
      <ThemeControls />
    </header>
    <main className="m2-login-main">
      <section className="m2-login-content" aria-labelledby="login-brand">
        <div className="m2-login-card">
          <header className="m2-login-brand">
            <img src="/favicon.svg" className="m2-login-mark" alt="" aria-hidden="true" />
            <div className="m2-login-brand-copy">
              <h1 id="login-brand">Media2API</h1>
              <p>控制台登录</p>
            </div>
          </header>
          <form className="m2-login-form" aria-label="登录" onSubmit={submit} aria-busy={session.connecting}>
            <label className="m2-login-label" htmlFor="operator-token">管理令牌</label>
            <div className="m2-login-secret">
              <TextInput ref={input} id="operator-token" name="operator-token" type={visible ? 'text' : 'password'} autoComplete="current-password" autoCapitalize="none" spellCheck={false} autoFocus value={token} disabled={session.connecting} placeholder="输入管理令牌" aria-invalid={!!error} aria-describedby={error ? 'login-error' : undefined} onChange={event => { setToken(event.target.value); setValidation('') }} />
              <IconButton label={visible ? '隐藏管理令牌' : '显示管理令牌'} aria-pressed={visible} disabled={session.connecting} onClick={() => setVisible(value => !value)} type="button">{visible ? <EyeOff size={17} /> : <Eye size={17} />}</IconButton>
            </div>
            {error && <p id="login-error" className="m2-login-error" role="alert">{error}</p>}
            <Button className="m2-login-submit" variant="primary" type="submit" disabled={session.connecting}>{session.connecting && <span className="m2-button-spinner" aria-hidden="true" />}{session.connecting ? '登录中…' : '登录'}</Button>
          </form>
        </div>
        <a className="m2-login-github" href="https://github.com/yukkcat/media2api" target="_blank" rel="noopener noreferrer"><GitHubMark width={15} height={15} />GitHub 项目</a>
      </section>
    </main>
  </div>
}
