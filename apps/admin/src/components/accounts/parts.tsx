'use client';

import {
  Ban,
  CircleAlert,
  CircleCheck,
  CircleDashed,
  CircleDot,
  CirclePause,
  CircleX,
  Clock,
  Layers,
  type LucideIcon,
} from 'lucide-react';
import { useMemo } from 'react';

import type { User } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';

import type { useT } from '@/i18n/client';

import styles from './accounts.module.css';

export const ROLES = [
  'contributor',
  'analyst',
  'operator',
  'administrator',
  'super_administrator',
] as const;
export const USER_STATUSES = ['active', 'disabled', 'pending_verification'] as const;
export const LOCALES = ['en', 'de'] as const;

type Translate = ReturnType<typeof useT>;

export const roleRank = (role: string): number => ROLES.indexOf(role as (typeof ROLES)[number]);

/** CanManageUser of backend/internal/auth/rbac.go. */
export function canManageRole(actor: string, target: string): boolean {
  if (actor === 'super_administrator') return true;
  return (
    actor === 'administrator' &&
    roleRank(target) >= 0 &&
    roleRank(target) < roleRank('administrator')
  );
}

export function roleLabel(t: Translate, role: string): string {
  return t.dynamic(`accounts.role.${role}`, undefined, role);
}

export function localeLabel(t: Translate, locale: string): string {
  return t.dynamic(`accounts.locale.${locale}`, undefined, locale);
}

type Tone = 'ok' | 'warn' | 'crit' | 'info' | 'muted';

const MARKS: Record<string, { icon: LucideIcon; tone: Tone }> = {
  ok: { icon: CircleCheck, tone: 'ok' },
  on: { icon: CircleCheck, tone: 'ok' },
  off: { icon: CirclePause, tone: 'muted' },
  warn: { icon: CircleAlert, tone: 'warn' },
  crit: { icon: CircleX, tone: 'crit' },
  blocked: { icon: Ban, tone: 'crit' },
  pending: { icon: Clock, tone: 'warn' },
  waiting: { icon: CircleDashed, tone: 'muted' },
  info: { icon: CircleDot, tone: 'info' },
  bundled: { icon: Layers, tone: 'info' },
};

/** A state as icon and word, so it never rests on color alone. */
export function Mark({ kind, label }: { kind: keyof typeof MARKS; label: string }) {
  const entry = MARKS[kind] ?? { icon: CircleDashed, tone: 'muted' as const };
  const Icon = entry.icon;
  return (
    <span className={styles.mark}>
      <Icon className={styles[entry.tone]} aria-hidden="true" />
      {label}
    </span>
  );
}

/**
 * Names of the staff accounts by id, for "changed by" lines. One request for up to 200
 * accounts; ids not in it show as the id.
 */
export function useAccountNames(): (id: string | null | undefined) => string | null {
  const { data } = useQuery<User[]>('admin/users/names', (api, signal) =>
    api.admin.users.list(
      { role: ['analyst', 'operator', 'administrator', 'super_administrator'], limit: 200 },
      { signal },
    ),
  );
  return useMemo(() => {
    const names = new Map((data ?? []).map((user) => [user.id, user.display_name || user.email]));
    return (id) => (id ? (names.get(id) ?? id) : null);
  }, [data]);
}
