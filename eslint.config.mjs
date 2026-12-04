import css from '@eslint/css';
import js from '@eslint/js';
import nextPlugin from '@next/eslint-plugin-next';
import jsxA11y from 'eslint-plugin-jsx-a11y';
import reactHooks from 'eslint-plugin-react-hooks';
import globals from 'globals';
import tseslint from 'typescript-eslint';

import netpulse from './tooling/eslint-plugin-netpulse.mjs';

const CODE = ['**/*.{ts,tsx,mts,mjs,js}'];
const APPS = ['apps/*/**/*.{ts,tsx}'];

/** Project rules that replace a native browser element or dialog with a design system component. */
const restrictedSyntax = [
  {
    selector: "JSXOpeningElement[name.name='select']",
    message: 'Do not use a raw <select>. Use Select or Combobox from @netpulse/ui.',
  },
  {
    selector:
      "CallExpression[callee.type='MemberExpression'][callee.property.name=/^(alert|confirm|prompt)$/][callee.object.name=/^(window|globalThis|self)$/]",
    message: 'Do not use alert(), confirm() or prompt(). Use Toast or ConfirmDialog from @netpulse/ui.',
  },
  {
    selector: 'Literal[value=/^#(?:[0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/]',
    message: 'No raw hex colors in code. Use a token (var(--np-*)) or readToken() for canvas drawing.',
  },
];

export default tseslint.config(
  {
    ignores: [
      '**/node_modules/**',
      '**/.next/**',
      '**/dist/**',
      'coverage/**',
      '{apps,packages}/*/coverage/**',
      '**/playwright-report/**',
      '**/test-results/**',
      '**/next-env.d.ts',
      'backend/**',
      'agent/**',
      'protocol/**',
      'infrastructure/**',
      'docs/**',
      'packages/globe/**',
      'tests/**',
    ],
  },

  // TypeScript and JavaScript.
  {
    files: CODE,
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    languageOptions: {
      ecmaVersion: 'latest',
      sourceType: 'module',
      globals: { ...globals.browser, ...globals.node },
    },
    linterOptions: { reportUnusedDisableDirectives: 'error' },
    rules: {
      'no-alert': 'error',
      'no-restricted-globals': [
        'error',
        { name: 'alert', message: 'Use Toast from @netpulse/ui.' },
        { name: 'confirm', message: 'Use ConfirmDialog from @netpulse/ui.' },
        { name: 'prompt', message: 'Use Dialog from @netpulse/ui.' },
      ],
      'no-restricted-syntax': ['error', ...restrictedSyntax],
      'no-console': ['error', { allow: ['warn', 'error'] }],
      eqeqeq: ['error', 'always', { null: 'ignore' }],
      '@typescript-eslint/consistent-type-imports': [
        'error',
        { prefer: 'type-imports', fixStyle: 'inline-type-imports' },
      ],
      '@typescript-eslint/no-unused-vars': [
        'error',
        { argsIgnorePattern: '^_', varsIgnorePattern: '^_', caughtErrorsIgnorePattern: '^_' },
      ],
    },
  },

  // React.
  {
    files: ['**/*.{ts,tsx}'],
    extends: [reactHooks.configs.flat.recommended, jsxA11y.flatConfigs.recommended],
    rules: {
      // The interface has no autofocus outside of dialogs, where focus management needs it.
      'jsx-a11y/no-autofocus': ['error', { ignoreNonDOM: true }],
    },
  },

  // Next.js rules for the two apps.
  {
    files: APPS,
    plugins: { '@next/next': nextPlugin },
    settings: { next: { rootDir: ['apps/web', 'apps/admin'] } },
    rules: {
      ...nextPlugin.configs.recommended.rules,
      ...nextPlugin.configs['core-web-vitals'].rules,
    },
  },

  // Tests may use helpers that the app code may not.
  {
    files: ['**/*.test.{ts,tsx}', '**/e2e/**/*.ts', '**/vitest.setup.ts'],
    rules: {
      'no-console': 'off',
      '@typescript-eslint/no-non-null-assertion': 'off',
    },
  },

  // Stylesheets: colors come from the tokens.
  {
    files: ['**/*.css'],
    language: 'css/css',
    languageOptions: { tolerant: true },
    plugins: { css, netpulse },
    rules: {
      'css/no-duplicate-imports': 'error',
      'css/no-empty-blocks': 'error',
      'netpulse/no-raw-color': 'error',
    },
  },
  {
    files: ['packages/ui/src/tokens.css'],
    rules: { 'netpulse/no-raw-color': 'off' },
  },
);
