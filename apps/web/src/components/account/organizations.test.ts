import { describe, expect, it } from 'vitest';

import type { OrganizationMember, OrganizationRole } from '@netpulse/api-client';

import {
  canManage,
  canRemoveMember,
  canSetRole,
  invitableRoles,
  parseMaxUses,
  tokenExpiry,
} from './organizations';

function member(role: OrganizationRole, you = false): OrganizationMember {
  return {
    user_id: `${role}-${you ? 'me' : 'other'}`,
    display_name: role,
    email: `${role}@example.org`,
    joined_at: '2026-01-01T00:00:00Z',
    role,
    you,
  };
}

describe('organization roles', () => {
  it('lets owner and admins manage', () => {
    expect(canManage('owner')).toBe(true);
    expect(canManage('admin')).toBe(true);
    expect(canManage('member')).toBe(false);
    expect(canManage('unknown')).toBe(false);
  });

  it.each<[OrganizationRole, OrganizationRole, boolean]>([
    ['owner', 'admin', true],
    ['owner', 'member', true],
    ['admin', 'member', true],
    ['admin', 'admin', false],
    ['admin', 'owner', false],
    ['member', 'member', false],
  ])('%s removes %s: %s', (actor, target, want) => {
    expect(canRemoveMember(actor, member(target))).toBe(want);
  });

  it('never removes oneself', () => {
    expect(canRemoveMember('owner', member('owner', true))).toBe(false);
  });

  it('lets only the owner set roles, not on the owner', () => {
    expect(canSetRole('owner', member('admin'))).toBe(true);
    expect(canSetRole('owner', member('member'))).toBe(true);
    expect(canSetRole('owner', member('owner', true))).toBe(false);
    expect(canSetRole('admin', member('member'))).toBe(false);
  });

  it('lets only the owner invite admins', () => {
    expect(invitableRoles('owner')).toEqual(['member', 'admin']);
    expect(invitableRoles('admin')).toEqual(['member']);
    expect(invitableRoles('member')).toEqual([]);
  });
});

describe('enrollment token fields', () => {
  it.each([
    ['', null],
    ['  ', null],
    ['1', 1],
    ['1000', 1000],
    ['0', undefined],
    ['1001', undefined],
    ['2.5', undefined],
    ['-3', undefined],
    ['ten', undefined],
  ])('max uses %j is %j', (text, want) => {
    expect(parseMaxUses(text)).toBe(want);
  });

  it('computes the expiry in days', () => {
    expect(tokenExpiry(Date.UTC(2026, 11, 4), 7)).toBe('2026-12-11T00:00:00.000Z');
  });
});
