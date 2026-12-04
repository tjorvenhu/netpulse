/**
 * Instance data for one instanced draw call, kept as a dense Float32Array
 * with a fixed number of floats per instance.
 *
 * `sync` diffs a new list of keyed items against the current content: only
 * slots whose values changed are written and reported as dirty ranges, so a
 * data update uploads a few bytes instead of the whole buffer. Removed items
 * are filled by moving the last instance into the hole.
 */
export class InstanceTable {
  readonly stride: number;
  data: Float32Array;
  count = 0;
  /** Bumped whenever `data` is reallocated; the GPU attribute has to be recreated then. */
  generation = 0;

  private capacity: number;
  private keys: string[] = [];
  private readonly slots = new Map<string, number>();
  private readonly scratch: Float32Array;
  private readonly seen = new Set<string>();
  /** Merged dirty ranges as [start, end) slot pairs, valid until the next sync. */
  readonly dirty: number[] = [];

  constructor(stride: number, initialCapacity = 64) {
    this.stride = stride;
    this.capacity = Math.max(1, initialCapacity);
    this.data = new Float32Array(this.capacity * stride);
    this.scratch = new Float32Array(stride);
  }

  slotOf(key: string): number {
    return this.slots.get(key) ?? -1;
  }

  keyAt(slot: number): string | undefined {
    return this.keys[slot];
  }

  /**
   * @param items   the complete new content
   * @param keyOf   stable key of an item
   * @param write   writes `stride` floats for an item into `out` starting at 0
   * @returns number of slots that changed
   */
  sync<T>(items: readonly T[], keyOf: (item: T, index: number) => string, write: (item: T, out: Float32Array, index: number) => void): number {
    const { stride, scratch, seen, slots } = this;
    const dirtySlots: number[] = [];
    seen.clear();

    for (let index = 0; index < items.length; index++) {
      const item = items[index]!;
      const key = keyOf(item, index);
      if (seen.has(key)) continue;
      seen.add(key);
      write(item, scratch, index);

      let slot = slots.get(key);
      if (slot === undefined) {
        slot = this.count++;
        this.ensureCapacity(this.count);
        slots.set(key, slot);
        this.keys[slot] = key;
        this.data.set(scratch, slot * stride);
        dirtySlots.push(slot);
        continue;
      }
      const base = slot * stride;
      const data = this.data;
      let changed = false;
      for (let k = 0; k < stride; k++) {
        if (data[base + k] !== scratch[k]) {
          changed = true;
          break;
        }
      }
      if (changed) {
        data.set(scratch, base);
        dirtySlots.push(slot);
      }
    }

    if (seen.size !== slots.size) {
      // Walk from the end so that a moved instance is never one that is
      // itself about to be removed twice.
      for (let slot = this.count - 1; slot >= 0; slot--) {
        const key = this.keys[slot]!;
        if (seen.has(key)) continue;
        const last = this.count - 1;
        slots.delete(key);
        if (slot !== last) {
          const lastKey = this.keys[last]!;
          this.data.copyWithin(slot * stride, last * stride, (last + 1) * stride);
          this.keys[slot] = lastKey;
          slots.set(lastKey, slot);
          dirtySlots.push(slot);
        }
        this.keys.length = last;
        this.count = last;
      }
    }

    this.dirty.length = 0;
    if (dirtySlots.length === 0) return 0;
    dirtySlots.sort((a, b) => a - b);
    let changedSlots = 0;
    let start = -1;
    let end = -1;
    for (const slot of dirtySlots) {
      if (slot >= this.count) continue;
      if (slot === end - 1) continue;
      if (slot === end) {
        end++;
      } else {
        if (start >= 0) this.dirty.push(start, end);
        start = slot;
        end = slot + 1;
      }
      changedSlots++;
    }
    if (start >= 0) this.dirty.push(start, end);
    return changedSlots;
  }

  clear(): void {
    this.count = 0;
    this.keys.length = 0;
    this.slots.clear();
    this.dirty.length = 0;
  }

  private ensureCapacity(needed: number): void {
    if (needed <= this.capacity) return;
    let capacity = this.capacity;
    while (capacity < needed) capacity *= 2;
    const next = new Float32Array(capacity * this.stride);
    next.set(this.data);
    this.data = next;
    this.capacity = capacity;
    this.generation++;
  }
}
