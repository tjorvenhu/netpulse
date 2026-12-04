'use client';

import { Plus } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useState, type FormEvent } from 'react';

import type { MyInvitation, Organization } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  EmptyState,
  ErrorState,
  Input,
  Link,
  PageHeader,
  Section,
  Skeleton,
  Switch,
  Tag,
  toast,
  useConfirm,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { fieldMessage } from './problems';
import { useFreshQuery } from './useFreshQuery';

export const ORGS_KEY = 'me/organizations';
const INVITATIONS_KEY = 'me/organization-invitations';

export function orgHref(id: string): string {
  return `/account/organizations/${encodeURIComponent(id)}`;
}

/** The role as a word. Unknown roles from a newer server show as they come. */
export function useRoleName() {
  const t = useT();
  return (role: string) => t.dynamic(`orgs.role.${role}`, undefined, role);
}

/** The organizations of the account, the invitations to it, and a new organization. */
export function OrganizationsView() {
  const t = useT();
  const fmt = useFormatters();
  const orgs = useFreshQuery(ORGS_KEY, (api, signal) =>
    api.public.me.organizations.list({ signal }),
  );
  const invitations = useFreshQuery(INVITATIONS_KEY, (api, signal) =>
    api.public.me.organizations.invitations.list({ signal }),
  );
  const reload = () => {
    void orgs.reload();
    void invitations.reload();
  };

  return (
    <>
      <PageHeader
        title={t('orgs.title')}
        description={t('orgs.description')}
        demo={orgs.meta?.demo}
      />
      {invitations.data && invitations.data.length > 0 ? (
        <Section title={t('orgs.invitationsTitle')} count={fmt.integer(invitations.data.length)}>
          <InvitationList invitations={invitations.data} onChange={reload} />
        </Section>
      ) : invitations.error ? (
        <ErrorState problem={invitations.error.problem} onRetry={() => void invitations.reload()} />
      ) : null}
      <div className={styles.columns}>
        <Section
          title={t('orgs.listTitle')}
          count={orgs.data ? fmt.integer(orgs.data.length) : undefined}
        >
          {orgs.data ? (
            <OrganizationList orgs={orgs.data} />
          ) : orgs.error ? (
            <ErrorState problem={orgs.error.problem} onRetry={() => void orgs.reload()} />
          ) : (
            <Skeleton height={160} />
          )}
        </Section>
        <Section title={t('orgs.createTitle')} description={t('orgs.createText')}>
          <CreateForm />
        </Section>
      </div>
    </>
  );
}

function OrganizationList({ orgs }: { orgs: Organization[] }) {
  const t = useT();
  const roleName = useRoleName();
  if (orgs.length === 0) {
    return <EmptyState title={t('orgs.emptyTitle')} description={t('orgs.emptyText')} compact />;
  }
  return (
    <ul className={styles.list} aria-label={t('orgs.listLabel')}>
      {orgs.map((org) => (
        <li key={org.id}>
          <div className={styles.listMain}>
            <span className={styles.flags}>
              <Link href={orgHref(org.id)}>{org.name}</Link>
              {org.status === 'active' ? null : (
                <Tag size="sm" tone="warn">
                  {t('orgs.suspendedTag')}
                </Tag>
              )}
            </span>
            <span className={styles.listDetail}>
              <span className="np-mono">{org.slug}</span>,{' '}
              {t('orgs.members', { count: org.members })},{' '}
              {t('orgs.activeNodes', { count: org.active_nodes })},{' '}
              {org.is_public ? t('orgs.namePublic') : t('orgs.namePrivate')}
            </span>
          </div>
          <Tag size="sm">{roleName(org.role)}</Tag>
        </li>
      ))}
    </ul>
  );
}

