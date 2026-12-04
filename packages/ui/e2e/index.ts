/**
 * Shared kit of the browser suites in apps/web/e2e and apps/admin/e2e: global setup, fixtures,
 * accessibility, text and hostile-input checks. Not part of the design system bundle.
 */
export * from './a11y';
export * from './fixtures';
export * from './hostile';
export * from './i18n';
export * from './routes';
export { demoAppSetup, type AppName } from './harness';
