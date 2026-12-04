/**
 * Seeded randomness for the demo world. Nothing in demo/ may call Math.random(): the same seed
 * and the same clock must give the same data on the server and in the browser.
 */

export const DEFAULT_SEED = 20260417;

export const SECOND = 1000;
export const MINUTE = 60 * SECOND;
export const HOUR = 60 * MINUTE;
export const DAY = 24 * HOUR;

export interface Rng {
  /** Uniform in [0, 1). */
  next(): number;
  /** Integer in [min, max], both inclusive. */
  int(min: number, max: number): number;
  float(min: number, max: number): number;
  chance(probability: number): boolean;
  pick<T>(items: readonly T[]): T;
  weighted<T>(items: readonly T[], weight: (item: T) => number): T;
  /** Bell shaped value around mean, clipped to three deviations. */
  normal(mean: number, deviation: number): number;
  hex(length: number): string;
  uuid(): string;
}

export function createRng(seed: number): Rng {
  let state = seed >>> 0;
  const next = (): number => {
    state = (state + 0x6d2b79f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
  const int = (min: number, max: number) => min + Math.floor(next() * (max - min + 1));
  const hex = (length: number) => {
    let out = '';
    for (let i = 0; i < length; i += 1) out += Math.floor(next() * 16).toString(16);
    return out;
  };
  return {
    next,
    int,
    float: (min, max) => min + next() * (max - min),
    chance: (probability) => next() < probability,
    pick<T>(items: readonly T[]): T {
      if (items.length === 0) throw new Error('pick from an empty list');
      return items[Math.floor(next() * items.length)] as T;
    },
    weighted<T>(items: readonly T[], weight: (item: T) => number): T {
      if (items.length === 0) throw new Error('pick from an empty list');
      let total = 0;
      for (const item of items) total += Math.max(0, weight(item));
      let at = next() * total;
      for (const item of items) {
        at -= Math.max(0, weight(item));
        if (at < 0) return item;
      }
      return items[items.length - 1] as T;
    },
    normal(mean, deviation) {
      const sum = next() + next() + next() + next() + next() + next();
      return mean + ((sum - 3) / 0.7071) * deviation;
    },
    hex,
    uuid: () => `${hex(8)}-${hex(4)}-7${hex(3)}-${'89ab'.charAt(int(0, 3))}${hex(3)}-${hex(12)}`,
  };
}

/** FNV-1a over the UTF-16 code units, 32 bit. */
export function hashString(text: string): number {
  let hash = 0x811c9dc5;
  for (let i = 0; i < text.length; i += 1) {
    hash ^= text.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193);
  }
  return hash >>> 0;
}

/** Combines a seed with any number of keys into one 32 bit value. */
export function mix(seed: number, ...parts: (string | number)[]): number {
  let hash = seed >>> 0;
  for (const part of parts) {
    const value =
      typeof part === 'number'
        ? ((Math.floor(part) >>> 0) ^ (Math.floor(part / 4294967296) >>> 0)) >>> 0
        : hashString(part);
    hash ^= value + 0x9e3779b9 + ((hash << 6) >>> 0) + (hash >>> 2);
    hash = Math.imul(hash ^ (hash >>> 16), 0x85ebca6b) >>> 0;
    hash = Math.imul(hash ^ (hash >>> 13), 0xc2b2ae35) >>> 0;
    hash = (hash ^ (hash >>> 16)) >>> 0;
  }
  return hash;
}

/** A generator that depends only on the seed and the keys, not on what was drawn before. */
export function rngFor(seed: number, ...parts: (string | number)[]): Rng {
  return createRng(mix(seed, ...parts));
}

/** One value in [0, 1) that is a pure function of seed, key and bucket. */
export function noise(seed: number, key: string, bucket: number): number {
  return mix(seed, key, bucket) / 4294967296;
}

/** Noise that changes smoothly from bucket to bucket (cosine interpolation). */
export function smoothNoise(seed: number, key: string, position: number): number {
  const base = Math.floor(position);
  const frac = position - base;
  const a = noise(seed, key, base);
  const b = noise(seed, key, base + 1);
  const t = (1 - Math.cos(frac * Math.PI)) / 2;
  return a + (b - a) * t;
}

export function round(value: number, digits = 0): number {
  const factor = 10 ** digits;
  return Math.round(value * factor) / factor;
}

export function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

export function iso(ms: number): string {
  return new Date(ms).toISOString();
}

export function pad(value: number, length: number): string {
  return String(value).padStart(length, '0');
}
