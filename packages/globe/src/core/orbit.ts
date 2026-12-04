import type { GlobeViewState } from "../types";
import { angularDistance, clamp, greatCircleInterpolate, wrapLon, type LatLon } from "./geo";

export interface OrbitLimits {
  minAltitude: number;
  maxAltitude: number;
  /** The camera centre never goes closer to a pole than this, so north stays up and the poles stay reachable. */
  maxLat: number;
}

export const DEFAULT_LIMITS: OrbitLimits = { minAltitude: 0.3, maxAltitude: 4.2, maxLat: 84 };

/** Degrees per second of the idle rotation: one turn in six minutes. */
export const AUTO_ROTATE_DEG_PER_SEC = 1;
/** Idle rotation resumes this long after the last interaction. */
export const AUTO_ROTATE_RESUME_MS = 5000;

const easeInOutCubic = (t: number): number => (t < 0.5 ? 4 * t * t * t : 1 - (-2 * t + 2) ** 3 / 2);

interface Flight {
  from: GlobeViewState;
  to: GlobeViewState;
  startMs: number;
  durationMs: number;
  /** Extra altitude at the middle of a long flight, so that the route stays readable. */
  lift: number;
}

/**
 * Camera state of the globe: where it looks and from how high, with inertia
 * after a drag, eased zoom, eased flights and the idle rotation. No DOM and
 * no rendering in here; `update` advances the state by a time step and says
 * whether anything moved, which is what drives rendering on demand.
 */
export class OrbitState {
  lat: number;
  lon: number;
  altitude: number;
  limits: OrbitLimits;
  reducedMotion = false;
  autoRotate = false;

  private targetAltitude: number;
  private velocityLat = 0;
  private velocityLon = 0;
  private dragging = false;
  private flight: Flight | null = null;
  private lastInteractionMs = -Infinity;
  private autoRotateRamp = 0;
  private readonly scratch: LatLon = { lat: 0, lon: 0 };

  constructor(initial: GlobeViewState, limits: OrbitLimits = DEFAULT_LIMITS) {
    this.limits = limits;
    this.lat = clamp(initial.lat, -limits.maxLat, limits.maxLat);
    this.lon = wrapLon(initial.lon);
    this.altitude = clamp(initial.altitude, limits.minAltitude, limits.maxAltitude);
    this.targetAltitude = this.altitude;
  }

  get view(): GlobeViewState {
    return { lat: this.lat, lon: this.lon, altitude: this.altitude };
  }

  get isFlying(): boolean {
    return this.flight !== null;
  }

  /** Registers user input. Stops a flight and pauses the idle rotation. */
  interact(nowMs: number): void {
    this.lastInteractionMs = nowMs;
    this.autoRotateRamp = 0;
    this.flight = null;
  }

  beginDrag(nowMs: number): void {
    this.interact(nowMs);
    this.dragging = true;
    this.velocityLat = 0;
    this.velocityLon = 0;
  }

  /** Moves the centre by a drag step and remembers the speed for the inertia. */
  drag(deltaLon: number, deltaLat: number, dtSec: number, nowMs: number): void {
    this.lastInteractionMs = nowMs;
    this.lon = wrapLon(this.lon + deltaLon);
    this.lat = clamp(this.lat + deltaLat, -this.limits.maxLat, this.limits.maxLat);
    if (dtSec > 0) {
      const blend = 0.35;
      this.velocityLon += (deltaLon / dtSec - this.velocityLon) * blend;
      this.velocityLat += (deltaLat / dtSec - this.velocityLat) * blend;
    }
  }

  endDrag(nowMs: number, idleMs: number): void {
    this.dragging = false;
    this.lastInteractionMs = nowMs;
    // A pointer that rested before release means "stop here", not "throw".
    if (this.reducedMotion || idleMs > 90) {
      this.velocityLat = 0;
      this.velocityLon = 0;
    }
  }

  /** Rotates by a fixed step (keyboard). */
  nudge(deltaLon: number, deltaLat: number, nowMs: number): void {
    this.interact(nowMs);
    this.velocityLat = 0;
    this.velocityLon = 0;
    this.lon = wrapLon(this.lon + deltaLon);
    this.lat = clamp(this.lat + deltaLat, -this.limits.maxLat, this.limits.maxLat);
  }

  /** Multiplies the altitude. Factors below 1 zoom in. */
  zoomBy(factor: number, nowMs: number): void {
    this.interact(nowMs);
    this.targetAltitude = clamp(this.targetAltitude * factor, this.limits.minAltitude, this.limits.maxAltitude);
    if (this.reducedMotion) this.altitude = this.targetAltitude;
  }

