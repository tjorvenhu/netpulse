/**
 * GLSL for the globe. Written for three's ShaderMaterial (WebGL2), which
 * supplies position/uv attributes, the camera matrices and cameraPosition.
 *
 * Color handling: textures and token colors are used in display space (sRGB
 * values as they are) and written to the canvas unchanged. Blending then
 * behaves exactly like CSS compositing, so a token color on the globe is the
 * same color as in the DOM next to it.
 *
 * Visibility of anything that lies on the surface is decided analytically:
 * a point P of the unit sphere faces a camera at C when dot(P, C) > 1. That
 * needs no depth buffer and gives a soft fade at the limb.
 */

const FACING = /* glsl */ `
float facing(vec3 p) { return dot(p, cameraPosition) - 1.0; }
`;

const TANGENT = /* glsl */ `
void tangentFrame(vec3 p, out vec3 east, out vec3 north) {
  vec3 up = abs(p.y) > 0.9995 ? vec3(1.0, 0.0, 0.0) : vec3(0.0, 1.0, 0.0);
  east = normalize(cross(up, p));
  north = cross(p, east);
}
`;

// ---------------------------------------------------------------------------
// Earth
// ---------------------------------------------------------------------------

export const earthVertex = /* glsl */ `
varying vec2 vUv;
varying vec3 vPos;
void main() {
  vUv = uv;
  vPos = position;
  gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
}
`;

export const earthFragment = /* glsl */ `
uniform sampler2D uDay;
uniform sampler2D uNight;
uniform sampler2D uAux;
uniform vec2 uAuxTexel;
uniform float uTextured;
uniform float uDayNight;
uniform vec3 uSunDir;

uniform vec3 uOceanDeep;
uniform vec3 uOceanShallow;
uniform vec3 uLandTint;
uniform vec3 uLightColor;
uniform vec3 uAtmosphere;
uniform vec3 uPlaceholder;

uniform float uSaturation;
uniform float uLandGamma;
uniform float uLandGain;
uniform float uTintAmount;
uniform float uNightFloor;
uniform float uFlatLight;
uniform float uLights;
uniform float uSpecular;
uniform float uRelief;
uniform float uRim;

varying vec2 vUv;
varying vec3 vPos;

${TANGENT}

void main() {
  vec3 n = normalize(vPos);
  vec3 v = normalize(cameraPosition - vPos);
  float nv = max(dot(n, v), 0.0);

  float aux = texture2D(uAux, vUv).r;
  // 0 is water, land starts at 48/255 (see scripts/build-textures.mjs).
  float land = smoothstep(0.05, 0.15, aux);

  vec3 day = texture2D(uDay, vUv).rgb;
  float lum = dot(day, vec3(0.2126, 0.7152, 0.0722));

  // Land: the imagery, pulled toward gray and toward the cold palette.
  vec3 landColor = mix(vec3(lum), day, uSaturation);
  landColor = pow(landColor, vec3(uLandGamma)) * uLandGain;
  landColor = mix(landColor, uLandTint * (0.25 + 1.6 * lum), uTintAmount);
  // Shoulder: ice and desert stay lighter than forest, but never so bright
  // that they compete with the data drawn on top.
  float peak = max(max(landColor.r, landColor.g), landColor.b);
  landColor /= 1.0 + 1.1 * peak * peak;

  // Water: palette colors, modulated by the bathymetry of the imagery so
  // that shelves and trenches stay visible as a quiet texture.
  vec3 oceanColor = mix(uOceanDeep, uOceanShallow, smoothstep(0.02, 0.32, lum));
  vec3 base = mix(oceanColor, landColor, land);

#ifdef USE_RELIEF
  // Cartographic hill shading with a fixed light from the north-west. It
  // does not follow the sun, so the relief reads the same at any time.
  float eE = texture2D(uAux, vUv + vec2(uAuxTexel.x, 0.0)).r;
  float eW = texture2D(uAux, vUv - vec2(uAuxTexel.x, 0.0)).r;
  float eN = texture2D(uAux, vUv + vec2(0.0, uAuxTexel.y)).r;
  float eS = texture2D(uAux, vUv - vec2(0.0, uAuxTexel.y)).r;
  vec2 slope = vec2(eE - eW, eN - eS) * land * step(0.17, min(min(eE, eW), min(eN, eS)));
  float shade = clamp(1.0 + dot(slope, vec2(1.0, -1.0)) * uRelief, 0.55, 1.5);
  base *= shade;
#endif

  float sunDot = dot(n, uSunDir);
  float dayAmount = mix(1.0, smoothstep(-0.11, 0.24, sunDot), uDayNight);
  // The lit side falls off a little toward the terminator. With the
  // terminator switched off everything gets the same, lower light.
  float diffuse = mix(uFlatLight, mix(0.7, 1.0, smoothstep(0.0, 0.85, sunDot)), uDayNight);

  vec3 lit = base * diffuse;
  vec3 dark = base * uNightFloor * vec3(0.82, 0.92, 1.12);
  vec3 color = mix(dark, lit, dayAmount);

  float night = (1.0 - dayAmount) * uDayNight;
  float lights = texture2D(uNight, vUv).r;
  color += uLightColor * (lights * lights * 0.6 + lights * 0.4) * uLights * night;

#ifdef USE_SPECULAR
  vec3 h = normalize(uSunDir + v);
  float spec = pow(max(dot(n, h), 0.0), 110.0);
  color += mix(uAtmosphere, vec3(1.0), 0.5) * spec * uSpecular * (1.0 - land) * dayAmount * uDayNight;
#endif

  color = mix(uPlaceholder, color, uTextured);

  // Atmosphere seen against the ground: a thin veil toward the limb,
  // stronger where the limb is in daylight.
  float rim = pow(1.0 - nv, 4.0);
  float rimLight = mix(0.75, mix(0.3, 1.0, smoothstep(-0.25, 0.4, sunDot)), uDayNight);
  color += uAtmosphere * rim * uRim * rimLight;

  // Antialias the silhouette.
  float edge = clamp(nv / max(fwidth(nv) * 1.5, 1e-5), 0.0, 1.0);
  gl_FragColor = vec4(color, edge);
}
`;

