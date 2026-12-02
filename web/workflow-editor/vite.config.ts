/// <reference types="vitest/config" />
import { resolve } from 'node:path';
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// Two build modes:
//   `vite build`            -> demo host application (index.html + App.tsx) into dist/app
//   `vite build --mode lib` -> embeddable library (src/index.ts) into dist/lib, React externalized
export default defineConfig(({ mode }) => {
  const isLib = mode === 'lib';
  return {
    plugins: [react()],
    server: {
      // Allow public tunnel hostnames (ngrok) for remote demos; Vite rejects unknown Host headers otherwise.
      allowedHosts: ['.ngrok-free.app', '.ngrok-free.dev', '.ngrok.app', '.ngrok.dev'],
      proxy: {
        '/v1': { target: 'http://localhost:8080', changeOrigin: true },
        '/healthz': { target: 'http://localhost:8080', changeOrigin: true },      },
    },
    build: isLib
      ? {
          outDir: 'dist/lib',
          emptyOutDir: true,
          sourcemap: true,
          lib: {
            entry: resolve(import.meta.dirname, 'src/index.ts'),
            formats: ['es'],
            fileName: 'workflow-editor',
            cssFileName: 'workflow-editor',
          },
          rolldownOptions: {
            // React and React Flow are resolved by the host application.
            external: [/^react($|\/)/, /^react-dom($|\/)/, /^@xyflow\/react($|\/)/],
          },
        }
      : { outDir: 'dist/app', emptyOutDir: true, sourcemap: true },
    test: {
      environment: 'jsdom',
      globals: true,
      setupFiles: ['./src/test/setup.ts'],
      css: false,
      include: ['src/**/*.test.{ts,tsx}'],
    },
  };
});
