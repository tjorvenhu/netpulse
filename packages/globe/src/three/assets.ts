import { ClampToEdgeWrapping, LinearFilter, LinearMipmapLinearFilter, RedFormat, RepeatWrapping, Texture } from "three";
import { triangulateCountry, type World } from "../core/countries";
import { latLonToVec3 } from "../core/geo";

export { assetUrl, loadWorld } from "../core/loadWorld";

/**
 * Loads an equirectangular earth texture. Decoding happens off the main
 * thread (createImageBitmap); only the upload to the GPU blocks, once.
 * Single channel textures are uploaded as R8 and take a quarter of the memory.
 */
export async function loadEarthTexture(url: string, channels: "color" | "gray", anisotropy: number, signal: AbortSignal): Promise<Texture> {
  const response = await fetch(url, { signal });
  if (!response.ok) throw new Error(`${url}: HTTP ${response.status}`);
  const blob = await response.blob();
  let texture: Texture;
  if (typeof createImageBitmap === "function") {
    const bitmap = await createImageBitmap(blob, { imageOrientation: "flipY", premultiplyAlpha: "none", colorSpaceConversion: "none" });
    texture = new Texture(bitmap);
    texture.flipY = false;
  } else {
    const image = new Image();
    const objectUrl = URL.createObjectURL(blob);
    try {
      image.src = objectUrl;
      await image.decode();
    } finally {
      URL.revokeObjectURL(objectUrl);
    }
    texture = new Texture(image);
    texture.flipY = true;
  }
  if (signal.aborted) {
    disposeTexture(texture);
    throw new DOMException("aborted", "AbortError");
  }
  if (channels === "gray") texture.format = RedFormat;
  // Longitude wraps, latitude does not.
  texture.wrapS = RepeatWrapping;
  texture.wrapT = ClampToEdgeWrapping;
  texture.minFilter = LinearMipmapLinearFilter;
  texture.magFilter = LinearFilter;
  texture.generateMipmaps = true;
  texture.anisotropy = anisotropy;
  texture.needsUpdate = true;
  return texture;
}

export function disposeTexture(texture: Texture): void {
  const image = texture.image as { close?: () => void } | null;
  texture.dispose();
  image?.close?.();
}

const yieldToMain = (): Promise<void> => new Promise((resolve) => setTimeout(resolve, 0));

export interface FillGeometry {
  positions: Float32Array;
  countries: Float32Array;
}

/**
 * Triangulates all countries for the fill layer. Runs in slices of a few
 * milliseconds so that it never blocks a frame for long.
 */
export async function buildFillGeometry(world: World, maxEdgeDeg: number, signal: AbortSignal): Promise<FillGeometry | null> {
  const chunks: { index: number; lonLat: number[] }[] = [];
  let total = 0;
  let sliceStart = performance.now();
  for (const country of world.countries) {
    const lonLat: number[] = [];
    triangulateCountry(country, maxEdgeDeg, lonLat);
    chunks.push({ index: country.index, lonLat });
    total += lonLat.length / 2;
    if (performance.now() - sliceStart > 6) {
      await yieldToMain();
      if (signal.aborted) return null;
      sliceStart = performance.now();
    }
  }
  const positions = new Float32Array(total * 3);
  const countries = new Float32Array(total);
  let vertex = 0;
  for (const chunk of chunks) {
    const { lonLat } = chunk;
    for (let i = 0; i < lonLat.length; i += 2) {
      latLonToVec3(lonLat[i + 1]!, lonLat[i]!, positions, vertex * 3);
      countries[vertex++] = chunk.index;
    }
    if (performance.now() - sliceStart > 6) {
      await yieldToMain();
      if (signal.aborted) return null;
      sliceStart = performance.now();
    }
  }
  return { positions, countries };
}
