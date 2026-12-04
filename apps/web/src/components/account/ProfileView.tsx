'use client';

import { Check, X } from 'lucide-react';
import { useState, type FormEvent } from 'react';

import type { ContributorProfileSettings, ProfileExposure } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  ErrorState,
  Input,
  Link,
  PageHeader,
  Section,
  Skeleton,
  Switch,
  Textarea,
  toast,
  useConfirm,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { DASHBOARD_KEY } from './DashboardView';
import { fieldMessage } from './problems';
import { useFreshQuery } from './useFreshQuery';

type Editable = Pick<
  ContributorProfileSettings,
  | 'handle'
  | 'display_name'
  | 'bio'
  | 'website'
  | 'is_public'
  | 'on_leaderboard'
  | 'show_countries'
  | 'show_networks'
  | 'show_since'
>;

const EMPTY: Editable = {
  handle: '',
  display_name: '',
  bio: '',
  website: '',
  is_public: false,
  on_leaderboard: false,
  show_countries: false,
  show_networks: false,
  show_since: false,
};

function editable(profile: ContributorProfileSettings | null): Editable {
  if (!profile) return EMPTY;
  const {
    handle,
    display_name,
    bio,
    website,
    is_public,
    on_leaderboard,
    show_countries,
    show_networks,
    show_since,
  } = profile;
  return {
    handle,
    display_name,
    bio,
    website,
    is_public,
    on_leaderboard,
    show_countries,
    show_networks,
    show_since,
  };
}

/** The optional public profile: every detail behind its own switch, with a preview. */
export function ProfileView() {
  const t = useT();
  const { data, meta, error, reload } = useFreshQuery(DASHBOARD_KEY, (api, signal) =>
    api.public.contributor.dashboard({ signal }),
  );

  const header = (
    <PageHeader
      title={t('account.profile.title')}
      description={t('account.profile.description')}
      demo={meta?.demo}
    />
  );
  if (!data) {
    return (
      <>
        {header}
        {error ? (
          <ErrorState problem={error.problem} onRetry={() => void reload()} />
        ) : (
          <Skeleton height={420} />
        )}
      </>
    );
  }
  return (
    <>
      {header}
      <ProfileForm
        key={data.profile ? `${data.profile.handle}:${data.profile.is_public}` : 'none'}
        profile={data.profile}
        exposure={data.exposure ?? null}
        onChange={() => void reload()}
      />
    </>
  );
}

/**
 * The lists the form would newly make public in which the user is the only operator (threat
 * C-5): a public list of countries or networks then ties every node there to the profile.
 */
function newExposure(
  form: Editable,
  profile: ContributorProfileSettings | null,
  exposure: ProfileExposure | null,
): { countries: string[]; networks: string[] } {
  const shown = (key: 'show_countries' | 'show_networks') =>
    Boolean(profile?.is_public && profile[key] && !profile.hidden_by_admin);
  const showing = (key: 'show_countries' | 'show_networks') => form.is_public && form[key];
  return {
    countries: showing('show_countries') && !shown('show_countries') ? (exposure?.countries ?? []) : [],
    networks:
      showing('show_networks') && !shown('show_networks')
        ? (exposure?.networks ?? []).map((network) => `AS${network.asn} ${network.name}`.trim())
        : [],
  };
}

