import { defineConfig, devices } from '@playwright/test';

// Smoke tests run against a running Floorproof service (the Docker image in
// CI). BASE_URL selects it; PW_CHANNEL picks an installed browser such as
// "msedge" instead of Playwright's bundled Chromium.
const channel = process.env.PW_CHANNEL || undefined;

export default defineConfig({
  testDir: './tests',
  outputDir: './test-results',
  // Software WebGL (SwiftShader) is slow, so give the 3D view room to load.
  timeout: 180_000,
  expect: { timeout: 30_000 },
  fullyParallel: false,
  workers: 1,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI
    ? [['list'], ['html', { open: 'never', outputFolder: 'playwright-report' }]]
    : [['list']],
  use: {
    baseURL: process.env.BASE_URL || 'http://localhost:8080',
    acceptDownloads: true,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    {
      name: 'chromium',
      use: {
        ...devices['Desktop Chrome'],
        channel,
        viewport: { width: 1280, height: 800 },
        launchOptions: {
          // Headless CI machines have no GPU: render WebGL2 with SwiftShader.
          args: ['--use-angle=swiftshader', '--enable-unsafe-swiftshader', '--ignore-gpu-blocklist'],
        },
      },
    },
  ],
});
