import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  ADMIN_STREAM_PATH,
  openAdminStream,
  openPublicStream,
  openStream,
  PUBLIC_STREAM_PATH,
  type StreamOptions,
  type StreamState,
} from './stream';

type Listener = (message: MessageEvent<string>) => void;

interface FakeSource {
  url: string;
  init: EventSourceInit | undefined;
  closed: boolean;
  onopen: (() => void) | null;
  onerror: (() => void) | null;
  /** The server accepted the connection. */
  open(): void;
  /** The connection broke. */
  fail(): void;
  /** The server sent `event: name` with `data`. */
  emit(name: string, data: string): void;
}

/** An EventSource the test drives by hand. Every `new` is recorded in `sources`. */
function fakeEventSource() {
  const sources: FakeSource[] = [];

  class Fake implements FakeSource {
    closed = false;
    onopen: (() => void) | null = null;
    onerror: (() => void) | null = null;
    private listeners = new Map<string, Listener[]>();

    constructor(
      readonly url: string,
      readonly init: EventSourceInit | undefined,
    ) {
      sources.push(this);
    }

    addEventListener(name: string, listener: Listener): void {
      this.listeners.set(name, [...(this.listeners.get(name) ?? []), listener]);
    }

    close(): void {
      this.closed = true;
    }

    open(): void {
      this.onopen?.();
    }

    fail(): void {
      this.onerror?.();
    }

    emit(name: string, data: string): void {
      for (const listener of this.listeners.get(name) ?? []) listener({ data } as MessageEvent<string>);
    }
  }

  const last = (): FakeSource => {
    const source = sources.at(-1);
    if (!source) throw new Error('no EventSource was created');
    return source;
  };

  return { Ctor: Fake as unknown as typeof EventSource, sources, last };
}

interface TestEvent {
  event: string;
  data: unknown;
}

function open(options: Partial<StreamOptions<TestEvent>> = {}, path = '/api/v1/stream') {
  const fake = fakeEventSource();
  const events: TestEvent[] = [];
  const states: StreamState[] = [];
  const handle = openStream<TestEvent>(path, {
    onEvent: (event) => events.push(event),
    onState: (state) => states.push(state),
    EventSourceCtor: fake.Ctor,
    random: () => 0,
    forceNetwork: true,
    ...options,
  });
  return { ...fake, events, states, handle };
}

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('openStream: connection', () => {
  it('opens the path with credentials and reports connecting, then open', () => {
    const stream = open();
    expect(stream.sources).toHaveLength(1);
    expect(stream.last().url).toBe('/api/v1/stream');
    expect(stream.last().init).toEqual({ withCredentials: true });
    expect(stream.states).toEqual(['connecting']);

    stream.last().open();
    expect(stream.states).toEqual(['connecting', 'open']);
  });

  it('prefixes the base URL', () => {
    const stream = open({ baseUrl: 'https://api.example.org' }, ADMIN_STREAM_PATH);
    expect(stream.last().url).toBe('https://api.example.org/api/admin/v1/stream');
  });

  it('opens the public and the admin stream on their paths', () => {
    const fake = fakeEventSource();
    const options = { onEvent: () => {}, EventSourceCtor: fake.Ctor, forceNetwork: true };
    openPublicStream(options);
    openAdminStream(options);
    expect(fake.sources.map((source) => source.url)).toEqual([PUBLIC_STREAM_PATH, ADMIN_STREAM_PATH]);
    expect(PUBLIC_STREAM_PATH).toBe('/api/v1/stream');
    expect(ADMIN_STREAM_PATH).toBe('/api/admin/v1/stream');
  });

  it('works without onState', () => {
    const fake = fakeEventSource();
    const handle = openStream<TestEvent>('/api/v1/stream', {
      onEvent: () => {},
      EventSourceCtor: fake.Ctor,
      forceNetwork: true,
    });
    fake.last().open();
    fake.last().fail();
    expect(() => handle.close()).not.toThrow();
  });

  it('reports closed and does not throw where EventSource does not exist', () => {
    vi.stubGlobal('EventSource', undefined);
    const states: StreamState[] = [];
    const handle = openStream<TestEvent>('/api/v1/stream', {
      onEvent: () => {},
      onState: (state) => states.push(state),
      forceNetwork: true,
    });
    expect(states).toEqual(['closed']);
    expect(() => handle.close()).not.toThrow();
  });

  it('uses the global EventSource when none is injected', () => {
    const fake = fakeEventSource();
    vi.stubGlobal('EventSource', fake.Ctor);
    openStream<TestEvent>('/api/v1/stream', { onEvent: () => {}, forceNetwork: true });
    expect(fake.sources).toHaveLength(1);
  });
});

