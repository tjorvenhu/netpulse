import { describe, expect, it } from 'vitest';

import { commonBasis } from './basis';

describe('commonBasis', () => {
  it.each([
    ['none selected', [], ''],
    ['all the same', ['operator_documented', 'operator_documented'], 'operator_documented'],
    ['different', ['operator_documented', 'public_service'], ''],
    ['unknown value', ['made_up'], ''],
    ['empty basis', ['', ''], ''],
  ])('%s', (_name, bases, want) => {
    expect(commonBasis(bases.map((approval_basis) => ({ approval_basis })))).toBe(want);
  });
});
