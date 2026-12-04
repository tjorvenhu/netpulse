import { decodeWorld, type World, type WorldTopology } from "./countries";

export function assetUrl(base: string, file: string): string {
  return `${base.replace(/\/+$/, "")}/${file}`;
}

export async function loadWorld(url: string, signal: AbortSignal): Promise<World> {
  const response = await fetch(url, { signal });
  if (!response.ok) throw new Error(`${url}: HTTP ${response.status}`);
  return decodeWorld((await response.json()) as WorldTopology);
}
