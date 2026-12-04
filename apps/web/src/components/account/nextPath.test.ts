import { describe, expect, it } from 'vitest';

import { safeNextPath } from './nextPath';

describe('safeNextPath', () => {
  it.each([
    ['/account/nodes/1', '/account/nodes/1'],
    ['/claim?code=AB12-CD34', '/claim?code=AB12-CD34'],
    [undefined, '/account'],
    ['', '/account'],
    ['https://example.org/', '/account'],
    ['//example.org/', '/account'],
    ['/\\example.org', '/account'],
    ['javascript:alert(1)', '/account'],
    ['/account\n', '/account'],
  ])('%s gives %s', (input, expected) => {
    expect(safeNextPath(input)).toBe(expected);
  });

  it('takes the first value of a repeated parameter', () => {
    expect(safeNextPath(['/coverage', '//evil'])).toBe('/coverage');
  });
});
