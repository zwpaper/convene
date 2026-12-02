import path from 'node:path';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig, type ProxyOptions } from 'vite';

const target = process.env.CONVENE_API_URL || 'http://127.0.0.1:8080';
const devTailscaleLogin = process.env.CONVENE_DEV_TAILSCALE_LOGIN;
const devTailscaleName = process.env.CONVENE_DEV_TAILSCALE_NAME;

function configureProxy(proxy: Parameters<NonNullable<ProxyOptions['configure']>>[0]) {
  proxy.on('proxyReq', (proxyReq, req) => {
    if (devTailscaleLogin && !req.headers['tailscale-user-login']) {
      proxyReq.setHeader('Tailscale-User-Login', devTailscaleLogin);
      if (devTailscaleName && !req.headers['tailscale-user-name']) {
        proxyReq.setHeader('Tailscale-User-Name', devTailscaleName);
      }
    }
  });
}

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target,
        changeOrigin: true,
        configure: configureProxy,
      },
      '/healthz': {
        target,
        changeOrigin: true,
        configure: configureProxy,
      },
    },
  },
});
