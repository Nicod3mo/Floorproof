import { defineConfig } from 'vite';

// The Go service (server/) serves the API on :8080. During development Vite
// serves the UI and forwards API and health requests to it.
const backend = process.env.FLOORPROOF_API ?? 'http://localhost:8080';
const proxy = {
  '/api': { target: backend, changeOrigin: true },
  '/healthz': { target: backend, changeOrigin: true },
};

export default defineConfig({
  // Absolute asset URLs: the SPA is also served from nested routes (/r/<id>).
  base: '/',
  server: { proxy },
  preview: { proxy },
  build: {
    outDir: 'dist',
    // Spark ships its WASM sorter and worker inlined, so the lazily loaded
    // gallery chunk is large by design.
    chunkSizeWarningLimit: 4096,
  },
});
