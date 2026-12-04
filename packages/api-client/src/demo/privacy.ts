/**
 * The minimum group of public breakdowns, as the server applies it (backend/internal/privacy,
 * docs/api/privacy-aggregation.md): a country, region or network is described only when it has no
 * community nodes, or at least MIN_GROUP of them run by at least MIN_GROUP distinct operators.
 * Platform nodes are exempt and do not lift a group.
 */

import type { AdminNode, Meta } from '../types';
import type { World } from './model';

/** The server default of NETPULSE_PRIVACY_MIN_GROUP. */
export const MIN_GROUP = 3;

interface GroupCount {
  community: number;
  operators: Set<string>;
}

export class Gate {
  private readonly groups = new Map<string, GroupCount>();

  constructor(readonly k = MIN_GROUP) {}

  add(key: string, operator: string, platform: boolean): void {
    const group = this.groups.get(key) ?? { community: 0, operators: new Set<string>() };
    if (!platform) {
      group.community += 1;
      group.operators.add(operator);
    }
    this.groups.set(key, group);
  }

  /** True for a group that may be described. A group without members is unknown, not small. */
  allows(key: string): boolean {
    const group = this.groups.get(key);
    return !group || passes(this.k, group.community, group.operators.size);
  }
}

export function passes(k: number, community: number, operators: number): boolean {
  return community === 0 || (community >= k && operators >= k);
}

export const countryKey = (code: string): string => `c:${code}`;
export const asnKey = (asn: number): string => `a:${asn}`;
export const countryAsnKey = (code: string, asn: number): string => `ca:${code}:${asn}`;
export const regionKey = (code: string, region: string): string => `r:${code}:${region}`;

/** Members of their groups: accepted, not quarantined, not taken out. */
export function isMember(node: AdminNode): boolean {
  return !['pending', 'quarantined', 'revoked', 'retired'].includes(node.status);
}

/**
 * The operator of every node: the contributor who owns it, else the organization, else the node
 * itself. Keyed by node id.
 */
export function operators(world: World): Map<string, string> {
  const out = new Map<string, string>();
  for (const node of world.nodes)
    out.set(node.id, node.owner ? `o:${node.owner.id}` : `n:${node.id}`);
  for (const contributor of world.community?.contributors ?? []) {
    for (const index of contributor.nodes) {
      const node = world.nodes[index];
      if (node) out.set(node.id, `u:${contributor.user_id}`);
    }
  }
  return out;
}

/** meta.privacy when a response withholds groups, nothing otherwise. */
export function privacyMeta(suppressed: number): Partial<Meta> {
  return suppressed > 0 ? { privacy: { min_group: MIN_GROUP, suppressed } } : {};
}
