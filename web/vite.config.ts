import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// assumptions: Vite 5 + React 18, dev proxy /api -> http://localhost:8080 (Fiber backend)
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: true,
      },
    },
  },
  preview: { port: 5173 },
  build: {
    sourcemap: false,
    chunkSizeWarningLimit: 600,
    rollupOptions: {
      output: {
        manualChunks: {
          vendor: ['react', 'react-dom', 'react-router-dom'],
          query: ['@tanstack/react-query'],
          forms: ['react-hook-form', 'zod'],
          i18n: ['i18next', 'react-i18next'],
        },
      },
    },
  },
});
