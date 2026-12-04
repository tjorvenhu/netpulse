/**
 * The browser half of a passkey ceremony. The server answers `public_key` (PasskeyOptions) in the
 * JSON form of the WebAuthn options, with binary fields as base64url. These helpers turn it into
 * what navigator.credentials expects and the answer back into JSON for the finish routes.
 *
 * No dependency: browsers that know PublicKeyCredential.parseCreationOptionsFromJSON and
 * toJSON() use them, the others go through the small converters below.
 */

export type PasskeyErrorCode = 'unsupported' | 'cancelled' | 'failed';

/** A ceremony that did not produce a credential. `cancelled` covers a closed dialog and a timeout. */
export class PasskeyError extends Error {
  readonly code: PasskeyErrorCode;
  constructor(code: PasskeyErrorCode, message?: string) {
    super(message ?? code);
    this.name = 'PasskeyError';
    this.code = code;
  }
}

/** True where the browser can create and use passkeys at all. */
export function passkeysSupported(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.PublicKeyCredential === 'function' &&
    typeof navigator !== 'undefined' &&
    typeof navigator.credentials?.create === 'function'
  );
}

export function base64urlToBuffer(value: string): ArrayBuffer {
  const base64 = value.replace(/-/g, '+').replace(/_/g, '/');
  const padded = base64 + '='.repeat((4 - (base64.length % 4)) % 4);
  const binary = atob(padded);
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) out[i] = binary.charCodeAt(i);
  return out.buffer;
}

export function bufferToBase64url(value: ArrayBuffer | ArrayBufferView): string {
  const bytes =
    value instanceof ArrayBuffer
      ? new Uint8Array(value)
      : new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
  let binary = '';
  for (const b of bytes) binary += String.fromCharCode(b);
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

type Json = Record<string, unknown>;

const asObject = (v: unknown): Json => (v && typeof v === 'object' ? (v as Json) : {});

function descriptors(list: unknown): PublicKeyCredentialDescriptor[] | undefined {
  if (!Array.isArray(list)) return undefined;
  return list.map((d) => {
    const o = asObject(d);
    return {
      ...(o as unknown as PublicKeyCredentialDescriptor),
      id: base64urlToBuffer(String(o.id ?? '')),
    };
  });
}

/** Options of navigator.credentials.create from the server's JSON. */
export function creationOptions(publicKey: unknown): PublicKeyCredentialCreationOptions {
  const o = asObject(publicKey);
  const user = asObject(o.user);
  const exclude = descriptors(o.excludeCredentials);
  return {
    ...(o as unknown as PublicKeyCredentialCreationOptions),
    challenge: base64urlToBuffer(String(o.challenge ?? '')),
    user: {
      ...(user as unknown as PublicKeyCredentialUserEntity),
      id: base64urlToBuffer(String(user.id ?? '')),
    },
    ...(exclude ? { excludeCredentials: exclude } : {}),
  };
}

/** Options of navigator.credentials.get from the server's JSON. */
export function requestOptions(publicKey: unknown): PublicKeyCredentialRequestOptions {
  const o = asObject(publicKey);
  const allow = descriptors(o.allowCredentials);
  return {
    ...(o as unknown as PublicKeyCredentialRequestOptions),
    challenge: base64urlToBuffer(String(o.challenge ?? '')),
    ...(allow ? { allowCredentials: allow } : {}),
  };
}

/** The JSON form of a credential, as the server's finish routes read it. */
export function credentialToJSON(credential: PublicKeyCredential): Json {
  const withJSON = credential as PublicKeyCredential & { toJSON?: () => unknown };
  if (typeof withJSON.toJSON === 'function') {
    try {
      return asObject(withJSON.toJSON());
    } catch {
      // Some password managers wrap the credential and break toJSON: fall through.
    }
  }
  const r = credential.response;
  const response: Json = { clientDataJSON: bufferToBase64url(r.clientDataJSON) };
  if ('attestationObject' in r) {
    const att = r as AuthenticatorAttestationResponse;
    response.attestationObject = bufferToBase64url(att.attestationObject);
    if (typeof att.getTransports === 'function') response.transports = att.getTransports();
  } else {
    const ass = r as AuthenticatorAssertionResponse;
    response.authenticatorData = bufferToBase64url(ass.authenticatorData);
    response.signature = bufferToBase64url(ass.signature);
    if (ass.userHandle) response.userHandle = bufferToBase64url(ass.userHandle);
  }
  return {
    id: credential.id,
    rawId: bufferToBase64url(credential.rawId),
    type: credential.type,
    response,
    authenticatorAttachment: credential.authenticatorAttachment ?? undefined,
    clientExtensionResults: credential.getClientExtensionResults(),
  };
}

function failure(err: unknown): PasskeyError {
  if (err instanceof PasskeyError) return err;
  const name = err instanceof Error ? err.name : '';
  if (name === 'NotAllowedError' || name === 'AbortError') return new PasskeyError('cancelled');
  if (name === 'NotSupportedError' || name === 'SecurityError')
    return new PasskeyError('unsupported', String(err));
  return new PasskeyError('failed', err instanceof Error ? err.message : String(err));
}

/** Runs navigator.credentials.create with the server's options and returns the credential as JSON. */
export async function createPasskey(publicKey: unknown, signal?: AbortSignal): Promise<Json> {
  if (!passkeysSupported()) throw new PasskeyError('unsupported');
  try {
    const credential = await navigator.credentials.create({
      publicKey: creationOptions(publicKey),
      signal,
    });
    if (!credential) throw new PasskeyError('cancelled');
    return credentialToJSON(credential as PublicKeyCredential);
  } catch (err) {
    throw failure(err);
  }
}

/** Runs navigator.credentials.get with the server's options and returns the assertion as JSON. */
export async function getPasskey(publicKey: unknown, signal?: AbortSignal): Promise<Json> {
  if (!passkeysSupported()) throw new PasskeyError('unsupported');
  try {
    const credential = await navigator.credentials.get({
      publicKey: requestOptions(publicKey),
      signal,
    });
    if (!credential) throw new PasskeyError('cancelled');
    return credentialToJSON(credential as PublicKeyCredential);
  } catch (err) {
    throw failure(err);
  }
}
