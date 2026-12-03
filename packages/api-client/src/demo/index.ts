import { ApiError } from '../errors';
import type { Transport } from '../transport';
import type { AdminStreamEvent } from '../types';
import type { DemoOptions } from './contract';

export * from './contract';

// Placeholder until the fixture provider lands: every request answers 503.
export function createDemoTransport(_options: DemoOptions = {}): Transport {
  const fail = () =>
    Promise.reject(
      new ApiError({
        type: 'about:blank',
        title: 'Unavailable',
        status: 503,
        code: 'unavailable',
        detail: 'The demo fixture provider is not built yet.',
      }),
    );
  return { request: fail, text: fail };
}

export function openDemoStream(
  _path: string,
  _onEvent: (event: AdminStreamEvent) => void,
  _options: DemoOptions = {},
): () => void {
  return () => {};
}
