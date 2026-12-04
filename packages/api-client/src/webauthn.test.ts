import {
  PasskeyError,
  base64urlToBuffer,
  bufferToBase64url,
  createPasskey,
  creationOptions,
  passkeysSupported,
  requestOptions,
} from './webauthn';

const bytes = (b: ArrayBuffer | BufferSource | undefined) =>
  Array.from(new Uint8Array(b instanceof ArrayBuffer ? b : (b as ArrayBufferView).buffer));

describe('webauthn helpers', () => {
  it('round-trips base64url without padding', () => {
    for (const input of [
      [],
      [0],
      [251, 255],
      [1, 2, 3, 4, 5, 6, 7],
      Array.from({ length: 64 }, (_, i) => i * 4),
    ]) {
      const encoded = bufferToBase64url(new Uint8Array(input));
      expect(encoded).not.toMatch(/[+/=]/);
      expect(bytes(base64urlToBuffer(encoded))).toEqual(input);
    }
    expect(bufferToBase64url(new Uint8Array([251, 255]))).toBe('-_8');
  });

  it('turns the server options into binary fields', () => {
    const create = creationOptions({
      challenge: 'AQID',
      rp: { id: 'netpulse.example', name: 'NetPulse' },
      user: { id: 'BAUG', name: 'a@example.org', displayName: 'A' },
      pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
      excludeCredentials: [{ type: 'public-key', id: 'BwgJ' }],
    });
    expect(bytes(create.challenge)).toEqual([1, 2, 3]);
    expect(bytes(create.user.id)).toEqual([4, 5, 6]);
    expect(bytes(create.excludeCredentials?.[0]?.id)).toEqual([7, 8, 9]);
    expect(create.rp.id).toBe('netpulse.example');

    const get = requestOptions({
      challenge: 'AQID',
      rpId: 'netpulse.example',
      userVerification: 'required',
    });
    expect(bytes(get.challenge)).toEqual([1, 2, 3]);
    expect(get.allowCredentials).toBeUndefined();
    expect(get.userVerification).toBe('required');
  });

  it('reports a browser without passkeys', async () => {
    expect(passkeysSupported()).toBe(false);
    await expect(createPasskey({ challenge: 'AQID' })).rejects.toEqual(
      new PasskeyError('unsupported'),
    );
  });
});
