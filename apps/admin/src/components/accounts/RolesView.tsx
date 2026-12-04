'use client';

import { Check, Minus, ShieldCheck } from 'lucide-react';
import { Fragment, useMemo } from 'react';

import type { RoleInfo } from '@netpulse/api-client';
import { Section } from '@netpulse/ui';

import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';
import { roleLabel } from './parts';

const AREA_OF_ROLE: Record<string, string> = {
  contributor: 'me',
  analyst: 'read',
  operator: 'operate',
  administrator: 'administer',
  super_administrator: 'super',
};

export interface RolesViewProps {
  roles: RoleInfo[];
}

/**
 * The RBAC matrix as the server reports it: one row per permission, one column per role, grouped
 * by the lowest role that holds a permission. Read only, the model is code.
 */
export function RolesView({ roles }: RolesViewProps) {
  const t = useT();
  const sorted = useMemo(() => [...roles].sort((a, b) => a.rank - b.rank), [roles]);

  const groups = useMemo(() => {
    const minRole = new Map<string, RoleInfo>();
    for (const role of sorted) {
      for (const permission of role.permissions)
        if (!minRole.has(permission)) minRole.set(permission, role);
    }
    return sorted
      .map((role) => ({
        role,
        permissions: [...minRole]
          .filter(([, owner]) => owner.role === role.role)
          .map(([permission]) => permission),
      }))
      .filter((group) => group.permissions.length > 0);
  }, [sorted]);

  const holds = useMemo(
    () => new Map(sorted.map((role) => [role.role, new Set(role.permissions)])),
    [sorted],
  );

  return (
    <>
      <p className={workStyles.note}>{t('accounts.roles.intro')}</p>
      <Section title={t('accounts.roles.matrix')} level={2}>
        <div className={styles.matrixWrap}>
          <table className={styles.matrix}>
            <thead>
              <tr>
                <th scope="col">{t('accounts.roles.permission')}</th>
                {sorted.map((role) => (
                  <th key={role.role} scope="col">
                    <span className={styles.roleHead}>
                      {roleLabel(t, role.role)}
                      <span className={styles.roleMeta}>
                        {t('accounts.roles.count', { count: role.permissions.length })}
                      </span>
                      {role.requires_mfa ? (
                        <span className={`${styles.roleMeta} ${styles.mark}`}>
                          <ShieldCheck aria-hidden="true" />
                          {t('accounts.roles.requiresMfa')}
                        </span>
                      ) : null}
                    </span>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {groups.map((group) => (
                <Fragment key={group.role.role}>
                  <tr className={styles.group}>
                    <th scope="colgroup" colSpan={sorted.length + 1}>
                      {t.dynamic(
                        `accounts.roles.area.${AREA_OF_ROLE[group.role.role] ?? ''}`,
                        undefined,
                        roleLabel(t, group.role.role),
                      )}
                    </th>
                  </tr>
                  {group.permissions.map((permission) => (
                    <tr key={permission}>
                      <th scope="row">
                        <span className={styles.permission}>
                          {t.dynamic(
                            `accounts.roles.permissionName.${permission.replace(/\./g, '_')}`,
                            undefined,
                            permission,
                          )}
                          <span className={styles.permissionKey}>{permission}</span>
                        </span>
                      </th>
                      {sorted.map((role) =>
                        holds.get(role.role)?.has(permission) ? (
                          <td key={role.role}>
                            <span className={styles.granted}>
                              <Check aria-hidden="true" />
                              <span className="np-visually-hidden">
                                {t('accounts.roles.granted')}
                              </span>
                            </span>
                          </td>
                        ) : (
                          <td key={role.role}>
                            <span className={styles.denied}>
                              <Minus aria-hidden="true" />
                              <span className="np-visually-hidden">
                                {t('accounts.roles.notGranted')}
                              </span>
                            </span>
                          </td>
                        ),
                      )}
                    </tr>
                  ))}
                </Fragment>
              ))}
            </tbody>
          </table>
        </div>
      </Section>
    </>
  );
}
