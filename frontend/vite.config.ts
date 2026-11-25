import { defineConfig } from 'vitest/config'
import { loadEnv } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath } from 'node:url'
import { operatorDevProxy } from './scripts/operator-dev-proxy'

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), 'MEDIA2API_')
  return {
  // Tailwind is scoped to the shared UI layer. Its preflight is intentionally
  // not imported; the existing console reset remains the single global reset.
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      '/operator/v1': operatorDevProxy(env.MEDIA2API_OPERATOR_PROXY_TARGET || 'http://127.0.0.1:8080'),
      '/v1': { target: env.MEDIA2API_API_PROXY_TARGET || 'http://127.0.0.1:8080', changeOrigin: false },
      '/v1beta': { target: env.MEDIA2API_API_PROXY_TARGET || 'http://127.0.0.1:8080', changeOrigin: false },
      // Vendor client protocols (Firefly, Flux, DashScope, etc.) use their
      // documented `/protocols/...` paths. Keep them on the same local API
      // target so Playground requests behave like production.
      '/protocols': { target: env.MEDIA2API_API_PROXY_TARGET || 'http://127.0.0.1:8080', changeOrigin: false },
    },
  },
  test: { include: ['tests/**/*.test.ts'], maxWorkers: 1, fileParallelism: false, testTimeout: 15_000 },
  }
})