// ---------------------------------------------------------------------------
// Atmosphere halo outside the limb
// ---------------------------------------------------------------------------

export const atmosphereVertex = /* glsl */ `
varying vec3 vPos;
void main() {
  vPos = position;
  gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
}
`;

export const atmosphereFragment = /* glsl */ `
uniform vec3 uAtmosphere;
uniform vec3 uSunDir;
uniform float uDayNight;
uniform float uStrength;
uniform float uScaleHeight;
uniform float uShell;
varying vec3 vPos;

void main() {
  vec3 dir = normalize(vPos - cameraPosition);
  float along = -dot(cameraPosition, dir);
  vec3 closest = cameraPosition + dir * along;
  float height = max(length(closest) - 1.0, 0.0);
  float density = exp(-height / uScaleHeight);
  // Reaches zero before the shell ends, so the shell itself is never visible.
  density *= 1.0 - smoothstep(uShell * 0.55, uShell * 0.98, height);
  float sunDot = dot(normalize(closest), uSunDir);
  float light = mix(0.7, mix(0.22, 1.0, smoothstep(-0.3, 0.35, sunDot)), uDayNight);
  gl_FragColor = vec4(uAtmosphere, density * uStrength * light);
}
`;

// ---------------------------------------------------------------------------
// Lines of constant screen width (borders, coast, graticule, cables)
// ---------------------------------------------------------------------------

export const lineVertex = /* glsl */ `
attribute vec3 iStart;
attribute vec3 iEnd;
uniform vec2 uViewport;
uniform float uWidth;
uniform float uPixelRatio;
varying float vSide;
varying float vFacing;

${FACING}

void main() {
  vec4 a = projectionMatrix * modelViewMatrix * vec4(iStart, 1.0);
  vec4 b = projectionMatrix * modelViewMatrix * vec4(iEnd, 1.0);
  vec2 sa = a.xy / a.w * uViewport * 0.5;
  vec2 sb = b.xy / b.w * uViewport * 0.5;
  vec2 dir = sb - sa;
  float len = length(dir);
  dir = len > 1e-4 ? dir / len : vec2(1.0, 0.0);
  vec2 normal = vec2(-dir.y, dir.x);
  float halfWidth = max(uWidth * uPixelRatio, 1.0) * 0.5 + 1.0;
  vec4 clip = mix(a, b, position.x);
  // No caps: consecutive segments butt against each other. Overlapping caps
  // would add up where a coastline has several segments within one pixel.
  vec2 offset = normal * position.y * halfWidth;
  clip.xy += offset / (uViewport * 0.5) * clip.w;
  vSide = position.y * halfWidth;
  vFacing = facing(mix(iStart, iEnd, position.x));
  gl_Position = clip;
}
`;

