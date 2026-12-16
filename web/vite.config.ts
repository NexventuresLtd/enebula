/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { VitePWA } from 'vite-plugin-pwa'

// API_PORT (default 8000) is where /api is proxied; scripts/dev.sh sets it.
// Dev server port: WEB_PORT, default 5273 (5173 is used by another program on
// the owner's machine). The API runs on :8000; /api is proxied to it, with
// WebSocket upgrades for /api/v1/ws.
const port = Number(process.env.WEB_PORT ?? 5273)
const apiTarget = `http://127.0.0.1:${process.env.API_PORT ?? 8000}`

export default defineConfig({
  plugins: [
    react(),
    tailwindcss(),
    VitePWA({
      registerType: 'autoUpdate',
      injectRegister: 'auto',
      includeAssets: ['favicon.ico', 'brand/apple-touch-icon.png'],
      manifest: {
        name: 'Enebula Charge',
        short_name: 'Enebula',
        description: 'Find a charger, scan, pay from your wallet and charge.',
        lang: 'en',
        start_url: '/',
        scope: '/',
        display: 'standalone',
        theme_color: '#00a735',
        background_color: '#ffffff',
        icons: [
          { src: '/brand/icon-64.png', sizes: '64x64', type: 'image/png' },
          { src: '/brand/icon-192.png', sizes: '192x192', type: 'image/png' },
          { src: '/brand/icon-512.png', sizes: '512x512', type: 'image/png' },
          { src: '/brand/icon-maskable-512.png', sizes: '512x512', type: 'image/png', purpose: 'maskable' },
        ],
      },
      workbox: {
        // Conservative: precache the built app shell only. No runtime caching,
        // and the API is never cached or served from the SPA fallback.
        globPatterns: ['**/*.{js,css,html,ico}', 'assets/inter-latin-*.woff2', 'brand/icon-*.png'],
        navigateFallback: '/index.html',
        // Never answer API, OCPP or health URLs with the app shell.
        navigateFallbackDenylist: [/^\/api(\/|$)/, /^\/ocpp(\/|$)/, /^\/(health|healthz|readyz|livez)(\/|$)/],
        // The map-label library is fetched only when the satellite layer is shown.
        globIgnores: ['**/poiLayer-*'],
        runtimeCaching: [],
        cleanupOutdatedCaches: true,
      },
      devOptions: { enabled: false },
    }),
  ],
  server: {
    port,
    strictPort: true,
    host: '127.0.0.1',
    proxy: {
      '/api': { target: apiTarget, changeOrigin: false, ws: true },
    },
  },
  preview: { port, strictPort: true, host: '127.0.0.1' },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test/setup.ts'],
    css: false,
    restoreMocks: true,
    testTimeout: 15000,
    include: ['src/**/*.test.{ts,tsx}'],
  },
})