describe('openStream: events', () => {
  const named: { name: string; data: unknown }[] = [
    { name: 'stats', data: { nodes_online: 4812, measurements_per_sec: 1930.5 } },
    { name: 'cell_activity', data: [{ cell: '8a1f', count: 3 }] },
    { name: 'incident', data: { id: 'inc_1', status: 'confirmed' } },
    { name: 'routing', data: { id: 'rt_1', kind: 'leak' } },
    { name: 'heartbeat', data: { at: '2026-12-04T10:00:00Z' } },
    { name: 'node', data: { id: 'node_1', status: 'offline' } },
    { name: 'measurement', data: { id: 'm_1', success: false, rtt_ms: null } },
  ];

  it.each(named)('delivers a $name event with its parsed data', ({ name, data }) => {
    const stream = open();
    stream.last().open();
    stream.last().emit(name, JSON.stringify(data));
    expect(stream.events).toEqual([{ event: name, data }]);
  });

  it('delivers events in the order they arrive', () => {
    const stream = open();
    stream.last().open();
    stream.last().emit('stats', '{"n":1}');
    stream.last().emit('heartbeat', '{}');
    stream.last().emit('stats', '{"n":2}');
    expect(stream.events).toEqual([
      { event: 'stats', data: { n: 1 } },
      { event: 'heartbeat', data: {} },
      { event: 'stats', data: { n: 2 } },
    ]);
  });

  const malformed: { name: string; data: string }[] = [
    { name: 'an empty string', data: '' },
    { name: 'cut off JSON', data: '{"nodes_online":' },
    { name: 'plain text', data: 'ping' },
    { name: 'the text undefined', data: 'undefined' },
  ];

  it.each(malformed)('ignores $name and keeps the stream open', ({ data }) => {
    const stream = open();
    stream.last().open();
    stream.last().emit('stats', data);
    stream.last().emit('stats', '{"nodes_online":7}');

    expect(stream.events).toEqual([{ event: 'stats', data: { nodes_online: 7 } }]);
    expect(stream.states).toEqual(['connecting', 'open']);
    expect(stream.sources).toHaveLength(1);
    expect(stream.last().closed).toBe(false);
  });

  it('does not deliver events with a name the streams do not define', () => {
    const stream = open();
    stream.last().open();
    stream.last().emit('message', '{"n":1}');
    stream.last().emit('shutdown', '{"n":2}');
    expect(stream.events).toEqual([]);
  });
});

describe('openStream: reconnect', () => {
  /** Breaks the current connection and asserts that the next one starts after exactly `delay` ms. */
  function expectReconnectAfter(stream: ReturnType<typeof open>, delay: number) {
    const before = stream.sources.length;
    const broken = stream.last();
    broken.fail();
    expect(broken.closed).toBe(true);
    expect(stream.states.at(-1)).toBe('reconnecting');

    vi.advanceTimersByTime(delay - 1);
    expect(stream.sources).toHaveLength(before);
    vi.advanceTimersByTime(1);
    expect(stream.sources).toHaveLength(before + 1);
    expect(stream.last()).not.toBe(broken);
  }

  it('reconnects after 1, 2, 4, 8, 16 and then every 30 seconds', () => {
    const stream = open();
    for (const delay of [1000, 2000, 4000, 8000, 16_000, 30_000, 30_000, 30_000]) {
      expectReconnectAfter(stream, delay);
    }
    expect(stream.sources).toHaveLength(9);
    expect(stream.states).toEqual(['connecting', ...Array<StreamState>(8).fill('reconnecting')]);
  });

  it('reconnects to the same URL', () => {
    const stream = open({ baseUrl: 'https://api.example.org' });
    expectReconnectAfter(stream, 1000);
    expect(stream.sources.map((source) => source.url)).toEqual([
      'https://api.example.org/api/v1/stream',
      'https://api.example.org/api/v1/stream',
    ]);
    expect(stream.last().init).toEqual({ withCredentials: true });
  });

  const jitter: { random: number; delays: number[] }[] = [
    { random: 0, delays: [1000, 2000, 4000] },
    { random: 0.5, delays: [1150, 2300, 4600] },
    { random: 1, delays: [1300, 2600, 5200] },
  ];

  it.each(jitter)('adds up to 30 % jitter (random = $random)', ({ random, delays }) => {
    const stream = open({ random: () => random });
    for (const delay of delays) expectReconnectAfter(stream, delay);
  });

  it('applies the jitter on top of the upper limit', () => {
    const stream = open({ random: () => 0.5, minDelayMs: 20_000, maxDelayMs: 30_000 });
    expectReconnectAfter(stream, 23_000);
    expectReconnectAfter(stream, 34_500);
    expectReconnectAfter(stream, 34_500);
  });

  it('uses the given first and longest delay', () => {
    const stream = open({ minDelayMs: 100, maxDelayMs: 500 });
    for (const delay of [100, 200, 400, 500, 500]) expectReconnectAfter(stream, delay);
  });

  it('starts over at the first delay once a connection is open', () => {
    const stream = open();
    expectReconnectAfter(stream, 1000);
    expectReconnectAfter(stream, 2000);
    expectReconnectAfter(stream, 4000);

    stream.last().open();
    expect(stream.states.at(-1)).toBe('open');

    expectReconnectAfter(stream, 1000);
    expectReconnectAfter(stream, 2000);
  });

  it('delivers events of the new connection after a reconnect', () => {
    const stream = open();
    stream.last().open();
    stream.last().emit('stats', '{"n":1}');
    expectReconnectAfter(stream, 1000);
    stream.last().open();
    stream.last().emit('stats', '{"n":2}');

    expect(stream.events).toEqual([
      { event: 'stats', data: { n: 1 } },
      { event: 'stats', data: { n: 2 } },
    ]);
    expect(stream.states).toEqual(['connecting', 'open', 'reconnecting', 'open']);
  });

  it('ignores a second error of a connection it already gave up', () => {
    const stream = open();
    const broken = stream.last();
    broken.fail();
    broken.fail();
    expect(broken.onerror).toBeNull();
    expect(broken.onopen).toBeNull();

    vi.advanceTimersByTime(1000);
    expect(stream.sources).toHaveLength(2);
    expect(stream.states).toEqual(['connecting', 'reconnecting']);
  });
});

