import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    environment: 'jsdom',
    globals: true,
    include: ['src/**/*.test.{ts,tsx}'],
    // contract.test-d.ts holds the client against the server's types (types-openapi.ts). Type
    // tests run with tsc, so a drift fails `pnpm test` as well as `pnpm typecheck`.
    typecheck: {
      enabled: true,
      include: ['src/**/*.test-d.ts'],
      tsconfig: './tsconfig.json',
    },
  },
});
