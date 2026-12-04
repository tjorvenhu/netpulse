import type { RetentionSetting } from '@netpulse/api-client';

import { parseInteger } from '../work/forms';

/**
 * The rollup chain, finest data first, as `retentionDefs` in
 * backend/internal/adminapi/intel/storage.go marks it. Each member must not be kept longer than
 * the next one. The server checks that rule; the list only groups the form.
 */
export const CHAIN_KEYS: readonly string[] = [
  'retention.raw_days',
  'retention.agg_1m_days',
  'retention.agg_5m_days',
  'retention.agg_1h_days',
  'retention.agg_1d_days',
];

/** A setting that allows 0 keeps its table without limit at 0 days (agg_1d). */
export function isUnlimited(setting: RetentionSetting, days: number): boolean {
  return setting.min_days === 0 && days === 0;
}

/** Whether `to` keeps data for a shorter time than `from`. 0 of an unlimited setting is the longest. */
export function shortens(setting: RetentionSetting, from: number, to: number): boolean {
  if (from === to || isUnlimited(setting, to)) return false;
  if (isUnlimited(setting, from)) return true;
  return to < from;
}

export interface RetentionEdit {
  setting: RetentionSetting;
  days: number;
  shorter: boolean;
}

export interface RetentionPlan {
  /** Keys whose text is not a whole number within the bounds of the setting. */
  invalid: string[];
  /** Settings whose value differs from the current one, in the order of `settings`. */
  changes: RetentionEdit[];
}

/** Reads the form: text per key to the changes it asks for, and the keys that cannot be sent. */
export function planRetention(
  settings: readonly RetentionSetting[],
  values: Readonly<Record<string, string>>,
): RetentionPlan {
  const plan: RetentionPlan = { invalid: [], changes: [] };
  for (const setting of settings) {
    const days = parseInteger(values[setting.key] ?? '', setting.min_days, setting.max_days);
    if (days === null) plan.invalid.push(setting.key);
    else if (days !== setting.days)
      plan.changes.push({ setting, days, shorter: shortens(setting, setting.days, days) });
  }
  return plan;
}

/** The body of PATCH /storage/retention for the changes. */
export function retentionBody(changes: readonly RetentionEdit[]): Record<string, number> {
  return Object.fromEntries(changes.map((change) => [change.setting.key, change.days]));
}

/** Whether ClickHouse (or the cleanup job) applies something other than the setting. Null: not known. */
export function appliedDiffers(setting: RetentionSetting): boolean | null {
  if (setting.applied_days === null) return null;
  return setting.applied_days !== setting.days;
}
