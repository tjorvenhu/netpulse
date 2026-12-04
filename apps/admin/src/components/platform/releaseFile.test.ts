import { describe, expect, it } from 'vitest';

import { parseReleaseFile } from './releaseFile';

const file = {
  version: '1.0.1',
  manifest: {
    artifacts: [
      {
        os: 'linux',
        arch: 'amd64',
        url: 'https://github.com/o/r/releases/download/v1.0.1/netpulse-agent-linux-amd64',
        sha256: 'ab'.repeat(32),
        size: 12345,
        manifest: 'bWFuaWZlc3Q=',
        signature: 'c2ln',
        key_id: '0c85565a3c6b6b2a',
      },
    ],
  },
};

describe('parseReleaseFile', () => {
  it('reads the version and every artifact of release-manifest.json', () => {
    expect(parseReleaseFile(JSON.stringify(file))).toEqual({
      version: '1.0.1',
      artifacts: [
        {
          os: 'linux',
          arch: 'amd64',
          url: file.manifest.artifacts[0]!.url,
          sha256: 'ab'.repeat(32),
          size: '12345',
          manifest: 'bWFuaWZlc3Q=',
          signature: 'c2ln',
          keyId: '0c85565a3c6b6b2a',
        },
      ],
    });
  });

  it.each([
    ['not JSON', 'release 1.0.1'],
    ['no version', JSON.stringify({ manifest: file.manifest })],
    ['no artifacts', JSON.stringify({ version: '1.0.1', manifest: { artifacts: [] } })],
    [
      'an artifact that is not an object',
      JSON.stringify({ version: '1.0.1', manifest: { artifacts: ['x'] } }),
    ],
    ['null', 'null'],
  ])('refuses %s', (_, text) => {
    expect(parseReleaseFile(text)).toBeNull();
  });
});