export const lineFragment = /* glsl */ `
uniform vec4 uColor;
uniform float uWidth;
uniform float uPixelRatio;
uniform float uOpacity;
uniform float uLimbFade;
varying float vSide;
varying float vFacing;

void main() {
  if (vFacing < 0.0) discard;
  float width = uWidth * uPixelRatio;
  float halfWidth = max(width, 1.0) * 0.5;
  float alpha = 1.0 - smoothstep(halfWidth - 0.5, halfWidth + 0.5, abs(vSide));
  alpha *= min(width, 1.0) * uColor.a * uOpacity * smoothstep(0.0, uLimbFade, vFacing);
  gl_FragColor = vec4(uColor.rgb, alpha);
}
`;

// ---------------------------------------------------------------------------
// Country fills
// ---------------------------------------------------------------------------

export const fillVertex = /* glsl */ `
attribute float aCountry;
uniform sampler2D uData;
uniform float uDataWidth;
varying vec4 vFill;
varying vec4 vFlags;
varying vec3 vPos;

void main() {
  float u = (aCountry + 0.5) / uDataWidth;
  vFill = texture2D(uData, vec2(u, 0.25));
  vFlags = texture2D(uData, vec2(u, 0.75));
  vPos = position;
  // Countries with nothing to draw are moved outside the clip volume.
  if (vFill.a + vFlags.r + vFlags.g <= 0.0) {
    gl_Position = vec4(2.0, 2.0, 2.0, 1.0);
  } else {
    gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
  }
}
`;

export const fillFragment = /* glsl */ `
uniform float uOpacity;
uniform float uLimbFade;
uniform vec3 uHatchColor;
uniform vec3 uHatchGround;
uniform vec3 uHighlight;
varying vec4 vFill;
varying vec4 vFlags;
varying vec3 vPos;

${FACING}

// Stripes anchored to the surface: planes perpendicular to an axis whose
// two poles lie in open ocean (North Atlantic and south of Australia).
const vec3 HATCH_AXIS = vec3(0.5015, 0.6219, 0.6018);

float stripe(float c, float period, float pixel) {
  float d = abs(fract(c / period + 0.5) - 0.5) * period;
  return 1.0 - smoothstep(0.55, 1.35, d / pixel);
}

void main() {
  vec3 n = normalize(vPos);
  float f = facing(n);
  if (f < 0.0) discard;

  vec3 color = vFill.rgb;
  float alpha = vFill.a;

  if (vFlags.r > 0.5) {
    float c = dot(n, HATCH_AXIS);
    float pixel = max(fwidth(c), 1e-7);
    // Keep the stripe distance between 7 and 14 pixels at any zoom by
    // blending between two octaves of the same pattern.
    float level = log2(pixel * 7.0);
    float base = exp2(floor(level) + 1.0);
    float blend = smoothstep(0.45, 1.0, fract(level));
    float lines = mix(stripe(c, base, pixel), stripe(c, base * 2.0, pixel), blend);
    color = mix(uHatchGround, uHatchColor, lines);
    alpha = mix(0.34, 0.62, lines);
  }

  // Hover and selection lighten the country slightly.
  color = mix(color, uHighlight, vFlags.g * 0.5 * step(0.001, alpha));
  color = alpha > 0.001 ? color : uHighlight;
  alpha = max(alpha, vFlags.g * 0.16);

  gl_FragColor = vec4(color, alpha * uOpacity * smoothstep(0.0, uLimbFade, f));
}
`;

// ---------------------------------------------------------------------------
// Flat marks on the surface (cells, anchors, facilities, targets, incidents)
// ---------------------------------------------------------------------------

