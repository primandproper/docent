import { defineConfig, devices } from '@playwright/test';

const PORT = 9321;

// Not tests: this takes the README's screenshots, from the same bundle and
// fixture the browser tests use. Run it with `make screenshots`.
export default defineConfig({
  testDir: 'screenshots',
  outputDir: 'e2e/results',
  workers: 4,
  reporter: 'list',
  use: {
    ...devices['Desktop Safari'],
    baseURL: `http://127.0.0.1:${PORT}`,
    viewport: { width: 1440, height: 900 },
    // Twice the pixels, so the pictures stay sharp on a Retina screen.
    deviceScaleFactor: 2,
    colorScheme: 'light',
  },
  webServer: {
    command: `pnpm exec vite preview --mode mock --outDir e2e/dist --host 127.0.0.1 --port ${PORT} --strictPort`,
    url: `http://127.0.0.1:${PORT}`,
    reuseExistingServer: !process.env.CI,
  },
});
