import { describe, expect, it } from "vitest";
import {
  angularDistance,
  destinationPoint,
  formatLatLon,
  greatCircleInterpolate,
  haversineKm,
  isFacingCamera,
  latLonToVec3,
  lonDelta,
  vec3ToLatLon,
  wrapLon,
} from "../src/core/geo";
import { subsolarPoint, equationOfTimeMinutes } from "../src/core/sun";

describe("coordinates", () => {
  it("follows the documented axis convention", () => {
    const v = [0, 0, 0];
    latLonToVec3(0, 0, v);
    expect(v[0]).toBeCloseTo(1);
    expect(v[1]).toBeCloseTo(0);
    expect(v[2]).toBeCloseTo(0);
    latLonToVec3(90, 0, v);
    expect(v[1]).toBeCloseTo(1);
    // East longitude is toward negative z, so that the globe is not mirrored.
    latLonToVec3(0, 90, v);
    expect(v[2]).toBeCloseTo(-1);
  });

  it("round-trips latitude and longitude through the unit vector", () => {
    const v = [0, 0, 0];
    for (const [lat, lon] of [
      [52.52, 13.4],
      [-33.87, 151.21],
      [0, -179.5],
      [78.2, 15.6],
      [-54.8, -68.3],
    ] as const) {
      latLonToVec3(lat, lon, v);
      const back = vec3ToLatLon(v[0]!, v[1]!, v[2]!);
      expect(back.lat).toBeCloseTo(lat, 9);
      expect(back.lon).toBeCloseTo(lon, 9);
    }
  });

  it("wraps longitudes into -180 to 180", () => {
    expect(wrapLon(190)).toBeCloseTo(-170);
    expect(wrapLon(-190)).toBeCloseTo(170);
    expect(wrapLon(540)).toBeCloseTo(-180);
    expect(lonDelta(170, -170)).toBeCloseTo(20);
    expect(lonDelta(-170, 170)).toBeCloseTo(-20);
  });
});

describe("great circles", () => {
  it("measures known distances", () => {
    // Published great-circle distances, rounded.
    expect(haversineKm(51.4775, -0.4614, 40.6413, -73.7781)).toBeGreaterThan(5530); // LHR to JFK, about 5540 km
    expect(haversineKm(51.4775, -0.4614, 40.6413, -73.7781)).toBeLessThan(5560);
    expect(haversineKm(0, 0, 0, 180)).toBeCloseTo(Math.PI * 6371.0088, 3);
    expect(angularDistance(90, 0, -90, 0)).toBeCloseTo(Math.PI);
    expect(angularDistance(12, 34, 12, 34)).toBe(0);
  });

  it("interpolates along the great circle, not along the parallel", () => {
    const mid = greatCircleInterpolate({ lat: 40, lon: -100 }, { lat: 40, lon: 100 }, 0.5);
    // The short way from 100 W to 100 E at 40 N leads over the Pacific, bulging north.
    expect(Math.abs(mid.lon)).toBeCloseTo(180, 6);
    expect(mid.lat).toBeGreaterThan(70);
    const start = greatCircleInterpolate({ lat: 10, lon: 20 }, { lat: -30, lon: 60 }, 0);
    expect(start.lat).toBeCloseTo(10);
    expect(start.lon).toBeCloseTo(20);
  });

  it("finds the destination for a bearing and a distance", () => {
    const north = destinationPoint(0, 0, 0, Math.PI / 2);
    expect(north.lat).toBeCloseTo(90);
    const east = destinationPoint(0, 0, 90, Math.PI / 4);
    expect(east.lat).toBeCloseTo(0);
    expect(east.lon).toBeCloseTo(45);
  });
});

describe("far side", () => {
  it("knows which surface points a camera can see", () => {
    // Camera 2.4 radii above 0 N 0 E.
    const cam = [3.4, 0, 0] as const;
    const p = [0, 0, 0];
    const visible = (lat: number, lon: number): boolean => {
      latLonToVec3(lat, lon, p);
      return isFacingCamera(p[0]!, p[1]!, p[2]!, cam[0], cam[1], cam[2]);
    };
    expect(visible(0, 0)).toBe(true);
    expect(visible(40, 40)).toBe(true);
    // The horizon is at acos(1 / 3.4), about 72.9 degrees from the centre.
    expect(visible(0, 72)).toBe(true);
    expect(visible(0, 74)).toBe(false);
    expect(visible(0, 180)).toBe(false);
    expect(visible(-80, 30)).toBe(false);
  });
});

describe("formatting", () => {
  it("prints coordinates with hemispheres", () => {
    const h = { n: "N", s: "S", e: "E", w: "W" };
    expect(formatLatLon(28, 12, h)).toContain("N");
    expect(formatLatLon(-33.87, -151.2, h)).toContain("S");
    expect(formatLatLon(-33.87, -151.2, h)).toContain("W");
  });
});

describe("sub-solar point", () => {
  const at = (iso: string) => subsolarPoint(Date.parse(iso));

  it("is on the equator at the equinoxes", () => {
    // Published instants (USNO): March equinox 2026-03-20 14:46 UTC, September equinox 2026-09-23 00:05 UTC.
    expect(Math.abs(at("2026-03-20T14:46:00Z").lat)).toBeLessThan(0.03);
    expect(Math.abs(at("2026-09-23T00:05:00Z").lat)).toBeLessThan(0.03);
  });

  it("reaches the tropics at the solstices", () => {
    // June solstice 2026-06-21 08:24 UTC, December solstice 2025-12-21 15:03 UTC; obliquity 23.44 degrees.
    expect(at("2026-06-21T08:24:00Z").lat).toBeCloseTo(23.44, 1);
    expect(at("2025-12-21T15:03:00Z").lat).toBeCloseTo(-23.44, 1);
  });

  it("is over Greenwich at noon UTC when the equation of time is zero", () => {
    // The equation of time crosses zero around April 15 and September 1.
    expect(Math.abs(at("2026-04-15T12:00:00Z").lon)).toBeLessThan(0.3);
    expect(Math.abs(at("2026-09-01T12:00:00Z").lon)).toBeLessThan(0.3);
  });

  it("moves 15 degrees west per hour", () => {
    const noon = at("2026-04-15T12:00:00Z").lon;
    expect(lonDelta(noon, at("2026-04-15T18:00:00Z").lon)).toBeCloseTo(-90, 0);
    expect(Math.abs(at("2026-04-15T00:00:00Z").lon)).toBeGreaterThan(179);
  });

  it("matches the published extremes of the equation of time", () => {
    // About +16.4 minutes in early November and -14.2 minutes in mid February.
    expect(equationOfTimeMinutes(Date.parse("2026-11-03T12:00:00Z"))).toBeCloseTo(16.4, 0);
    expect(equationOfTimeMinutes(Date.parse("2026-02-11T12:00:00Z"))).toBeCloseTo(-14.2, 0);
    // With the sun 16.4 minutes ahead, it has already passed Greenwich at noon UTC.
    expect(at("2026-11-03T12:00:00Z").lon).toBeCloseTo(-4.1, 0);
  });
});
