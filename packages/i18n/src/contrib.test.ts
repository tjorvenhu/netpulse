import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import { describe, expect, it } from 'vitest';

import { sharedMessages } from './messages';

// The backend owns the catalog of distinctions. Reading its source keeps the dictionary from
// drifting without a running server.
const source = readFileSync(
  fileURLToPath(new URL('../../../backend/internal/community/achievements.go', import.meta.url)),
  'utf8',
);

interface BackendDefinition {
  key: string;
  category: string;
  name: string;
}

const definitions: BackendDefinition[] = [
  ...source.matchAll(/\{Key: "([a-z0-9_]+)", Category: "([a-z_]+)", Name: "([^"]+)"/g),
].map(([, key = '', category = '', name = '']) => ({ key, category, name }));
const units = [
  ...new Set([...source.matchAll(/Unit: "([a-z_]+)"/g)].map((match) => match[1] ?? '')),
];

describe('distinctions of the backend', () => {
  it('are found in achievements.go', () => {
    expect(definitions.length).toBeGreaterThanOrEqual(12);
    expect(units.length).toBeGreaterThan(0);
  });

  it.each(['en', 'de'] as const)('all have a name and a description in %s', (locale) => {
    const { achievement } = sharedMessages[locale].contrib;
    for (const { key } of definitions) {
      const entry = (
        achievement as Record<string, { name: string; description: string } | undefined>
      )[key];
      expect(entry, key).toBeDefined();
      expect(entry?.name.trim(), key).not.toBe('');
      expect(entry?.description.trim(), key).not.toBe('');
    }
  });

  it('carry the English name of the API', () => {
    const { achievement } = sharedMessages.en.contrib;
    for (const { key, name } of definitions) {
      expect((achievement as Record<string, { name: string }>)[key]?.name, key).toBe(name);
    }
  });

  it('leave no key in the dictionary that the backend does not know', () => {
    const known = new Set(definitions.map((definition) => definition.key));
    expect(
      Object.keys(sharedMessages.en.contrib.achievement).filter((key) => !known.has(key)),
    ).toEqual([]);
  });

  it.each(['en', 'de'] as const)('name every category and progress unit in %s', (locale) => {
    const messages = sharedMessages[locale];
    for (const { category } of definitions) {
      expect(Object.keys(messages.state.achievementCategory), category).toContain(category);
    }
    for (const unit of units) {
      expect(Object.keys(messages.contrib.progressUnit), unit).toContain(unit);
    }
  });
});
