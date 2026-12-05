import type { AdminNodeDetail, GeoCity, NodeAction } from '@netpulse/api-client';

// Relative, so that vitest resolves it without the path alias of Next.
import { numberOrNull } from '../../../../components/ops/form';

/** The state of the location form: a place from the gazetteer, or coordinates by hand. */
export interface LocationValue {
  country: string | null;
  /** GeoNames id of the chosen place, as the key of the Combobox. */
  cityId: string | null;
  manual: boolean;
  city: string;
  latitude: string;
  longitude: string;
}

export function initialLocation(node: AdminNodeDetail): LocationValue {
  return {
    country: node.country,
    cityId: null,
    manual: false,
    city: node.city,
    latitude: node.latitude === null ? '' : String(node.latitude),
    longitude: node.longitude === null ? '' : String(node.longitude),
  };
}

/** "Munich, Bavaria": the region is left out where GeoNames has none or it repeats the name. */
export function cityLabel(city: GeoCity): string {
  return city.admin1 !== '' && city.admin1 !== city.name ? `${city.name}, ${city.admin1}` : city.name;
}

export interface LocationMessages {
  countryRequired: string;
  cityRequired: string;
  invalidNumber: string;
}

export type LocationCheck =
  | { ok: true; action: NodeAction }
  | { ok: false; errors: Record<string, string> };

/**
 * The body of set_location. A place from the list goes as city_id, so country, name and
 * coordinates come from the server. Otherwise the coordinates typed by hand.
 */
export function locationAction(value: LocationValue, messages: LocationMessages): LocationCheck {
  const errors: Record<string, string> = {};
  if (!value.country) errors.country = messages.countryRequired;
  if (!value.manual) {
    if (!value.cityId) errors.city_id = messages.cityRequired;
    if (!value.country || !value.cityId) return { ok: false, errors };
    return { ok: true, action: { action: 'set_location', city_id: Number(value.cityId) } };
  }
  const latitude = numberOrNull(value.latitude);
  const longitude = numberOrNull(value.longitude);
  if (latitude === null) errors.latitude = messages.invalidNumber;
  if (longitude === null) errors.longitude = messages.invalidNumber;
  if (!value.country || latitude === null || longitude === null) return { ok: false, errors };
  return {
    ok: true,
    action: { action: 'set_location', country: value.country, city: value.city.trim(), latitude, longitude },
  };
}
