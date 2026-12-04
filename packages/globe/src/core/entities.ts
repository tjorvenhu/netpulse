import type { EntityRef, GlobeCable, GlobeData, GlobeEntity } from "../types";
import type { World } from "./countries";
import { greatCircleInterpolate } from "./geo";
import { bgpId, entityKey, linkId, type Scene } from "./scene";

/** Id used for a Natural Earth feature without an ISO code. */
export function countryId(code: string | null, name: string): string {
  return code ?? `ne:${name}`;
}

export function countryIndexOf(world: World | null, id: string): number {
  if (!world) return -1;
  const byCode = world.byCode.get(id);
  if (byCode !== undefined) return byCode;
  if (id.startsWith("ne:")) {
    const name = id.slice(3);
    return world.countries.findIndex((country) => country.code === null && country.name === name);
  }
  return -1;
}

/**
 * Turns a reference into the entity with its data. Looks in the scene first
 * (what is drawn right now) and falls back to the raw data, so that a cell
 * that is currently merged into a cluster, or an entity whose layer is
 * switched off, can still be selected from outside.
 */
export function resolveEntity(
  ref: EntityRef | null | undefined,
  scene: Scene | null,
  data: Partial<GlobeData> | undefined,
  world: World | null,
  cables?: readonly GlobeCable[],
): GlobeEntity | null {
  if (!ref) return null;
  const drawn = scene?.entities.get(entityKey(ref));
  if (drawn) return drawn;
  switch (ref.type) {
    case "cell": {
      const cell = data?.cells?.find((item) => item.id === ref.id);
      return cell ? { type: "cell", id: cell.id, lat: cell.lat, lon: cell.lon, cell } : null;
    }
    case "point": {
      const point = data?.anchors?.find((item) => item.id === ref.id) ?? data?.facilities?.find((item) => item.id === ref.id);
      return point ? { type: "point", id: point.id, lat: point.lat, lon: point.lon, point } : null;
    }
    case "incident": {
      const incident = data?.incidents?.find((item) => item.id === ref.id || item.public_id === ref.id);
      return incident ? { type: "incident", id: incident.id, lat: incident.lat, lon: incident.lon, incident } : null;
    }
    case "link": {
      const links = data?.links ?? [];
      const index = links.findIndex((item, i) => linkId(item, i) === ref.id);
      const link = links[index];
      if (!link) return null;
      const middle = greatCircleInterpolate(link.from, link.to, 0.5);
      return { type: "link", id: ref.id, lat: middle.lat, lon: middle.lon, link };
    }
    case "bgp": {
      const event = data?.bgp?.find((item) => bgpId(item) === ref.id);
      return event && event.lat !== null && event.lon !== null ? { type: "bgp", id: ref.id, lat: event.lat, lon: event.lon, event } : null;
    }
    case "cable": {
      const cable = cables?.find((item) => item.id === ref.id);
      const middle = cable?.path[Math.floor(cable.path.length / 2)];
      return cable && middle ? { type: "cable", id: cable.id, lat: middle[1], lon: middle[0], cable } : null;
    }
    case "country": {
      const index = countryIndexOf(world, ref.id);
      const shape = index >= 0 ? world?.countries[index] : undefined;
      const record = data?.countries?.find((item) => item.code === ref.id) ?? null;
      if (!shape && !record) return null;
      return {
        type: "country",
        id: ref.id,
        lat: shape?.lat ?? 0,
        lon: shape?.lon ?? 0,
        country: { code: shape?.code ?? record?.code ?? ref.id, name: shape?.name ?? ref.id, data: record },
      };
    }
    case "cluster":
      return null;
  }
}

export function sameRef(a: EntityRef | null | undefined, b: EntityRef | null | undefined): boolean {
  if (!a || !b) return !a && !b;
  return a.type === b.type && a.id === b.id;
}
