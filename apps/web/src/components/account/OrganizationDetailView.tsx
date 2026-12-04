'use client';

import { ArrowLeft, KeyRound, Send } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useState, type FormEvent } from 'react';

import type {
  NodeStatus,
  OrganizationDetail,
  OrganizationNode,
  OrganizationToken,
  OrganizationTokenCreated,
  TrustLevel,
} from '@netpulse/api-client';
import { useMutation, type QueryResult } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  Banner,
  Button,
  CopyButton,
  CountryLabel,
  DefinitionList,
  Dialog,
  EmptyState,
  ErrorState,
  Input,
  Link,
  NodeStatusText,
  PageHeader,
  Section,
  Select,
  Skeleton,
  Switch,
  Tag,
  TimeAgo,
  toast,
  useConfirm,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import {
  canManage,
  canRemoveMember,
  canSetRole,
  DEFAULT_TOKEN_DAYS,
  invitableRoles,
  parseMaxUses,
  TOKEN_DAYS,
  tokenExpiry,
  type TokenDays,
} from './organizations';
import { useRoleName } from './OrganizationsView';
import { fieldMessage } from './problems';
import { TrustLevelText } from './TrustLevel';
import { useFreshQuery } from './useFreshQuery';

const LIST_HREF = '/account/organizations';

/** One organization: overview, members, invitations, nodes, tokens, and what the role allows. */
export function OrganizationDetailView({ id }: { id: string }) {
  const t = useT();
  const org = useFreshQuery(`me/organizations/${id}`, (api, signal) =>
    api.public.me.organizations.get(id, { signal }),
  );
  const nodes = useFreshQuery(`me/organizations/${id}/nodes`, (api, signal) =>
    api.public.me.organizations.nodes(id, { signal }),
  );
  const manage = org.data ? canManage(org.data.role) : false;
  const tokens = useFreshQuery(manage ? `me/organizations/${id}/tokens` : null, (api, signal) =>
    api.public.me.organizations.tokens.list(id, { signal }),
  );
  const [created, setCreated] = useState<OrganizationTokenCreated | null>(null);

  const back = (
    <Link href={LIST_HREF} variant="quiet" className={styles.back}>
      <ArrowLeft aria-hidden="true" size={14} />
      <span>{t('orgs.back')}</span>
    </Link>
  );

  if (!org.data) {
    if (org.error?.status === 404) {
      return (
        <>
          {back}
          <EmptyState title={t('orgs.notFoundTitle')} description={t('orgs.notFoundText')} />
        </>
      );
    }
    return (
      <>
        {back}
        {org.error ? (
          <ErrorState problem={org.error.problem} onRetry={() => void org.reload()} />
        ) : (
          <Skeleton height={360} />
        )}
      </>
    );
  }

  const data = org.data;
  const owner = data.role === 'owner';
  const suspended = data.status !== 'active';
  const reload = () => {
    void org.reload();
    void nodes.reload();
    if (manage) void tokens.reload();
  };

  return (
    <>
      {back}
      <PageHeader
        title={data.name}
        description={<span className="np-mono">{data.slug}</span>}
        demo={org.meta?.demo}
      />
      {suspended ? (
        <Banner tone="warn" title={t('orgs.suspendedTitle')}>
          {data.suspended_reason
            ? `${t('orgs.suspendedReason', { reason: data.suspended_reason })} `
            : null}
          {t('orgs.suspendedText')}
        </Banner>
      ) : null}
      <div className={styles.columns}>
        <div className="np-stack">
          <OverviewSection org={data} />
          <MembersSection org={data} onChange={reload} />
          {manage ? <InvitationsSection org={data} onChange={reload} /> : null}
          <NodesSection org={data} nodes={nodes} manage={manage} onChange={reload} />
          {manage ? (
            <TokensSection
              org={data}
              tokens={tokens}
              onChange={reload}
              onCreated={(token) => {
                setCreated(token);
                void tokens.reload();
              }}
            />
          ) : null}
        </div>
        <div className="np-stack">
          {manage ? <SettingsSection org={data} onChange={reload} /> : null}
          {owner ? null : <LeaveSection org={data} />}
          {owner ? <TransferSection org={data} onChange={reload} /> : null}
          {owner ? <DeleteSection org={data} /> : null}
        </div>
      </div>
      <Dialog
        title={t('orgs.tokenCreatedTitle')}
        description={t('orgs.tokenCreatedText')}
        isOpen={created !== null}
        onOpenChange={(open) => {
          if (!open) setCreated(null);
        }}
        isDismissable={false}
        hideCloseButton
        footer={(close) => (
          <Button variant="primary" onPress={close}>
            {t('orgs.done')}
          </Button>
        )}
      >
        {created ? (
          <div className={styles.block}>
            <div className={styles.key} aria-label={t('orgs.tokenCreatedLabel')}>
              <span className={styles.secret}>{created.token}</span>
              <CopyButton value={created.token} label={t('orgs.tokenCreatedLabel')} />
            </div>
            <p className={styles.text}>
              {t('orgs.tokenUse')} <Link href="/join">{t('orgs.tokenInstall')}</Link>
            </p>
          </div>
        ) : null}
      </Dialog>
    </>
  );
}

