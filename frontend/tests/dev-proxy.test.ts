import { createServer as createHTTPServer, type RequestListener, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createServer as createViteServer, type ViteDevServer } from 'vite'
import consoleConfig from '../vite.config'
import { OperatorClient } from '../src/shared/api/transport'

const servers: ViteDevServer[] = []
const upstreams: Server[] = []

afterEach(async () => {
  await Promise.all(servers.splice(0).map((server) => server.close()))
  await Promise.all(upstreams.splice(0).map((server) => new Promise<void>((resolve, reject) => {
    server.close((error) => error ? reject(error) : resolve())
    server.closeAllConnections()
  })))
  vi.unstubAllEnvs()
})

async function fixture(handler?: RequestListener) {
  const upstream = createHTTPServer(handler)
  await new Promise<void>((resolve) => upstream.listen(0, '127.0.0.1', resolve))
  const target = `http://127.0.0.1:${(upstream.address() as AddressInfo).port}`
  if (handler) upstreams.push(upstream)
  else await new Promise<void>((resolve) => upstream.close(() => resolve()))
  vi.stubEnv('MEDIA2API_OPERATOR_PROXY_TARGET', target)
  vi.stubEnv('MEDIA2API_API_PROXY_TARGET', target)
  const config = await (typeof consoleConfig === 'function' ? consoleConfig({ command: 'serve', mode: 'test' }) : consoleConfig)
  // Exercise the production dev-proxy configuration on an ephemeral port. No
  // frontend transforms or connection to the developer's real backend occur.
  const server = await createViteServer({
    ...config,
    configFile: false,
    plugins: [],
    logLevel: 'silent',
    optimizeDeps: { noDiscovery: true, include: [] },
    server: { ...config.server, host: '127.0.0.1', port: 0, strictPort: false, hmr: false, watch: null },
  })
  servers.push(server)
  await server.listen()
  const origin = `http://127.0.0.1:${(server.httpServer!.address() as AddressInfo).port}`
  const client = new OperatorClient('test-only-operator-token', {
    fetch: (input, init) => fetch(new URL(String(input), origin), init),
  })
  return { origin, client }
}

describe('local Vite Operator proxy failures', () => {
  it('returns a readable unavailable error when the Operator listener is stopped', async () => {
    const { origin, client } = await fixture()
    const response = await fetch(`${origin}/operator/v1/tenants`)
    expect(response.status).toBe(503)
    expect(response.headers.get('Content-Type')).toContain('application/json')
    expect(await response.json()).toEqual({ error: {
      code: 'operator_unavailable',
      message: '管理服务暂不可用，请确认本地后端已启动后重试',
    } })
    await expect(client.get('/operator/v1/tenants')).rejects.toMatchObject({
      status: 503, code: 'operator_unavailable', outcomeUnknown: false,
    })
    const head = await fetch(`${origin}/operator/v1/tenants`, { method: 'HEAD' })
    expect(head.status).toBe(503)
    expect(await head.text()).toBe('')
  })

  it.each([401, 422, 503])('preserves an upstream %i error instead of rewriting it', async (status) => {
    const body = JSON.stringify({ error: { code: 'upstream_error', message: 'original backend failure' } })
    const { origin } = await fixture((_request, response) => {
      response.writeHead(status, { 'Content-Type': 'application/json', 'X-Request-ID': 'upstream-request' })
      response.end(body)
    })
    const response = await fetch(`${origin}/operator/v1/tenants`)
    expect(response.status).toBe(status)
    expect(response.headers.get('X-Request-ID')).toBe('upstream-request')
    expect(await response.text()).toBe(body)
  })

  it('keeps a refused write outcome unknown rather than returning a known service error', async () => {
    const { client } = await fixture()
    await expect(client.post('/operator/v1/tenants/test/channels', { name: 'not confirmed' })).rejects.toMatchObject({
      code: 'invalid_response', outcomeUnknown: true,
    })
  })

  it('keeps a write outcome unknown when upstream drops the response after receiving it', async () => {
    let received = ''
    const { client } = await fixture((request) => {
      request.setEncoding('utf8')
      request.on('data', (chunk: string) => { received += chunk })
      request.on('end', () => request.socket.destroy())
    })
    await expect(client.post('/operator/v1/tenants/test/channels', { name: 'written upstream' })).rejects.toMatchObject({
      code: 'invalid_response', outcomeUnknown: true,
    })
    expect(JSON.parse(received)).toEqual({ name: 'written upstream' })
  })

  it('does not apply an Operator error envelope to public API failures', async () => {
    const { origin } = await fixture()
    for (const path of ['/v1/models', '/v1beta/models']) {
      const response = await fetch(`${origin}${path}`)
      expect(response.status).toBe(500)
      expect(response.headers.get('Content-Type')).toContain('text/plain')
      expect(await response.text()).toBe('')
    }
  })
})
