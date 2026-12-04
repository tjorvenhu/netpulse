import { DEG, RAD, wrapLon, type LatLon } from "./geo";

/**
 * Sub-solar point (where the sun is in the zenith) for a moment in time.
 *
 * Low-precision solar coordinates from the Astronomical Almanac: mean
 * longitude and anomaly, ecliptic longitude, obliquity, then declination and
 * the equation of time. Good to about 0.01 degrees between 1950 and 2050,
 * far below what a terminator on a globe can show.
 */
export function subsolarPoint(time: Date | number, out: LatLon = { lat: 0, lon: 0 }): LatLon {
  const ms = typeof time === "number" ? time : time.getTime();
  const julianDay = ms / 86_400_000 + 2_440_587.5;
  const n = julianDay - 2_451_545.0;

  const meanLongitude = normalizeDegrees(280.46 + 0.985_647_4 * n);
  const meanAnomaly = normalizeDegrees(357.528 + 0.985_600_3 * n) * DEG;
  const eclipticLongitude = (meanLongitude + 1.915 * Math.sin(meanAnomaly) + 0.02 * Math.sin(2 * meanAnomaly)) * DEG;
  const obliquity = (23.439 - 0.000_000_4 * n) * DEG;

  const declination = Math.asin(Math.sin(obliquity) * Math.sin(eclipticLongitude));
  const rightAscension = Math.atan2(Math.cos(obliquity) * Math.sin(eclipticLongitude), Math.cos(eclipticLongitude)) * RAD;

  // Equation of time in degrees: apparent minus mean solar time.
  const equationOfTime = wrapLon(meanLongitude - rightAscension);
  const utcHours = (((ms % 86_400_000) + 86_400_000) % 86_400_000) / 3_600_000;

  out.lat = declination * RAD;
  out.lon = wrapLon(-15 * (utcHours - 12) - equationOfTime);
  return out;
}

/** Equation of time in minutes (apparent minus mean solar time). */
export function equationOfTimeMinutes(time: Date | number): number {
  const ms = typeof time === "number" ? time : time.getTime();
  const noon = Math.floor(ms / 86_400_000) * 86_400_000 + 43_200_000;
  return -subsolarPoint(noon).lon * 4;
}

function normalizeDegrees(value: number): number {
  return ((value % 360) + 360) % 360;
}
