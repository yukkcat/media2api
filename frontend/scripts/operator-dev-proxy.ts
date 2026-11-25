import { ServerResponse } from 'node:http'
import type { ProxyOptions } from 'vite'

/** Keep local read failures intelligible without claiming a dispatched write failed. */
export function operatorDevProxy(target: string): ProxyOptions {
  return {
    target,
    changeOrigin: false,
    configure(proxy) {
      // Vite registers its default empty text/plain 500 handler after configure.
      // Handle only safe Operator reads; its original handler still owns writes
      // so OperatorClient retains outcomeUnknown when no result was received.
      proxy.on('error', (_error, request, response) => {
        if (request.method !== 'GET' && request.method !== 'HEAD') return
        if (!(response instanceof ServerResponse) || response.headersSent || response.writableEnded || response.destroyed) return
        const body = JSON.stringify({ error: {
          code: 'operator_unavailable',
          message: '管理服务暂不可用，请确认本地后端已启动后重试',
        } })
        response.writeHead(503, {
          'Content-Type': 'application/json; charset=utf-8',
          'Cache-Control': 'no-store',
          'Content-Length': Buffer.byteLength(body),
        })
        response.end(request.method === 'HEAD' ? undefined : body)
      })
    },
  }
}