function OverviewSection({ org }: { org: OrganizationDetail }) {
  const t = useT();
  const fmt = useFormatters();
  const roleName = useRoleName();
  return (
    <Section title={t('orgs.overviewTitle')}>
      <DefinitionList
        variant="rows"
        dense
        items={[
          { id: 'role', term: t('orgs.yourRole'), value: roleName(org.role) },
          {
            id: 'slug',
            term: t('orgs.shortName'),
            value: <span className="np-mono">{org.slug}</span>,
          },
          {
            id: 'kind',
            term: t('orgs.type'),
            value: t.dynamic(`orgs.kind.${org.kind}`, undefined, org.kind),
          },
          { id: 'members', term: t('orgs.memberCount'), value: fmt.integer(org.members) },
          { id: 'nodes', term: t('orgs.nodeCount'), value: fmt.integer(org.active_nodes) },
          { id: 'created', term: t('orgs.createdAt'), value: fmt.date(org.created_at) },
          {
            id: 'public',
            term: t('orgs.publicList'),
            value: org.is_public ? t('orgs.publicListOn') : t('orgs.publicListOff'),
          },
        ]}
      />
    </Section>
  );
}

function MembersSection({ org, onChange }: { org: OrganizationDetail; onChange: () => void }) {
  const t = useT();
  const fmt = useFormatters();
  const confirm = useConfirm();
  const roleName = useRoleName();
  const setRole = useMutation((api, input: { userId: string; role: 'admin' | 'member' }) =>
    api.public.me.organizations.setRole(org.id, input.userId, input.role),
  );
  const remove = useMutation((api, userId: string) =>
    api.public.me.organizations.removeMember(org.id, userId),
  );

  const changeRole = async (name: string, userId: string, role: 'admin' | 'member') => {
    const result = await setRole.run({ userId, role });
    if (!result) {
      toast.error(setRole.error?.problem.detail ?? t('ui.error.generic'));
    } else {
      toast.ok(t('orgs.roleChanged', { name, role: roleName(role) }));
    }
    onChange();
  };

  const removeMember = async (name: string, userId: string) => {
    const confirmed = await confirm({
      title: t('orgs.removeMemberConfirm', { name }),
      description: t('orgs.removeMemberText'),
      confirmLabel: t('orgs.removeMember'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await remove.run(userId);
    if (!result) {
      toast.error(remove.error?.problem.detail ?? t('ui.error.generic'));
    } else {
      toast.ok(t('orgs.memberRemoved', { name }));
    }
    onChange();
  };

  const busy = setRole.isPending || remove.isPending;
  return (
    <Section title={t('orgs.membersTitle')} count={fmt.integer(org.members_list.length)}>
      <ul className={styles.list} aria-label={t('orgs.membersLabel')}>
        {org.members_list.map((member) => {
          const name = member.display_name || member.email;
          return (
            <li key={member.user_id}>
              <div className={styles.listMain}>
                <span className={styles.flags}>
                  <span>{name}</span>
                  {member.you ? <Tag size="sm">{t('orgs.you')}</Tag> : null}
                </span>
                <span className={styles.listDetail}>
                  {member.email ? `${member.email}, ` : null}
                  {t('orgs.joined', { date: fmt.date(member.joined_at) })}
                </span>
              </div>
              <div className={styles.actions}>
                {canSetRole(org.role, member) ? (
                  <Select<'admin' | 'member'>
                    aria-label={t('orgs.roleOf', { name })}
                    size="sm"
                    selectedKey={member.role === 'admin' ? 'admin' : 'member'}
                    isDisabled={busy}
                    onSelectionChange={(role) => {
                      if (role !== member.role) void changeRole(name, member.user_id, role);
                    }}
                    items={[
                      { id: 'member', label: roleName('member') },
                      { id: 'admin', label: roleName('admin') },
                    ]}
                  />
                ) : (
                  <Tag size="sm">{roleName(member.role)}</Tag>
                )}
                {canRemoveMember(org.role, member) ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    onPress={() => void removeMember(name, member.user_id)}
                    isDisabled={busy}
                  >
                    {t('orgs.removeMember')}
                  </Button>
                ) : null}
              </div>
            </li>
          );
        })}
      </ul>
    </Section>
  );
}

function InvitationsSection({ org, onChange }: { org: OrganizationDetail; onChange: () => void }) {
  const t = useT();
  const fmt = useFormatters();
  const confirm = useConfirm();
  const roleName = useRoleName();
  const roles = invitableRoles(org.role);
  const [email, setEmail] = useState('');
  const [role, setRole] = useState<'admin' | 'member'>('member');
  const invite = useMutation((api, body: { email: string; role: 'admin' | 'member' }) =>
    api.public.me.organizations.invite(org.id, body),
  );
  const withdraw = useMutation((api, invitationId: string) =>
    api.public.me.organizations.revokeInvitation(org.id, invitationId),
  );
  const suspended = org.status !== 'active';

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (invite.isPending || email.trim() === '') return;
    const result = await invite.run({ email: email.trim(), role });
    if (!result) return;
    toast.ok(t('orgs.invited', { email: result.data.email }));
    setEmail('');
    setRole('member');
    onChange();
  };

  const onWithdraw = async (invitationId: string, address: string) => {
    const confirmed = await confirm({
      title: t('orgs.withdrawConfirm', { email: address }),
      description: t('orgs.withdrawText'),
      confirmLabel: t('orgs.withdraw'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await withdraw.run(invitationId);
    if (!result) {
      toast.error(withdraw.error?.problem.detail ?? t('ui.error.generic'));
    } else {
      toast.ok(t('orgs.withdrawn'));
    }
    onChange();
  };

  const emailError = fieldMessage(invite.error, 'email');
  const general =
    invite.error && !emailError ? (invite.error.problem.detail ?? t('ui.error.generic')) : null;

  return (
    <Section
      title={t('orgs.inviteTitle')}
      count={fmt.integer(org.invitations.length)}
      description={suspended ? undefined : t('orgs.inviteText')}
    >
      <div className="np-stack">
        {suspended ? (
          <Banner tone="info">{t('orgs.inviteSuspended')}</Banner>
        ) : (
          <form className={styles.formWide} onSubmit={(event) => void submit(event)} noValidate>
            {general ? <Banner tone="crit">{general}</Banner> : null}
            <div className={styles.formGrid}>
              <Input
                label={t('orgs.email')}
                type="email"
                autoComplete="off"
                value={email}
                onChange={setEmail}
                isRequired
                errorMessage={emailError}
              />
              <Select<'admin' | 'member'>
                label={t('orgs.inviteRole')}
                selectedKey={role}
                onSelectionChange={setRole}
                fullWidth
                description={roles.includes('admin') ? undefined : t('orgs.inviteAdminHint')}
                items={roles.map((entry) => ({ id: entry, label: roleName(entry) }))}
              />
            </div>
            <div className={styles.actions}>
              <Button
                type="submit"
                variant="secondary"
                iconStart={<Send aria-hidden="true" />}
                loading={invite.isPending}
                isDisabled={email.trim() === ''}
              >
                {t('orgs.invite')}
              </Button>
            </div>
          </form>
        )}
        {org.invitations.length === 0 ? (
          <p className={styles.quiet}>{t('orgs.noInvitations')}</p>
        ) : (
          <ul className={styles.list} aria-label={t('orgs.openInvitationsLabel')}>
            {org.invitations.map((invitation) => (
              <li key={invitation.id}>
                <div className={styles.listMain}>
                  <span>{invitation.email}</span>
                  <span className={styles.listDetail}>
                    {t('orgs.invitationAs', { role: roleName(invitation.role) })}{' '}
                    {invitation.invited_by
                      ? `${t('orgs.invitationFrom', { name: invitation.invited_by })} `
                      : null}
                    {t('orgs.invitationValid', { date: fmt.date(invitation.expires_at) })}
                  </span>
                </div>
                <Button
                  size="sm"
                  variant="ghost"
                  onPress={() => void onWithdraw(invitation.id, invitation.email)}
                  isDisabled={withdraw.isPending}
                >
                  {t('orgs.withdraw')}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Section>
  );
}

const ENDED: ReadonlySet<string> = new Set(['retired', 'revoked']);

function NodesSection({
  org,
  nodes,
  manage,
  onChange,
}: {
  org: OrganizationDetail;
  nodes: QueryResult<OrganizationNode[]>;
  manage: boolean;
  onChange: () => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const confirm = useConfirm();
  const retire = useMutation((api, nodeId: string) =>
    api.public.me.organizations.retireNode(org.id, nodeId),
  );

  const onRetire = async (node: OrganizationNode) => {
    const name = node.display_name || node.name;
    const confirmed = await confirm({
      title: t('orgs.retireConfirm', { name }),
      description: t('orgs.retireText'),
      confirmLabel: t('orgs.retire'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await retire.run(node.id);
    if (!result) {
      toast.error(retire.error?.problem.detail ?? t('ui.error.generic'));
    } else {
      toast.ok(t('orgs.retired'));
    }
    onChange();
  };

  let body;
  if (!nodes.data) {
    body = nodes.error ? (
      <ErrorState problem={nodes.error.problem} onRetry={() => void nodes.reload()} />
    ) : (
      <Skeleton height={120} />
    );
  } else if (nodes.data.length === 0) {
    body = <p className={styles.quiet}>{t('orgs.noNodes')}</p>;
  } else {
    body = (
      <ul className={styles.list} aria-label={t('orgs.nodesLabel')}>
        {nodes.data.map((node) => (
          <li key={node.id}>
            <div className={styles.listMain}>
              <span className={styles.flags}>
                <span>{node.display_name || node.name}</span>
                {node.display_name ? <span className={styles.mono}>{node.name}</span> : null}
                <NodeStatusText status={node.status as NodeStatus} size="sm" />
              </span>
              <span className={styles.listDetail}>
                {t('orgs.nodeTrust')} <TrustLevelText level={node.trust_level as TrustLevel} />
                {', '}
                {node.city ? `${node.city}, ` : null}
                <CountryLabel code={node.country} showName={false} />
                {', '}
                <AsnLabel asn={node.asn} name={node.as_name} />
              </span>
              <span className={styles.listDetail}>
                {t('orgs.nodeVersion', { version: node.agent_version })}, {t('orgs.nodeLastSeen')}{' '}
                <TimeAgo at={node.last_heartbeat_at} />
              </span>
            </div>
            {manage && !ENDED.has(node.status) ? (
              <Button
                size="sm"
                variant="ghost"
                onPress={() => void onRetire(node)}
                isDisabled={retire.isPending}
              >
                {t('orgs.retire')}
              </Button>
            ) : (
              <span />
            )}
          </li>
        ))}
      </ul>
    );
  }

  return (
    <Section
      title={t('orgs.nodesTitle')}
      count={nodes.data ? fmt.integer(nodes.data.length) : undefined}
    >
      {body}
    </Section>
  );
}

const TOKEN_TONE: Record<string, 'accent' | 'neutral' | 'warn'> = {
  active: 'accent',
  expired: 'warn',
  exhausted: 'neutral',
  revoked: 'neutral',
};

function TokensSection({
  org,
  tokens,
  onChange,
  onCreated,
}: {
  org: OrganizationDetail;
  tokens: QueryResult<OrganizationToken[]>;
  onChange: () => void;
  onCreated: (token: OrganizationTokenCreated) => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const confirm = useConfirm();
  const revoke = useMutation((api, tokenId: string) =>
    api.public.me.organizations.tokens.revoke(org.id, tokenId),
  );
  const suspended = org.status !== 'active';

  const onRevoke = async (token: OrganizationToken) => {
    const confirmed = await confirm({
      title: t('orgs.revokeConfirm', { label: token.label }),
      description: t('orgs.revokeText'),
      confirmLabel: t('orgs.revoke'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await revoke.run(token.id);
    if (!result) {
      toast.error(revoke.error?.problem.detail ?? t('ui.error.generic'));
    } else {
      toast.ok(t('orgs.revoked'));
    }
    onChange();
  };

  let list;
  if (!tokens.data) {
    list = tokens.error ? (
      <ErrorState problem={tokens.error.problem} onRetry={() => void tokens.reload()} />
    ) : (
      <Skeleton height={80} />
    );
  } else if (tokens.data.length === 0) {
    list = <p className={styles.quiet}>{t('orgs.noTokens')}</p>;
  } else {
    list = (
      <ul className={styles.list} aria-label={t('orgs.tokensLabel')}>
        {tokens.data.map((token) => (
          <li key={token.id}>
            <div className={styles.listMain}>
              <span className={styles.flags}>
                <span>{token.label}</span>
                <Tag size="sm" tone={TOKEN_TONE[token.state] ?? 'neutral'}>
                  {t.dynamic(`orgs.tokenState.${token.state}`, undefined, token.state)}
                </Tag>
              </span>
              <span className={styles.listDetail}>
                {token.max_uses === null
                  ? t('orgs.tokenUsesUnlimited', { uses: fmt.integer(token.uses) })
                  : t('orgs.tokenUses', {
                      uses: fmt.integer(token.uses),
                      max: fmt.integer(token.max_uses),
                    })}
                {token.expires_at
                  ? `, ${t('orgs.tokenValid', { date: fmt.dateTime(token.expires_at) })}`
                  : null}
                {token.created_by
                  ? `, ${t('orgs.tokenCreatedBy', { name: token.created_by })}`
                  : null}
              </span>
            </div>
            {token.state === 'active' ? (
              <Button
                size="sm"
                variant="ghost"
                onPress={() => void onRevoke(token)}
                isDisabled={revoke.isPending}
              >
                {t('orgs.revoke')}
              </Button>
            ) : (
              <span />
            )}
          </li>
        ))}
      </ul>
    );
  }

  return (
    <Section title={t('orgs.tokensTitle')} description={t('orgs.tokensText')}>
      <div className="np-stack">
        {suspended ? (
          <Banner tone="info">{t('orgs.tokensSuspended')}</Banner>
        ) : (
          <TokenForm orgId={org.id} onCreated={onCreated} />
        )}
        {list}
      </div>
    </Section>
  );
}

function TokenForm({
  orgId,
  onCreated,
}: {
  orgId: string;
  onCreated: (token: OrganizationTokenCreated) => void;
}) {
  const t = useT();
  const [label, setLabel] = useState('');
  const [maxUses, setMaxUses] = useState('');
  const [days, setDays] = useState<TokenDays>(DEFAULT_TOKEN_DAYS);
  const [checked, setChecked] = useState(false);
  const create = useMutation(
    (api, body: { label: string; max_uses: number | null; expires_at: string }) =>
      api.public.me.organizations.tokens.create(orgId, body),
  );
  const parsedUses = parseMaxUses(maxUses);

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setChecked(true);
    if (create.isPending || label.trim() === '' || parsedUses === undefined) return;
    const result = await create.run({
      label: label.trim(),
      max_uses: parsedUses,
      expires_at: tokenExpiry(Date.now(), days),
    });
    if (!result) return;
    setLabel('');
    setMaxUses('');
    setDays(DEFAULT_TOKEN_DAYS);
    setChecked(false);
    onCreated(result.data);
  };

  const labelError = fieldMessage(create.error, 'label');
  const usesError =
    (checked && parsedUses === undefined ? t('orgs.maxUsesInvalid') : undefined) ??
    fieldMessage(create.error, 'max_uses');
  const expiryError = fieldMessage(create.error, 'expires_at');
  const general =
    create.error && !labelError && !usesError && !expiryError
      ? (create.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <form className={styles.formWide} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <Input
        label={t('orgs.tokenLabel')}
        description={t('orgs.tokenLabelHint')}
        value={label}
        onChange={setLabel}
        maxLength={80}
        isRequired
        errorMessage={labelError}
      />
      <div className={styles.formGrid}>
        <Input
          label={t('orgs.maxUses')}
          description={t('orgs.maxUsesHint')}
          value={maxUses}
          onChange={setMaxUses}
          inputMode="numeric"
          maxLength={4}
          errorMessage={usesError}
        />
        <Select<`${TokenDays}`>
          label={t('orgs.validity')}
          selectedKey={`${days}`}
          onSelectionChange={(key) => setDays(Number(key) as TokenDays)}
          fullWidth
          errorMessage={expiryError}
          items={TOKEN_DAYS.map((count) => ({
            id: `${count}` as const,
            label: t('orgs.validityDays', { count }),
          }))}
        />
      </div>
      <div className={styles.actions}>
        <Button
          type="submit"
          variant="secondary"
          iconStart={<KeyRound aria-hidden="true" />}
          loading={create.isPending}
          isDisabled={label.trim() === ''}
        >
          {t('orgs.createToken')}
        </Button>
      </div>
    </form>
  );
}

function SettingsSection({ org, onChange }: { org: OrganizationDetail; onChange: () => void }) {
  const t = useT();
  const [name, setName] = useState(org.name);
  const rename = useMutation((api, value: string) =>
    api.public.me.organizations.update(org.id, { name: value }),
  );
  const publish = useMutation((api, value: boolean) =>
    api.public.me.organizations.update(org.id, { is_public: value }),
  );

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (rename.isPending || name.trim() === '' || name.trim() === org.name) return;
    const result = await rename.run(name.trim());
    if (!result) return;
    toast.ok(t('orgs.saved'));
    onChange();
  };

  const togglePublic = async (value: boolean) => {
    const result = await publish.run(value);
    if (!result) {
      toast.error(publish.error?.problem.detail ?? t('ui.error.generic'));
      return;
    }
    toast.ok(value ? t('orgs.publicOn') : t('orgs.publicOff'));
    onChange();
  };

  const nameError = fieldMessage(rename.error, 'name');
  const general =
    rename.error && !nameError ? (rename.error.problem.detail ?? t('ui.error.generic')) : null;

  return (
    <Section title={t('orgs.settingsTitle')}>
      <div className="np-stack">
        <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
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
          <div className={styles.actions}>
            <Button
              type="submit"
              variant="secondary"
              loading={rename.isPending}
              isDisabled={name.trim() === '' || name.trim() === org.name}
            >
              {t('orgs.save')}
            </Button>
          </div>
        </form>
        <Switch
          isSelected={org.is_public}
          onChange={(value) => void togglePublic(value)}
          isDisabled={publish.isPending}
          description={t('orgs.isPublicHint')}
        >
          {t('orgs.isPublic')}
        </Switch>
      </div>
    </Section>
  );
}

function LeaveSection({ org }: { org: OrganizationDetail }) {
  const t = useT();
  const router = useRouter();
  const confirm = useConfirm();
  const leave = useMutation((api) => api.public.me.organizations.leave(org.id));

  const onLeave = async () => {
    const confirmed = await confirm({
      title: t('orgs.leaveConfirm', { name: org.name }),
      description: t('orgs.leaveText'),
      confirmLabel: t('orgs.leave'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await leave.run(undefined);
    if (!result) {
      toast.error(leave.error?.problem.detail ?? t('ui.error.generic'));
      return;
    }
    toast.ok(t('orgs.left', { name: org.name }));
    router.push(LIST_HREF);
  };

  return (
    <Section title={t('orgs.leaveTitle')}>
      <div className={styles.danger}>
        <p className={styles.text}>{t('orgs.leaveText')}</p>
        <div className={styles.actions}>
          <Button variant="danger" loading={leave.isPending} onPress={() => void onLeave()}>
            {t('orgs.leave')}
          </Button>
        </div>
      </div>
    </Section>
  );
}

function TransferSection({ org, onChange }: { org: OrganizationDetail; onChange: () => void }) {
  const t = useT();
  const others = org.members_list.filter((member) => !member.you);
  const [userId, setUserId] = useState<string | null>(null);
  const [password, setPassword] = useState('');
  const transfer = useMutation((api, body: { user_id: string; password: string }) =>
    api.public.me.organizations.transfer(org.id, body),
  );

  const submit = async (event: FormEvent<HTMLFormElement>, close: () => void) => {
    event.preventDefault();
    if (transfer.isPending || !userId || password === '') return;
    const result = await transfer.run({ user_id: userId, password });
    if (!result) return;
    const target = others.find((member) => member.user_id === userId);
    close();
    toast.ok(t('orgs.transferred', { name: target?.display_name || target?.email || '' }));
    onChange();
  };

  const passwordError = transfer.error?.fieldErrors.password ? t('orgs.wrongPassword') : undefined;
  const userError = fieldMessage(transfer.error, 'user_id');
  const general =
    transfer.error && !passwordError && !userError
      ? (transfer.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <Section title={t('orgs.transferTitle')}>
      <div className={styles.danger}>
        <p className={styles.text}>{t('orgs.transferText')}</p>
        {others.length === 0 ? (
          <p className={styles.quiet}>{t('orgs.transferNone')}</p>
        ) : (
          <div className={styles.actions}>
            <Dialog
              title={t('orgs.transferDialog', { name: org.name })}
              description={t('orgs.transferText')}
              role="alertdialog"
              size="sm"
              onOpenChange={(open) => {
                if (!open) {
                  setUserId(null);
                  setPassword('');
                  transfer.reset();
                }
              }}
              trigger={<Button variant="secondary">{t('orgs.transfer')}</Button>}
            >
              {(close) => (
                <form
                  className={styles.form}
                  onSubmit={(event) => void submit(event, close)}
                  noValidate
                >
                  {general ? <Banner tone="crit">{general}</Banner> : null}
                  <Select
                    label={t('orgs.transferTo')}
                    placeholder={t('orgs.transferPick')}
                    selectedKey={userId}
                    onSelectionChange={setUserId}
                    fullWidth
                    isRequired
                    errorMessage={userError}
                    items={others.map((member) => ({
                      id: member.user_id,
                      label: member.display_name || member.email,
                    }))}
                  />
                  <Input
                    label={t('orgs.password')}
                    type="password"
                    autoComplete="current-password"
                    value={password}
                    onChange={setPassword}
                    isRequired
                    errorMessage={passwordError}
                  />
                  <div className={styles.actionsEnd}>
                    <Button variant="ghost" onPress={close}>
                      {t('orgs.cancel')}
                    </Button>
                    <Button
                      type="submit"
                      variant="danger"
                      loading={transfer.isPending}
                      isDisabled={!userId || password === ''}
                    >
                      {t('orgs.transfer')}
                    </Button>
                  </div>
                </form>
              )}
            </Dialog>
          </div>
        )}
      </div>
    </Section>
  );
}

function DeleteSection({ org }: { org: OrganizationDetail }) {
  const t = useT();
  const router = useRouter();
  const [password, setPassword] = useState('');
  const remove = useMutation((api, value: string) =>
    api.public.me.organizations.remove(org.id, value),
  );

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (remove.isPending || password === '') return;
    const result = await remove.run(password);
    if (!result) return;
    toast.ok(t('orgs.deleted'));
    router.push(LIST_HREF);
  };

  const passwordError = remove.error?.fieldErrors.password ? t('orgs.wrongPassword') : undefined;
  const general =
    remove.error && !passwordError ? (remove.error.problem.detail ?? t('ui.error.generic')) : null;

  return (
    <Section title={t('orgs.deleteTitle')}>
      <div className={styles.danger}>
        <p className={styles.text}>{t('orgs.deleteText')}</p>
        <div className={styles.actions}>
          <Dialog
            title={t('orgs.deleteDialog', { name: org.name })}
            description={t('orgs.deleteDialogText')}
            role="alertdialog"
            size="sm"
            onOpenChange={(open) => {
              if (!open) {
                setPassword('');
                remove.reset();
              }
            }}
            trigger={<Button variant="danger">{t('orgs.delete')}</Button>}
          >
            {(close) => (
              <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
                {general ? <Banner tone="crit">{general}</Banner> : null}
                <Input
                  label={t('orgs.password')}
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={setPassword}
                  isRequired
                  autoFocus
                  errorMessage={passwordError}
                />
                <div className={styles.actionsEnd}>
                  <Button variant="ghost" onPress={close}>
                    {t('orgs.cancel')}
                  </Button>
                  <Button
                    type="submit"
                    variant="danger"
                    loading={remove.isPending}
                    isDisabled={password === ''}
                  >
                    {t('orgs.deleteConfirm')}
                  </Button>
                </div>
              </form>
            )}
          </Dialog>
        </div>
      </div>
    </Section>
  );
}