export const markVertex = /* glsl */ `
attribute vec3 iPos;
attribute float iSize;
attribute vec4 iColor;
attribute vec4 iParams;
uniform float uPxWorld;
uniform float uScale;
varying vec2 vPx;
varying vec4 vColor;
varying vec4 vParams;
varying float vSize;
varying float vFacing;

${FACING}
${TANGENT}

void main() {
  float size = max(iSize * uScale, 1.6);
  float extent = size + 3.0 + iParams.z * 5.0;
  vec3 east;
  vec3 north;
  tangentFrame(iPos, east, north);
  vec3 p = iPos * 1.0012 + (east * position.x + north * position.y) * extent * uPxWorld;
  vPx = position.xy * extent;
  vColor = iColor;
  vParams = iParams;
  vSize = size;
  vFacing = facing(iPos);
  gl_Position = projectionMatrix * modelViewMatrix * vec4(p, 1.0);
}
`;

export const markFragment = /* glsl */ `
uniform vec3 uHalo;
uniform vec3 uEmphasis;
uniform float uOpacity;
uniform float uLimbFade;
varying vec2 vPx;
varying vec4 vColor;
varying vec4 vParams;
varying float vSize;
varying float vFacing;

float sdTriangle(vec2 p, float r) {
  const float k = 1.7320508;
  p.x = abs(p.x) - r;
  p.y = p.y + r / k;
  if (p.x + k * p.y > 0.0) p = vec2(p.x - k * p.y, -k * p.x - p.y) / 2.0;
  p.x -= clamp(p.x, -2.0 * r, 0.0);
  return -length(p) * sign(p.y);
}

float sdShape(vec2 p, float r, float shape) {
  if (shape < 0.5) return length(p) - r;
  if (shape < 1.5) {
    vec2 d = abs(p) - vec2(r * 0.86);
    return max(d.x, d.y);
  }
  if (shape < 2.5) return (abs(p.x) + abs(p.y)) * 0.70711 - r * 0.8;
  if (shape < 3.5) return sdTriangle(p + vec2(0.0, r * 0.12), r * 1.08);
  vec2 q = abs(p);
  return min(max(q.x - r, q.y - r * 0.26), max(q.y - r, q.x - r * 0.26));
}

void main() {
  if (vFacing < 0.0) discard;
  float d = sdShape(vPx, vSize, vParams.x);
  float aa = max(fwidth(d), 1e-4);

  float body = 1.0 - smoothstep(-aa, aa, d);
  if (vParams.y > 0.5) {
    // Outline with a faint body, so that the mark still covers the ground.
    float inner = 1.0 - smoothstep(-aa, aa, d + 1.6);
    body -= inner * 0.78;
  }
  // A dark edge separates the mark from bright ground.
  float halo = (1.0 - smoothstep(-aa, aa, d - 1.3)) * 0.6;

  float alpha = body + halo * (1.0 - body);
  vec3 color = (vColor.rgb * body + uHalo * halo * (1.0 - body)) / max(alpha, 1e-4);

  if (vParams.z > 0.0) {
    float ring = 1.0 - smoothstep(0.55 - aa, 0.55 + aa, abs(d - 4.0));
    ring *= mix(0.55, 1.0, step(1.5, vParams.z));
    color = mix(color, uEmphasis, ring);
    alpha = max(alpha, ring);
  }

  alpha *= vColor.a * uOpacity * smoothstep(0.0, uLimbFade, vFacing);
  if (alpha < 0.003) discard;
  gl_FragColor = vec4(color, alpha);
}
`;

// ---------------------------------------------------------------------------
// "Results arrived" pulse: one expanding ring that fades
// ---------------------------------------------------------------------------

