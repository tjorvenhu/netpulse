import { describe, expect, it } from "vitest";
import { CountryIndex, linesToSegments, triangulateCountry, unwrapRing } from "../src/core/countries";
import { loadWorldAsset } from "./helpers";

const CITIES: [name: string, lat: number, lon: number, code: string][] = [
  ["Paris", 48.8566, 2.3522, "FR"],
  ["Berlin", 52.52, 13.405, "DE"],
  ["Madrid", 40.4168, -3.7038, "ES"],
  ["New York", 40.75, -73.9, "US"],
  ["Anchorage", 61.2181, -149.9003, "US"],
  ["Mexico City", 19.4326, -99.1332, "MX"],
  ["Sao Paulo", -23.5505, -46.6333, "BR"],
  ["Nairobi", -1.2921, 36.8219, "KE"],
  ["Johannesburg", -26.2041, 28.0473, "ZA"],
  ["Moscow", 55.7558, 37.6173, "RU"],
  ["Delhi", 28.6139, 77.209, "IN"],
  ["Tokyo", 35.6762, 139.6503, "JP"],
  ["Sydney", -33.8688, 151.2093, "AU"],
  ["Ulaanbaatar", 47.8864, 106.9057, "MN"],
];

describe.each(["110m", "50m"] as const)("point in polygon, %s", (detail) => {
  const world = loadWorldAsset(detail);
  const index = new CountryIndex(world);
  const codeAt = (lat: number, lon: number): string | null => {
    const found = index.locate(lat, lon);
    return found < 0 ? null : world.countries[found]!.code;
  };

  it.each(CITIES)("finds %s", (_name, lat, lon, code) => {
    expect(codeAt(lat, lon)).toBe(code);
  });

  it("returns nothing over open water", () => {
    expect(index.locate(30, -40)).toBe(-1); // North Atlantic
    expect(index.locate(0, -150)).toBe(-1); // Pacific
    expect(index.locate(-40, 80)).toBe(-1); // Indian Ocean
    expect(index.locate(75, 0)).toBe(-1); // Greenland Sea
  });

  it("handles land on both sides of the antimeridian", () => {
    // Chukotka continues east of 180 degrees.
    expect(codeAt(66.5, 175)).toBe("RU");
    expect(codeAt(66.5, -175)).toBe("RU");
    // A stitched ring must not turn into a band around the globe (this once
    // placed "Fiji" along the whole 16th parallel south).
    expect(index.locate(-16.5, -150.5)).toBe(-1);
    expect(index.locate(-16.5, 100.5)).toBe(-1);
    expect(index.locate(66.5, -160)).not.toBe(index.locate(66.5, 175));
  });

  it("closes Antarctica over the pole", () => {
    expect(codeAt(-85, 0)).toBe("AQ");
    expect(codeAt(-85, 179)).toBe("AQ");
    expect(codeAt(-89.5, -120)).toBe("AQ");
    expect(index.locate(-60, 0)).toBe(-1);
  });

  it("accepts longitudes outside -180 to 180", () => {
    expect(codeAt(48.8566, 362.3522)).toBe("FR");
    expect(codeAt(35.6762, 139.6503 - 360)).toBe("JP");
  });
});

describe("detailed geometry", () => {
  const world = loadWorldAsset("50m");
  const index = new CountryIndex(world);
  const codeAt = (lat: number, lon: number): string | null => {
    const found = index.locate(lat, lon);
    return found < 0 ? null : world.countries[found]!.code;
  };

  it("respects enclaves and small states", () => {
    expect(codeAt(-29.6, 28.2)).toBe("LS"); // Lesotho inside South Africa
    expect(codeAt(49.75, 6.1)).toBe("LU");
    expect(codeAt(1.3521, 103.8198)).toBe("SG");
  });

  it("finds Fiji on both sides of the antimeridian", () => {
    expect(codeAt(-17.8, 178.0)).toBe("FJ"); // Viti Levu
    expect(codeAt(-16.6, 179.3)).toBe("FJ"); // Vanua Levu
  });

  it("has an ISO code for almost every country", () => {
    const coded = world.countries.filter((country) => country.code !== null).length;
    expect(coded).toBeGreaterThanOrEqual(237);
    expect(world.byCode.get("XK")).toBeGreaterThanOrEqual(0);
  });
});

