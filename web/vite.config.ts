import { loadEnv } from 'vite'
import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'

export default defineConfig(({ mode }) => {
  const envDir = '..'
  const env = loadEnv(mode, envDir, '')
  const allowedHosts = (env.VITE_ALLOWED_HOSTS || 'localhost')
    .split(',')
    .map((host) => host.trim())
    .filter(Boolean)
  const apiProxyTarget = env.VITE_API_PROXY_TARGET || 'http://localhost'

  return {
    envDir,
    plugins: [react()],
    server: {
      port: 5173,
      allowedHosts,
      proxy: {
        '/api': {
          target: apiProxyTarget,
          changeOrigin: false,
          // Append the connecting address to X-Forwarded-For. The API reads that header from the
          // right to limit logins per client, so a client's own value is never used.
          xfwd: true,
        },
      },
    },
    test: {
      environment: 'jsdom',
      setupFiles: './src/test/setup.ts',
      testTimeout: 15_000,
      restoreMocks: true,
      unstubGlobals: true,
      // envDir points at the repository's real .env; tests must not depend on it.
      env: { VITE_API_URL: '' },
    },
  }
})