  flyTo(target: Partial<GlobeViewState> & LatLon, nowMs: number, durationMs?: number): void {
    const to: GlobeViewState = {
      lat: clamp(target.lat, -this.limits.maxLat, this.limits.maxLat),
      lon: wrapLon(target.lon),
      altitude: clamp(target.altitude ?? this.targetAltitude, this.limits.minAltitude, this.limits.maxAltitude),
    };
    this.velocityLat = 0;
    this.velocityLon = 0;
    this.lastInteractionMs = nowMs;
    this.targetAltitude = to.altitude;
    if (this.reducedMotion || durationMs === 0) {
      this.flight = null;
      this.lat = to.lat;
      this.lon = to.lon;
      this.altitude = to.altitude;
      return;
    }
    const angle = angularDistance(this.lat, this.lon, to.lat, to.lon);
    const zoomChange = Math.abs(Math.log(to.altitude / this.altitude));
    const duration = durationMs ?? clamp(520 + 900 * (angle / Math.PI) + 260 * zoomChange, 520, 1800);
    const cruise = Math.max(this.altitude, to.altitude);
    const lift = Math.max(0, Math.min(this.limits.maxAltitude, 0.9 * angle) - cruise) * 0.6;
    this.flight = { from: this.view, to, startMs: nowMs, durationMs: duration, lift };
  }

  /**
   * Advances the state. Returns true when the view changed or is about to
   * change, i.e. when another frame is needed.
   */
  update(dtSec: number, nowMs: number): boolean {
    let moving = false;
    const dt = Math.min(dtSec, 0.1);

    if (this.flight) {
      const flight = this.flight;
      const raw = clamp((nowMs - flight.startMs) / flight.durationMs, 0, 1);
      const t = easeInOutCubic(raw);
      greatCircleInterpolate(flight.from, flight.to, t, this.scratch);
      this.lat = clamp(this.scratch.lat, -this.limits.maxLat, this.limits.maxLat);
      this.lon = this.scratch.lon;
      const base = Math.exp(Math.log(flight.from.altitude) + (Math.log(flight.to.altitude) - Math.log(flight.from.altitude)) * t);
      this.altitude = base + flight.lift * Math.sin(Math.PI * t);
      if (raw >= 1) {
        this.flight = null;
        this.lastInteractionMs = nowMs;
      }
      return true;
    }

    if (!this.dragging && (Math.abs(this.velocityLon) > 0.02 || Math.abs(this.velocityLat) > 0.02)) {
      this.lon = wrapLon(this.lon + this.velocityLon * dt);
      const nextLat = this.lat + this.velocityLat * dt;
      this.lat = clamp(nextLat, -this.limits.maxLat, this.limits.maxLat);
      if (nextLat !== this.lat) this.velocityLat = 0;
      const decay = Math.exp(-dt * 4.2);
      this.velocityLon *= decay;
      this.velocityLat *= decay;
      // Slower than a twentieth of a degree per second is no longer visible.
      if (Math.abs(this.velocityLon) < 0.05 && Math.abs(this.velocityLat) < 0.05) {
        this.velocityLon = 0;
        this.velocityLat = 0;
      }
      this.lastInteractionMs = nowMs;
      moving = true;
    }

    if (this.altitude !== this.targetAltitude) {
      const k = 1 - Math.exp(-dt * 14);
      const next = Math.exp(Math.log(this.altitude) + (Math.log(this.targetAltitude) - Math.log(this.altitude)) * k);
      this.altitude = Math.abs(next - this.targetAltitude) < this.targetAltitude * 0.0015 ? this.targetAltitude : next;
      moving = true;
    }

    if (this.wantsAutoRotate(nowMs)) {
      this.autoRotateRamp = Math.min(1, this.autoRotateRamp + dt / 1.6);
      this.lon = wrapLon(this.lon + AUTO_ROTATE_DEG_PER_SEC * this.autoRotateRamp * dt);
      moving = true;
    }
    return moving || this.dragging;
  }

  /** True when the idle rotation is running or due to resume. */
  wantsAutoRotate(nowMs: number): boolean {
    return this.autoRotate && !this.reducedMotion && !this.dragging && nowMs - this.lastInteractionMs >= AUTO_ROTATE_RESUME_MS;
  }

  /** Milliseconds until the idle rotation resumes, or null when it will not. */
  autoRotateResumeIn(nowMs: number): number | null {
    if (!this.autoRotate || this.reducedMotion || this.dragging) return null;
    return Math.max(0, AUTO_ROTATE_RESUME_MS - (nowMs - this.lastInteractionMs));
  }
}
