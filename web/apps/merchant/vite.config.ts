import tailwindcss from '@tailwindcss/vite'
import { tanstackRouter } from '@tanstack/router-plugin/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

export default defineConfig({
  plugins: [tanstackRouter({ target: 'react', autoCodeSplitting: true }), react(), tailwindcss()],
  publicDir: '../../packages/ui/public',
  server: { host: '127.0.0.1', port: Number(process.env.PORT ?? 5181), strictPort: true, proxy: { '/api': process.env.MOCK_TARGET ?? 'http://127.0.0.1:18100' } },
  test: { environment: 'jsdom' },
})
