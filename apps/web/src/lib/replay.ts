/** The server keeps a fleet snapshot every five minutes. Replay moments are aligned to them. */
export const SNAPSHOT_MS = 300_000;
export const MAX_FRAMES = 24;

/**
 * Moments of an incident replay: from one step before the start to the end of the incident (or
 * `now` while it is open). The step is a multiple of five minutes so that every moment can hit
 * a stored snapshot, and there are never more than MAX_FRAMES moments.
 */
export function replayFrames(startedAt: string, resolvedAt: string | null, now: number): string[] {
  const start = Date.parse(startedAt);
  const end = Math.min(resolvedAt ? Date.parse(resolvedAt) : now, now);
  if (!Number.isFinite(start) || !Number.isFinite(end)) return [];
  const span = Math.max(end - start, SNAPSHOT_MS);
  const step = Math.max(SNAPSHOT_MS, Math.ceil(span / (MAX_FRAMES - 2) / SNAPSHOT_MS) * SNAPSHOT_MS);
  const first = Math.floor(start / SNAPSHOT_MS) * SNAPSHOT_MS - step;
  const frames: string[] = [];
  for (let at = first; at <= end && frames.length < MAX_FRAMES; at += step) {
    frames.push(new Date(at).toISOString());
  }
  return frames;
}

/** Where a moment lies relative to the incident. */
export function replayPhase(at: string, startedAt: string, resolvedAt: string | null): 'before' | 'during' | 'after' {
  const time = Date.parse(at);
  if (time < Date.parse(startedAt)) return 'before';
  if (resolvedAt && time >= Date.parse(resolvedAt)) return 'after';
  return 'during';
}

/** Start of a past time window, floored to a snapshot so the replay finds one. */
export function windowStart(now: number, windowMs: number): string {
  return new Date(Math.floor((now - windowMs) / SNAPSHOT_MS) * SNAPSHOT_MS).toISOString();
}
