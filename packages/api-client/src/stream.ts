import { isDemoMode } from './config';
import type { AdminStreamEvent, StreamEvent } from './types';

export type StreamState = 'connecting' | 'open' | 'reconnecting' | 'closed';

export const PUBLIC_STREAM_PATH = '/api/v1/stream';
export const ADMIN_STREAM_PATH = '/api/admin/v1/stream';

/** Event names of both streams. EventSource needs one listener per name. */
const EVENT_NAMES = [
  'stats',
  'cell_activity',
  'incident',
  'routing',
  'heartbeat',
  'node',
  'measurement',
] as const;

export interface StreamOptions<E> {
  onEvent: (event: E) => void;
  onState?: (state: StreamState) => void;
  /** Prefix for the path. Empty in the browser. */
  baseUrl?: string;
  /** First reconnect delay in ms. Doubles up to maxDelayMs, with jitter. */
  minDelayMs?: number;
  maxDelayMs?: number;
  /** Reconnect when nothing arrived for this long. The server sends a heartbeat event. */
  silenceTimeoutMs?: number;
  /** For tests. */
  EventSourceCtor?: typeof EventSource;
  random?: () => number;
  /** Forces the HTTP stream even in demo mode. For tests. */
  forceNetwork?: boolean;
}

export interface StreamHandle {
  close: () => void;
}

/**
 * Opens a server-sent event stream and keeps it open. On an error or on silence the connection
 * is closed and reopened after a backoff (1 s, 2 s, 4 s, up to 30 s, each with up to 30 % jitter).
 * The delay resets once a connection is open.
 */
export function openStream<E extends { event: string; data: unknown }>(
  path: string,
  options: StreamOptions<E>,
): StreamHandle {
  if (isDemoMode && !options.forceNetwork) return openDemo(path, options);

  const Ctor = options.EventSourceCtor ?? globalThis.EventSource;
  const minDelay = options.minDelayMs ?? 1000;
  const maxDelay = options.maxDelayMs ?? 30_000;
  const silenceTimeout = options.silenceTimeoutMs ?? 60_000;
  const random = options.random ?? Math.random;

  let source: EventSource | null = null;
  let closed = false;
  let attempt = 0;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;
  let silenceTimer: ReturnType<typeof setTimeout> | undefined;

  const setState = (state: StreamState) => options.onState?.(state);

  const armSilenceTimer = () => {
    clearTimeout(silenceTimer);
    if (silenceTimeout > 0) silenceTimer = setTimeout(reconnect, silenceTimeout);
  };

  function disconnect() {
    clearTimeout(silenceTimer);
    if (source) {
      source.onopen = null;
      source.onerror = null;
      source.close();
      source = null;
    }
  }

  function reconnect() {
    if (closed) return;
    disconnect();
    const delay = Math.min(maxDelay, minDelay * 2 ** attempt) * (1 + random() * 0.3);
    attempt += 1;
    setState('reconnecting');
    clearTimeout(retryTimer);
    retryTimer = setTimeout(connect, delay);
  }

  function connect() {
    if (closed) return;
    if (!Ctor) {
      setState('closed');
      return;
    }
    if (attempt === 0) setState('connecting');
    const next = new Ctor(`${options.baseUrl ?? ''}${path}`, { withCredentials: true });
    source = next;
    next.onopen = () => {
      attempt = 0;
      setState('open');
      armSilenceTimer();
    };
    next.onerror = reconnect;
    for (const name of EVENT_NAMES) {
      next.addEventListener(name, (message: MessageEvent<string>) => {
        armSilenceTimer();
        let data: unknown;
        try {
          data = JSON.parse(message.data);
        } catch {
          return;
        }
        options.onEvent({ event: name, data } as E);
      });
    }
  }

  connect();

  return {
    close() {
      closed = true;
      clearTimeout(retryTimer);
      disconnect();
      setState('closed');
    },
  };
}

function openDemo<E extends { event: string; data: unknown }>(
  path: string,
  options: StreamOptions<E>,
): StreamHandle {
  let closed = false;
  let stop: (() => void) | null = null;
  options.onState?.('connecting');
  void import('./demo/index').then((demo) => {
    if (closed) return;
    stop = demo.openDemoStream(path, (event) => options.onEvent(event as E));
    options.onState?.('open');
  });
  return {
    close() {
      closed = true;
      stop?.();
      options.onState?.('closed');
    },
  };
}

export function openPublicStream(options: StreamOptions<StreamEvent>): StreamHandle {
  return openStream<StreamEvent>(PUBLIC_STREAM_PATH, options);
}

export function openAdminStream(options: StreamOptions<AdminStreamEvent>): StreamHandle {
  return openStream<AdminStreamEvent>(ADMIN_STREAM_PATH, options);
}