function ProfileForm({
  profile,
  exposure,
  onChange,
}: {
  profile: ContributorProfileSettings | null;
  exposure: ProfileExposure | null;
  onChange: () => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const confirm = useConfirm();
  const [form, setForm] = useState<Editable>(() => editable(profile));
  const save = useMutation((api, body: Editable) => api.public.contributor.saveProfile(body));
  const remove = useMutation((api) => api.public.contributor.deleteProfile());

  const set = <K extends keyof Editable>(key: K, value: Editable[K]) =>
    setForm((current) => ({ ...current, [key]: value }));

  const [openedAt] = useState(() => Date.now());
  const handleLockedUntil =
    profile?.handle_change_allowed_at &&
    new Date(profile.handle_change_allowed_at).getTime() > openedAt
      ? profile.handle_change_allowed_at
      : null;

  const exposures = [form.show_countries, form.show_networks, form.show_since].filter(
    Boolean,
  ).length;

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (save.isPending) return;
    const publishing = form.is_public && !(profile?.is_public ?? false);
    if (publishing) {
      const confirmed = await confirm({
        title: t('account.profile.publishConfirm'),
        description: t('account.profile.publishText'),
        confirmLabel: t('account.profile.publish'),
      });
      if (!confirmed) return;
    }
    const alone = newExposure(form, profile, exposure);
    if (alone.countries.length > 0 || alone.networks.length > 0) {
      const lines = [
        alone.countries.length > 0
          ? t('account.profile.exposureCountries', {
              list: fmt.list(alone.countries.map((code) => fmt.countryName(code))),
            })
          : null,
        alone.networks.length > 0
          ? t('account.profile.exposureNetworks', { list: fmt.list(alone.networks) })
          : null,
      ].filter((line): line is string => line !== null);
      const confirmed = await confirm({
        title: t('account.profile.exposureConfirm'),
        description: (
          <>
            {lines.map((line) => (
              <p key={line}>{line}</p>
            ))}
          </>
        ),
        confirmLabel: t('account.profile.exposureShow'),
        tone: 'danger',
      });
      if (!confirmed) return;
    }
    const result = await save.run({
      ...form,
      handle: form.handle.trim().toLowerCase(),
      display_name: form.display_name.trim(),
      bio: form.bio.trim(),
      website: form.website.trim(),
    });
    if (result) {
      toast.ok(t('account.profile.saved'));
      onChange();
    }
  };

  const onDelete = async () => {
    const confirmed = await confirm({
      title: t('account.profile.deleteConfirm'),
      description: t('account.profile.deleteText'),
      confirmLabel: t('account.profile.delete'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await remove.run(undefined);
    if (result) {
      toast.ok(t('account.profile.deleteDone'));
      onChange();
    } else {
      toast.error(t('ui.error.generic'));
    }
  };

  const fieldError = (field: keyof Editable) => fieldMessage(save.error, field);
  const generalError =
    save.error && Object.keys(save.error.fieldErrors).length === 0
      ? (save.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <div className={styles.columns}>
      <form className="np-stack" onSubmit={(event) => void submit(event)} noValidate>
        {profile?.hidden_by_admin ? (
          <Banner tone="warn">{t('account.profile.hiddenByAdmin')}</Banner>
        ) : null}
        {!profile ? (
          <Banner tone="neutral" title={t('account.profile.noProfileTitle')}>
            {t('account.profile.noProfileText')}
          </Banner>
        ) : null}
        {generalError ? <Banner tone="crit">{generalError}</Banner> : null}

        <Section
          title={t('account.profile.detailsTitle')}
          description={
            profile?.member_number
              ? t('account.profile.member', { number: fmt.integer(profile.member_number) })
              : undefined
          }
        >
          <div className={styles.formWide}>
            <Input
              label={t('account.profile.handle')}
              description={
                handleLockedUntil
                  ? t('account.profile.handleLocked', { date: fmt.date(handleLockedUntil) })
                  : t('account.profile.handleHint')
              }
              value={form.handle}
              onChange={(value) => set('handle', value)}
              isReadOnly={handleLockedUntil !== null}
              isRequired
              mono
              maxLength={30}
              autoComplete="off"
              errorMessage={fieldError('handle')}
            />
            <Input
              label={t('account.profile.displayName')}
              description={t('account.profile.displayNameHint')}
              value={form.display_name}
              onChange={(value) => set('display_name', value)}
              maxLength={60}
              errorMessage={fieldMessage(save.error, 'display_name', {
                reservedName: t('auth.errors.reservedName'),
                nameNotAllowed: t('auth.errors.nameNotAllowed'),
              })}
            />
            <Textarea
              label={t('account.profile.bio')}
              description={t('account.profile.bioHint')}
              value={form.bio}
              onChange={(value) => set('bio', value)}
              maxLength={280}
              errorMessage={fieldError('bio')}
            />
            <Input
              label={t('account.profile.website')}
              description={t('account.profile.websiteHint')}
              value={form.website}
              onChange={(value) => set('website', value)}
              type="url"
              placeholder="https://"
              maxLength={200}
              errorMessage={fieldError('website')}
            />
          </div>
        </Section>

        <Section title={t('account.profile.switchesTitle')}>
          <div className={styles.switches}>
            <Switch
              isSelected={form.is_public}
              onChange={(value) => set('is_public', value)}
              description={t('account.profile.isPublicHint')}
            >
              {t('account.profile.isPublic')}
            </Switch>
            <Switch
              isSelected={form.on_leaderboard}
              onChange={(value) => set('on_leaderboard', value)}
              description={t('account.profile.onLeaderboardHint')}
            >
              {t('account.profile.onLeaderboard')}
            </Switch>
            <Switch
              isSelected={form.show_countries}
              onChange={(value) => set('show_countries', value)}
              description={t('account.profile.showCountriesHint')}
            >
              {t('account.profile.showCountries')}
            </Switch>
            <Switch
              isSelected={form.show_networks}
              onChange={(value) => set('show_networks', value)}
              description={t('account.profile.showNetworksHint')}
            >
              {t('account.profile.showNetworks')}
            </Switch>
            <Switch
              isSelected={form.show_since}
              onChange={(value) => set('show_since', value)}
              description={t('account.profile.showSinceHint')}
            >
              {t('account.profile.showSince')}
            </Switch>
            {exposures >= 2 ? (
              <Banner tone="warn">{t('account.profile.combinedWarning')}</Banner>
            ) : null}
            <p className={styles.quiet}>{t('account.profile.neverPublic')}</p>
          </div>
        </Section>

        <div className={styles.actions}>
          <Button type="submit" variant="primary" loading={save.isPending}>
            {profile ? t('account.profile.save') : t('account.profile.create')}
          </Button>
          {profile?.is_public && !profile.hidden_by_admin ? (
            <Link href={`/community/contributors/${encodeURIComponent(profile.handle)}`}>
              {t('account.viewProfile')}
            </Link>
          ) : null}
        </div>

        {profile ? (
          <div className={styles.danger}>
            <h3>{t('account.profile.deleteTitle')}</h3>
            <p className={styles.text}>{t('account.profile.deleteText')}</p>
            <div className={styles.actions}>
              <Button variant="danger" onPress={() => void onDelete()} loading={remove.isPending}>
                {t('account.profile.delete')}
              </Button>
            </div>
          </div>
        ) : null}
      </form>

      <Section title={t('account.profile.previewTitle')}>
        <Preview form={form} hidden={profile?.hidden_by_admin ?? false} />
      </Section>
    </div>
  );
}

function Preview({ form, hidden }: { form: Editable; hidden: boolean }) {
  const t = useT();
  if (!form.is_public || hidden)
    return <p className={styles.text}>{t('account.profile.previewPrivate')}</p>;
  const rows: { id: string; label: string; on: boolean }[] = [
    { id: 'handle', label: t('account.profile.previewHandle'), on: true },
    { id: 'counts', label: t('account.profile.previewCounts'), on: true },
    { id: 'distinctions', label: t('account.profile.previewDistinctions'), on: true },
    { id: 'score', label: t('account.profile.previewScore'), on: form.on_leaderboard },
    { id: 'countries', label: t('account.profile.previewCountries'), on: form.show_countries },
    { id: 'networks', label: t('account.profile.previewNetworks'), on: form.show_networks },
    { id: 'since', label: t('account.profile.previewSince'), on: form.show_since },
  ];
  return (
    <ul className={styles.preview}>
      {rows.map((row) => (
        <li key={row.id} className={row.on ? styles.previewOn : styles.previewOff}>
          {row.on ? (
            <Check className={styles.previewIcon} aria-hidden="true" />
          ) : (
            <X className={styles.previewIcon} aria-hidden="true" />
          )}
          <span>
            <span className="np-visually-hidden">
              {row.on ? t('account.profile.previewShown') : t('account.profile.previewHidden')}{' '}
            </span>
            {row.label}
          </span>
        </li>
      ))}
    </ul>
  );
}