export const pulseVertex = /* glsl */ `
attribute vec3 iPos;
attribute float iSize;
attribute vec4 iColor;
uniform float uPxWorld;
uniform float uScale;
uniform float uTime;
uniform float uDuration;
varying vec2 vPx;
varying vec3 vColor;
varying float vRadius;
varying float vFade;
varying float vFacing;

${FACING}
${TANGENT}

void main() {
  float t = (uTime - iColor.a) / uDuration;
  if (t < 0.0 || t >= 1.0) {
    gl_Position = vec4(2.0, 2.0, 2.0, 1.0);
    return;
  }
  float eased = 1.0 - (1.0 - t) * (1.0 - t);
  float radius = max(iSize * uScale, 1.6) + 2.0 + eased * 13.0;
  float extent = radius + 2.5;
  vec3 east;
  vec3 north;
  tangentFrame(iPos, east, north);
  vec3 p = iPos * 1.0012 + (east * position.x + north * position.y) * extent * uPxWorld;
  vPx = position.xy * extent;
  vColor = iColor.rgb;
  vRadius = radius;
  vFade = (1.0 - t) * (1.0 - t);
  vFacing = facing(iPos);
  gl_Position = projectionMatrix * modelViewMatrix * vec4(p, 1.0);
}
`;

export const pulseFragment = /* glsl */ `
uniform float uLimbFade;
varying vec2 vPx;
varying vec3 vColor;
varying float vRadius;
varying float vFade;
varying float vFacing;

void main() {
  if (vFacing < 0.0) discard;
  float d = abs(length(vPx) - vRadius);
  float aa = max(fwidth(d), 1e-4);
  float ring = 1.0 - smoothstep(0.6 - aa, 0.6 + aa, d);
  float alpha = ring * vFade * 0.85 * smoothstep(0.0, uLimbFade, vFacing);
  if (alpha < 0.003) discard;
  gl_FragColor = vec4(vColor, alpha);
}
`;

// ---------------------------------------------------------------------------
// Incident areas: spherical caps with a ring at the true radius
// ---------------------------------------------------------------------------

export const capVertex = /* glsl */ `
attribute vec3 iCenter;
attribute float iRadius;
attribute vec4 iColor;
attribute vec4 iParams;
uniform float uPxWorld;
varying float vR;
varying vec4 vColor;
varying vec4 vParams;
varying float vFacing;

${FACING}
${TANGENT}

void main() {
  // position.x is the radial coordinate (0 centre, 1 edge, 2 marks the
  // skirt that gives the ring room for antialiasing), position.y the angle.
  float r = position.x > 1.5 ? 1.0 + 4.0 * uPxWorld / iRadius : position.x;
  float angle = r * iRadius;
  vec3 east;
  vec3 north;
  tangentFrame(iCenter, east, north);
  vec3 dir = east * cos(position.y) + north * sin(position.y);
  vec3 p = iCenter * cos(angle) + dir * sin(angle);
  vR = r;
  vColor = iColor;
  vParams = iParams;
  vFacing = facing(p);
  gl_Position = projectionMatrix * modelViewMatrix * vec4(p * 1.0008, 1.0);
}
`;

export const capFragment = /* glsl */ `
uniform float uTime;
uniform float uMotion;
uniform float uPeriod;
uniform float uPixelRatio;
uniform float uOpacity;
uniform float uLimbFade;
varying float vR;
varying vec4 vColor;
varying vec4 vParams;
varying float vFacing;

void main() {
  if (vFacing < 0.0) discard;
  float pixel = max(fwidth(vR), 1e-6);
  float confirmed = vParams.x;
  float emphasis = vParams.y;

  float halfWidth = (0.65 + 0.2 * confirmed + 0.45 * emphasis) * uPixelRatio;
  float edge = abs(1.0 - vR) / pixel;
  float ring = 1.0 - smoothstep(halfWidth - 0.5, halfWidth + 0.5, edge);
  // Suspected incidents get a broken ring: the area is not confirmed.
  float inside = step(vR, 1.0);
  float area = inside * mix(0.045, 0.085, confirmed) * (1.0 + emphasis * 0.6);

  // One slow echo from the centre to the edge, for confirmed incidents only.
  float t = fract(uTime / uPeriod + vParams.z);
  float echo = 1.0 - smoothstep(0.5, 1.6, abs(vR - t) / pixel);
  echo *= inside * confirmed * uMotion * (1.0 - t) * (1.0 - t) * 0.5;

  float alpha = max(ring * mix(0.7, 0.95, confirmed), area + echo);
  alpha *= vColor.a * uOpacity * smoothstep(0.0, uLimbFade, vFacing);
  if (alpha < 0.003) discard;
  gl_FragColor = vec4(vColor.rgb, alpha);
}
`;