function InvitationList({
  invitations,
  onChange,
}: {
  invitations: MyInvitation[];
  onChange: () => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const router = useRouter();
  const confirm = useConfirm();
  const roleName = useRoleName();
  const accept = useMutation((api, id: string) =>
    api.public.me.organizations.invitations.accept(id),
  );
  const decline = useMutation((api, id: string) =>
    api.public.me.organizations.invitations.decline(id),
  );

  const onAccept = async (invitation: MyInvitation) => {
    const result = await accept.run(invitation.id);
    if (!result) {
      toast.error(accept.error?.problem.detail ?? t('ui.error.generic'));
      onChange();
      return;
    }
    toast.ok(t('orgs.accepted', { name: result.data.name }));
    router.push(orgHref(result.data.id));
  };

  const onDecline = async (invitation: MyInvitation) => {
    const confirmed = await confirm({
      title: t('orgs.declineConfirm', { name: invitation.organization.name }),
      description: t('orgs.declineText'),
      confirmLabel: t('orgs.decline'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await decline.run(invitation.id);
    if (!result) {
      toast.error(decline.error?.problem.detail ?? t('ui.error.generic'));
    } else {
      toast.ok(t('orgs.declined'));
    }
    onChange();
  };

  const busy = accept.isPending || decline.isPending;
  return (
    <ul className={styles.list} aria-label={t('orgs.invitationsLabel')}>
      {invitations.map((invitation) => (
        <li key={invitation.id}>
          <div className={styles.listMain}>
            <span>{invitation.organization.name}</span>
            <span className={styles.listDetail}>
              {t('orgs.invitationAs', { role: roleName(invitation.role) })}{' '}
              {invitation.invited_by
                ? `${t('orgs.invitationFrom', { name: invitation.invited_by })} `
                : null}
              {t('orgs.invitationValid', { date: fmt.date(invitation.expires_at) })}
            </span>
          </div>
          <div className={styles.actions}>
            <Button
              size="sm"
              variant="primary"
              onPress={() => void onAccept(invitation)}
              isDisabled={busy}
            >
              {t('orgs.accept')}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              onPress={() => void onDecline(invitation)}
              isDisabled={busy}
            >
              {t('orgs.decline')}
            </Button>
          </div>
        </li>
      ))}
    </ul>
  );
}

function CreateForm() {
  const t = useT();
  const router = useRouter();
  const [name, setName] = useState('');
  const [slug, setSlug] = useState('');
  const [isPublic, setPublic] = useState(false);
  const create = useMutation(
    (api, body: { name: string; slug?: string | undefined; is_public: boolean }) =>
      api.public.me.organizations.create(body),
  );

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (create.isPending || name.trim() === '') return;
    const result = await create.run({
      name: name.trim(),
      slug: slug.trim() === '' ? undefined : slug.trim().toLowerCase(),
      is_public: isPublic,
    });
    if (!result) return;
    toast.ok(t('orgs.created', { name: result.data.name }));
    router.push(orgHref(result.data.id));
  };

  const nameError = fieldMessage(create.error, 'name');
  const slugError = fieldMessage(create.error, 'slug');
  const general =
    create.error && !nameError && !slugError
      ? (create.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <form className={styles.formWide} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <Input
        label={t('orgs.name')}
        description={t('orgs.nameHint')}
        value={name}
        onChange={setName}
        maxLength={80}
        isRequired
        errorMessage={nameError}
      />
      <Input
        label={t('orgs.slug')}
        description={t('orgs.slugHint')}
        value={slug}
        onChange={setSlug}
        maxLength={40}
        mono
        autoComplete="off"
        errorMessage={slugError}
      />
      <Switch isSelected={isPublic} onChange={setPublic} description={t('orgs.isPublicHint')}>
        {t('orgs.isPublic')}
      </Switch>
      <div className={styles.actions}>
        <Button
          type="submit"
          variant="primary"
          iconStart={<Plus aria-hidden="true" />}
          loading={create.isPending}
          isDisabled={name.trim() === ''}
        >
          {t('orgs.create')}
        </Button>
      </div>
    </form>
  );
}
