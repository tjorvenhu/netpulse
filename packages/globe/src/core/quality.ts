import type { GlobeQuality } from "../types";

export type QualityTier = "high" | "medium" | "low";
export type TextureTier = "2k" | "4k" | "8k";

export interface QualityProfile {
  tier: QualityTier;
  /** Upper bound for the device pixel ratio the canvas renders at. */
  maxPixelRatio: number;
  /** Segments around the equator of the earth sphere. */
  sphereSegments: number;
  day: TextureTier;
  night: TextureTier;
  aux: TextureTier;
  geo: "110m" | "50m";
  /** Relief shading from the elevation map (three more texture reads per pixel). */
  relief: boolean;
  specular: boolean;
  maxLinks: number;
  arcSegments: number;
  /** Longest edge of a country fill triangle in degrees. */
  fillEdgeDeg: number;
  anisotropy: number;
}

export const QUALITY_PROFILES: Record<QualityTier, QualityProfile> = {
  high: {
    tier: "high",
    maxPixelRatio: 2,
    sphereSegments: 160,
    day: "8k",
    night: "8k",
    aux: "4k",
    geo: "50m",
    relief: true,
    specular: true,
    maxLinks: 400,
    arcSegments: 56,
    fillEdgeDeg: 3,
    anisotropy: 8,
  },
  medium: {
    tier: "medium",
    maxPixelRatio: 2,
    sphereSegments: 112,
    day: "4k",
    night: "4k",
    aux: "2k",
    geo: "50m",
    relief: true,
    specular: true,
    maxLinks: 240,
    arcSegments: 40,
    fillEdgeDeg: 3,
    anisotropy: 4,
  },
  low: {
    tier: "low",
    maxPixelRatio: 1.5,
    sphereSegments: 72,
    day: "2k",
    night: "2k",
    aux: "2k",
    geo: "110m",
    relief: false,
    specular: false,
    maxLinks: 90,
    arcSegments: 24,
    fillEdgeDeg: 4,
    anisotropy: 2,
  },
};

export interface DeviceCapabilities {
  maxTextureSize: number;
  /** Unmasked renderer string when available. */
  renderer: string;
  /** navigator.deviceMemory in GB, undefined where the browser does not tell. */
  deviceMemory: number | undefined;
  hardwareConcurrency: number;
  /** Primary input is touch. */
  coarsePointer: boolean;
  /** Shorter side of the screen in CSS pixels. */
  screenMin: number;
}

const SOFTWARE_RENDERERS = /swiftshader|llvmpipe|software|basic render/i;

/**
 * Picks a quality tier for "auto". Deliberately conservative: a phone or a
 * software renderer gets the low tier, the high tier needs a desktop class
 * device that can hold 8k textures.
 */
export function pickQuality(requested: GlobeQuality, caps: DeviceCapabilities): QualityProfile {
  let tier: QualityTier;
  if (requested !== "auto") {
    tier = requested;
  } else if (SOFTWARE_RENDERERS.test(caps.renderer) || caps.maxTextureSize < 4096) {
    tier = "low";
  } else if (caps.coarsePointer && caps.screenMin < 600) {
    tier = "low";
  } else if (caps.coarsePointer || caps.maxTextureSize < 8192 || (caps.deviceMemory !== undefined && caps.deviceMemory < 8) || caps.hardwareConcurrency < 8) {
    tier = "medium";
  } else {
    tier = "high";
  }
  const profile = { ...QUALITY_PROFILES[tier] };
  // Never ask for a texture the GPU cannot hold, whatever was requested.
  const fit = (wanted: TextureTier): TextureTier => {
    if (wanted === "8k" && caps.maxTextureSize < 8192) wanted = "4k";
    if (wanted === "4k" && caps.maxTextureSize < 4096) wanted = "2k";
    return wanted;
  };
  profile.day = fit(profile.day);
  profile.night = fit(profile.night);
  profile.aux = fit(profile.aux);
  return profile;
}
