import type { Transport } from '../transport';
import type { DemoOptions } from './contract';

/**
 * A transport that loads the fixture provider on first use. The dynamic import keeps the
 * fixtures out of every bundle that does not run in demo mode.
 */
export function createLazyDemoTransport(options?: DemoOptions): Transport {
  let loading: Promise<Transport> | null = null;
  const load = () =>
    (loading ??= import('./index').then((demo) => demo.createDemoTransport(options)));
  return {
    request: async (request) => (await load()).request(request),
    text: async (request) => (await load()).text(request),
  };
}