describe("unwrapRing", () => {
  it("makes a ring across the antimeridian continuous", () => {
    const ring = unwrapRing([
      [179, 10],
      [-179, 10],
      [-179, 12],
      [179, 12],
      [179, 10],
    ]);
    const lons = [...ring].filter((_, i) => i % 2 === 0);
    expect(Math.max(...lons) - Math.min(...lons)).toBeCloseTo(2);
    expect(ring.length).toBe(10);
  });

  it("closes a ring around the south pole through the pole", () => {
    const ring = unwrapRing([
      [-180, -70],
      [-90, -72],
      [0, -70],
      [90, -72],
      [180, -70],
      [-180, -70],
    ]);
    const lats = [...ring].filter((_, i) => i % 2 === 1);
    expect(Math.min(...lats)).toBe(-90);
    expect(ring[0]).toBe(ring[ring.length - 2]);
    expect(ring[1]).toBe(ring[ring.length - 1]);
  });

  it("leaves ordinary rings alone", () => {
    const source = [
      [0, 0],
      [10, 0],
      [10, 10],
      [0, 0],
    ];
    expect([...unwrapRing(source)]).toEqual(source.flat());
  });
});

describe("geometry for drawing", () => {
  const world = loadWorldAsset("110m");

  it("keeps border segments short and on the unit sphere", () => {
    const segments = linesToSegments(world.borders);
    expect(segments.length).toBeGreaterThan(0);
    expect(segments.length % 6).toBe(0);
    for (let i = 0; i < segments.length; i += 6) {
      const length = Math.hypot(segments[i]!, segments[i + 1]!, segments[i + 2]!);
      expect(length).toBeCloseTo(1, 5);
      const chord = Math.hypot(segments[i + 3]! - segments[i]!, segments[i + 4]! - segments[i + 1]!, segments[i + 5]! - segments[i + 2]!);
      // No segment may cut across the globe (antimeridian seams are skipped).
      expect(chord).toBeLessThan(0.05);
    }
  });

  it("triangulates countries into small triangles that cover their area", () => {
    const france = world.countries[world.byCode.get("FR")!]!;
    const out: number[] = [];
    triangulateCountry(france, 3, out);
    expect(out.length % 6).toBe(0);
    let area = 0;
    for (let i = 0; i < out.length; i += 6) {
      const [ax, ay, bx, by, cx, cy] = out.slice(i, i + 6) as [number, number, number, number, number, number];
      area += Math.abs((bx - ax) * (cy - ay) - (cx - ax) * (by - ay)) / 2;
      for (const [x0, y0, x1, y1] of [
        [ax, ay, bx, by],
        [bx, by, cx, cy],
        [cx, cy, ax, ay],
      ] as const) {
        expect(Math.hypot(y1 - y0, (x1 - x0) * Math.cos(((y0 + y1) / 2) * (Math.PI / 180)))).toBeLessThanOrEqual(3.0001);
      }
    }
    let expected = 0;
    for (const rings of france.polygons) {
      rings.forEach((ring, r) => {
        let sum = 0;
        for (let i = 0; i + 3 < ring.length; i += 2) sum += ring[i]! * ring[i + 3]! - ring[i + 2]! * ring[i + 1]!;
        expected += (r === 0 ? 1 : -1) * Math.abs(sum / 2);
      });
    }
    expect(area).toBeCloseTo(expected, 4);
  });

  it("triangulates Russia without a band across the globe", () => {
    const russia = world.countries[world.byCode.get("RU")!]!;
    const out: number[] = [];
    triangulateCountry(russia, 4, out);
    // No triangle may span the map: Chukotka continues past 180 degrees
    // (stored as up to 190 E) instead of jumping to the other side.
    let widest = 0;
    let max = -Infinity;
    for (let i = 0; i < out.length; i += 6) {
      const lons = [out[i]!, out[i + 2]!, out[i + 4]!];
      widest = Math.max(widest, Math.max(...lons) - Math.min(...lons));
      max = Math.max(max, ...lons);
    }
    expect(widest).toBeLessThan(30);
    expect(max).toBeGreaterThan(180);
    expect(max).toBeLessThan(195);
    for (const rings of russia.polygons) {
      let min = Infinity;
      let top = -Infinity;
      for (let i = 0; i < rings[0]!.length; i += 2) {
        min = Math.min(min, rings[0]![i]!);
        top = Math.max(top, rings[0]![i]!);
      }
      expect(top - min).toBeLessThan(180);
    }
  });
});