// ---------------------------------------------------------------------------
// Great-circle arcs for links
// ---------------------------------------------------------------------------

export const arcVertex = /* glsl */ `
attribute vec3 iFrom;
attribute vec3 iTo;
attribute vec4 iColor;
attribute vec4 iParams;
uniform vec2 uViewport;
uniform float uPixelRatio;
uniform float uWidth;
uniform float uSegments;
varying float vSide;
varying float vHalf;
varying float vT;
varying float vArc;
varying float vFront;
varying vec4 vColor;
varying vec4 vParams;

vec3 arcPoint(float t) {
  float omega = iParams.x;
  vec3 p = (sin((1.0 - t) * omega) * iFrom + sin(t * omega) * iTo) / sin(omega);
  // Ends at the height of the marks (markVertex), so they meet in every view angle.
  return normalize(p) * (1.0012 + iParams.y * sin(3.14159265 * t));
}

void main() {
  float t = position.x;
  float dt = 0.5 / uSegments;
  vec3 world = arcPoint(t);
  // Cosine of the angle to the point below the camera, minus that of the
  // horizon: positive on the near side of the globe.
  float camDistance = length(cameraPosition);
  // Scaled so that 0 is the horizon and 1 the point below the camera.
  vFront = (dot(normalize(world), cameraPosition) - 1.0) / (camDistance - 1.0);
  vec4 c = projectionMatrix * modelViewMatrix * vec4(world, 1.0);
  vec4 a = projectionMatrix * modelViewMatrix * vec4(arcPoint(max(t - dt, 0.0)), 1.0);
  vec4 b = projectionMatrix * modelViewMatrix * vec4(arcPoint(min(t + dt, 1.0)), 1.0);
  vec2 dir = b.xy / b.w * uViewport - a.xy / a.w * uViewport;
  float len = length(dir);
  dir = len > 1e-4 ? dir / len : vec2(1.0, 0.0);
  float halfWidth = (uWidth + iParams.w * 0.9) * uPixelRatio * 0.5 + 1.0;
  c.xy += vec2(-dir.y, dir.x) * position.y * halfWidth / (uViewport * 0.5) * c.w;
  vSide = position.y * halfWidth;
  vHalf = halfWidth - 1.0;
  vT = t;
  vArc = t * iParams.x;
  vColor = iColor;
  vParams = iParams;
  gl_Position = c;
}
`;

export const arcFragment = /* glsl */ `
uniform float uTime;
uniform float uMotion;
uniform float uPxWorld;
uniform float uOpacity;
varying float vSide;
varying float vHalf;
varying float vT;
varying float vArc;
varying float vFront;
varying vec4 vColor;
varying vec4 vParams;

void main() {
  float alpha = 1.0 - smoothstep(vHalf - 0.5, vHalf + 0.5, abs(vSide));
  // An arc fades out toward the horizon instead of looping around the
  // outside of the globe.
  alpha *= smoothstep(0.0, 0.3, vFront);
  // Length along the ground in CSS pixels at the centre of the view. The
  // pattern travels from the measuring side to the target.
  float px = vArc / uPxWorld - uTime * 9.0 * uMotion;
  if (vParams.z > 0.5) {
    // Estimates: a real gap between dashes.
    float phase = fract(px / 9.0);
    alpha *= smoothstep(0.0, 0.08, phase) * (1.0 - smoothstep(0.42, 0.5, phase));
  } else {
    // Measured links: a continuous line with a brighter stretch moving along it.
    float phase = fract(px / 34.0);
    float bright = smoothstep(0.0, 0.12, phase) * (1.0 - smoothstep(0.38, 0.5, phase));
    alpha *= mix(0.36, 1.0, bright);
  }
  alpha *= smoothstep(0.0, 0.03, vT) * (1.0 - smoothstep(0.97, 1.0, vT));
  alpha *= vColor.a * uOpacity * (1.0 + vParams.w * 0.35);
  if (alpha < 0.003) discard;
  gl_FragColor = vec4(vColor.rgb, min(alpha, 1.0));
}
`;