describe('openStream: silence', () => {
  it('reconnects when nothing arrived for 60 seconds', () => {
    const stream = open();
    const first = stream.last();
    first.open();

    vi.advanceTimersByTime(59_999);
    expect(first.closed).toBe(false);
    vi.advanceTimersByTime(1);
    expect(first.closed).toBe(true);
    expect(stream.states).toEqual(['connecting', 'open', 'reconnecting']);

    vi.advanceTimersByTime(1000);
    expect(stream.sources).toHaveLength(2);
  });

  it('every event, the heartbeat included, postpones the timeout', () => {
    const stream = open();
    const first = stream.last();
    first.open();

    vi.advanceTimersByTime(50_000);
    first.emit('heartbeat', '{}');
    vi.advanceTimersByTime(50_000);
    first.emit('stats', 'not json');
    vi.advanceTimersByTime(59_999);
    expect(first.closed).toBe(false);

    vi.advanceTimersByTime(1);
    expect(first.closed).toBe(true);
  });

  it('uses the given timeout', () => {
    const stream = open({ silenceTimeoutMs: 5000 });
    stream.last().open();
    vi.advanceTimersByTime(5000);
    expect(stream.states.at(-1)).toBe('reconnecting');
  });

  it('never times out with a timeout of 0', () => {
    const stream = open({ silenceTimeoutMs: 0 });
    stream.last().open();
    vi.advanceTimersByTime(24 * 60 * 60 * 1000);
    expect(stream.sources).toHaveLength(1);
    expect(stream.states).toEqual(['connecting', 'open']);
  });
});

describe('openStream: close', () => {
  it('closes the connection and reports closed', () => {
    const stream = open();
    const source = stream.last();
    source.open();
    stream.handle.close();

    expect(source.closed).toBe(true);
    expect(stream.states).toEqual(['connecting', 'open', 'closed']);
  });

  it('does not reconnect when the retry was already scheduled', () => {
    const stream = open();
    stream.last().fail();
    expect(stream.states.at(-1)).toBe('reconnecting');

    stream.handle.close();
    vi.advanceTimersByTime(10 * 60 * 1000);
    expect(stream.sources).toHaveLength(1);
    expect(stream.states.at(-1)).toBe('closed');
  });

  it('does not reconnect on an error or on silence after close', () => {
    const stream = open();
    const source = stream.last();
    source.open();
    stream.handle.close();

    source.fail();
    vi.advanceTimersByTime(10 * 60 * 1000);
    expect(stream.sources).toHaveLength(1);
    expect(stream.states).toEqual(['connecting', 'open', 'closed']);
    expect(vi.getTimerCount()).toBe(0);
  });
});
