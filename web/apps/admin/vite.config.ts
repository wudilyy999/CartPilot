import tailwindcss from '@tailwindcss/vite'
import { tanstackRouter } from '@tanstack/router-plugin/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

const apiTarget = process.env.ADMIN_API_PROXY ?? 'http://127.0.0.1:18100'

export default defineConfig({
  plugins: [tanstackRouter({ target: 'react', autoCodeSplitting: true }), react(), tailwindcss()],
  publicDir: '../../packages/ui/public',
  server: {
    host: '127.0.0.1', port: 5182, strictPort: true,
    proxy: {
      '/api/merchant/v1/uploads/objects/': process.env.VC_MERCHANT_IMAGE_TARGET ?? apiTarget,
      '/api': apiTarget,
    },
  },
  test: { environment: 'jsdom', setupFiles: ['./src/test-setup.ts'] },
})
