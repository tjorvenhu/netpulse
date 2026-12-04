import { describe, expect, it } from 'vitest';

import {
  DEFAULT_OPTIONS,
  dryRunCommand,
  installArguments,
  isValidToken,
  oneLineCommand,
  readFirstCommand,
  shellQuote,
} from './installCommand';

const URL = 'https://netpulse.example/install.sh';

describe('install command', () => {
  it('leaves defaults out', () => {
    expect(installArguments(DEFAULT_OPTIONS)).toEqual([]);
    expect(oneLineCommand(URL, DEFAULT_OPTIONS)).toBe(`curl -fsSL ${URL} | sudo sh`);
    expect(readFirstCommand(URL, DEFAULT_OPTIONS)).toBe(
      [
        `curl -fsSL ${URL} -o netpulse-install.sh`,
        'less netpulse-install.sh',
        'sudo sh netpulse-install.sh',
      ].join('\n'),
    );
  });

  it.each([
    [{ profile: 'minimal' as const }, ['--profile', 'minimal']],
    [{ channel: 'beta' as const }, ['--channel', 'beta']],
    [{ paused: true }, ['--paused']],
    [{ token: ' abc.DEF_1-2 ' }, ['--token', 'abc.DEF_1-2']],
    [{ token: 'a b' }, []],
    [{ token: "x';rm -rf /" }, []],
  ])('maps %o to %o', (change, expected) => {
    expect(installArguments({ ...DEFAULT_OPTIONS, ...change })).toEqual(expected);
  });

  it('passes arguments through a pipe with -s --', () => {
    const options = { ...DEFAULT_OPTIONS, profile: 'anchor' as const, paused: true };
    expect(oneLineCommand(URL, options)).toBe(
      `curl -fsSL ${URL} | sudo sh -s -- --profile anchor --paused`,
    );
    expect(dryRunCommand(options)).toBe(
      'sudo sh netpulse-install.sh --dry-run --profile anchor --paused',
    );
  });

  it('validates tokens like the script does', () => {
    expect(isValidToken('')).toBe(true);
    expect(isValidToken('tok_123.abc-x')).toBe(true);
    expect(isValidToken('tok$')).toBe(false);
    expect(isValidToken('x'.repeat(513))).toBe(false);
  });

  it('quotes URLs with unusual characters', () => {
    expect(shellQuote(URL)).toBe(URL);
    expect(shellQuote("https://a.example/x?y=1&z='2'")).toBe(
      `'https://a.example/x?y=1&z='\\''2'\\'''`,
    );
  });
});
