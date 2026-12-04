/** One file of a release as the register form edits it. */
export interface ArtifactDraft {
  key: number;
  os: string;
  arch: string;
  url: string;
  sha256: string;
  size: string;
  manifest: string;
  signature: string;
  keyId: string;
}

/**
 * Reads release-manifest.json, the file the release workflow publishes (`netpulse-release sign`):
 * `{"version": ..., "manifest": {"artifacts": [...]}}`. Null when the text is not such a file.
 * The server checks every signature again when the release is registered.
 */
export function parseReleaseFile(
  text: string,
): { version: string; artifacts: Omit<ArtifactDraft, 'key'>[] } | null {
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    return null;
  }
  if (typeof data !== 'object' || data === null) return null;
  const { version, manifest } = data as { version?: unknown; manifest?: unknown };
  const list = (manifest as { artifacts?: unknown } | null | undefined)?.artifacts;
  if (typeof version !== 'string' || !Array.isArray(list) || list.length === 0) return null;
  const str = (value: unknown) => (typeof value === 'string' ? value : '');
  const artifacts: Omit<ArtifactDraft, 'key'>[] = [];
  for (const entry of list) {
    if (typeof entry !== 'object' || entry === null) return null;
    const a = entry as Record<string, unknown>;
    artifacts.push({
      os: str(a.os),
      arch: str(a.arch),
      url: str(a.url),
      sha256: str(a.sha256),
      size: typeof a.size === 'number' ? String(a.size) : '',
      manifest: str(a.manifest),
      signature: str(a.signature),
      keyId: str(a.key_id),
    });
  }
  return { version, artifacts };
}
