import { Component, type ErrorInfo, type ReactNode } from 'react'
import { Button } from './primitives'

type Props = { resetKey: string; children: ReactNode }
type State = { error: Error | null }

// Contains render failures to the current page so the Shell and navigation
// stay usable. A changed resetKey clears the error without remounting the
// subtree, so route transitions keep their existing Suspense behaviour.
export class PageErrorBoundary extends Component<Props, State> {
  state: State = { error: null }

  static getDerivedStateFromError(error: Error): State {
    return { error }
  }

  componentDidUpdate(previous: Props) {
    if (this.state.error && previous.resetKey !== this.props.resetKey) this.setState({ error: null })
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error('page render failed', error, info.componentStack)
  }

  private retry = () => this.setState({ error: null })

  render() {
    if (!this.state.error) return this.props.children
    return <div className="m2-not-found" role="alert">
      <span>ERROR</span>
      <h1>页面出错了</h1>
      <p>这个页面渲染失败，其他页面不受影响。可以重试，或刷新整个控制台。</p>
      <div style={{ display: 'flex', gap: 8 }}>
        <Button variant="primary" onClick={this.retry}>重试</Button>
        <Button onClick={() => window.location.reload()}>刷新页面</Button>
      </div>
    </div>
  }
}
