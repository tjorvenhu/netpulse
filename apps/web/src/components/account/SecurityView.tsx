'use client';

import { useRouter } from 'next/navigation';
import { useState, type FormEvent } from 'react';

import type { SessionView, TOTPSetup } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  CopyButton,
  Dialog,
  ErrorState,
  Input,
  Link,
  PageHeader,
  Section,
  Skeleton,
  Tag,
  TimeAgo,
  toast,
  useConfirm,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { browserName } from './browserName';
import { FactorOverview, PasskeyList } from './PasskeysSection';
import { fieldMessage } from './problems';
import { RecoveryCodes } from './RecoveryCodes';
import { useFreshQuery } from './useFreshQuery';

const FACTORS_KEY = 'auth/mfa';
const PASSKEYS_KEY = 'auth/passkeys';
const SESSIONS_KEY = 'auth/sessions';

/** Password, second factors (authenticator app, passkeys) and the sessions of the account. */
export function SecurityView({ brand }: { brand: string }) {
  const t = useT();
  const factors = useFreshQuery(FACTORS_KEY, (api, signal) =>
    api.public.auth.mfaStatus({ signal }),
  );
  const passkeys = useFreshQuery(PASSKEYS_KEY, (api, signal) =>
    api.public.auth.passkeys.list({ signal }),
  );
  const sessions = useFreshQuery(SESSIONS_KEY, (api, signal) =>
    api.public.auth.sessions.list({ signal }),
  );
  const demo = factors.meta?.demo ?? passkeys.meta?.demo ?? sessions.meta?.demo;
  const [recovery, setRecovery] = useState<{ codes: string[]; notice: string } | null>(null);

  const reloadAll = () => {
    void factors.reload();
    void passkeys.reload();
    void sessions.reload();
  };

  return (
    <>
      <PageHeader
        title={t('account.security.title')}
        description={t('account.security.description')}
        demo={demo}
      />
      <div className={styles.columns}>
        <div className="np-stack">
          <Section title={t('account.security.passwordTitle')}>
            <PasswordForm onChanged={() => void sessions.reload()} />
          </Section>
          <Section title={t('account.security.mfaTitle')}>
            {factors.data ? (
              <div className="np-stack">
                <FactorOverview
                  status={factors.data}
                  demo={demo ?? false}
                  onRecovery={(codes) => {
                    setRecovery({ codes, notice: t('account.security.recoveryRenewed') });
                    void factors.reload();
                  }}
                />
                <h3 className={styles.subhead}>{t('account.security.appTitle')}</h3>
                <SecondFactor
                  enabled={factors.data.totp}
                  passkeys={factors.data.passkeys}
                  mayDisable={!factors.data.required || factors.data.passkeys > 0}
                  brand={brand}
                  onEnabled={reloadAll}
                />
              </div>
            ) : factors.error ? (
              <ErrorState problem={factors.error.problem} onRetry={() => void factors.reload()} />
            ) : (
              <Skeleton height={80} />
            )}
          </Section>
          <Section
            title={t('account.passkeys.title')}
            description={t('account.passkeys.description')}
          >
            <PasskeyList
              keys={passkeys}
              status={factors.data}
              demo={demo ?? false}
              onChange={reloadAll}
              onRecovery={(codes) =>
                setRecovery({ codes, notice: t('account.passkeys.addedFirst') })
              }
            />
          </Section>
        </div>
        <Section
          title={t('account.security.sessionsTitle')}
          description={t('account.security.sessionsText')}
        >
          {sessions.data ? (
            <Sessions sessions={sessions.data} onChange={() => void sessions.reload()} />
          ) : sessions.error ? (
            <ErrorState problem={sessions.error.problem} onRetry={() => void sessions.reload()} />
          ) : (
            <Skeleton height={160} />
          )}
        </Section>
      </div>
      <Dialog
        title={t('account.security.recoveryTitle')}
        isOpen={recovery !== null}
        onOpenChange={(open) => {
          if (!open) setRecovery(null);
        }}
        isDismissable={false}
        hideCloseButton
      >
        {(close) =>
          recovery ? (
            <RecoveryCodes
              codes={recovery.codes}
              notice={recovery.notice}
              brand={brand}
              onDone={close}
              showTitle={false}
            />
          ) : null
        }
      </Dialog>
    </>
  );
}

function PasswordForm({ onChanged }: { onChanged: () => void }) {
  const t = useT();
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [repeat, setRepeat] = useState('');
  const [mismatch, setMismatch] = useState(false);
  const change = useMutation((api, body: { current_password: string; new_password: string }) =>
    api.public.auth.passwordChange(body),
  );

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (change.isPending) return;
    if (next !== repeat) {
      setMismatch(true);
      return;
    }
    setMismatch(false);
    const result = await change.run({ current_password: current, new_password: next });
    if (result) {
      setCurrent('');
      setNext('');
      setRepeat('');
      toast.ok(t('account.security.changed'));
      onChanged();
    }
  };

  const known = { tooShort: t('auth.errors.tooShort'), tooLong: t('auth.errors.tooLong') };
  const currentError = fieldMessage(change.error, 'current_password', known);
  const nextError = fieldMessage(change.error, 'new_password', known);
  const general =
    change.error && !currentError && !nextError
      ? (change.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <form className={styles.formWide} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <Input
        label={t('account.security.current')}
        type="password"
        autoComplete="current-password"
        value={current}
        onChange={setCurrent}
        isRequired
        errorMessage={currentError}
      />
      <Input
        label={t('account.security.next')}
        description={t('auth.register.passwordHint')}
        type="password"
        autoComplete="new-password"
        value={next}
        onChange={setNext}
        isRequired
        maxLength={128}
        errorMessage={nextError}
      />
      <Input
        label={t('account.security.repeat')}
        type="password"
        autoComplete="new-password"
        value={repeat}
        onChange={(value) => {
          setRepeat(value);
          if (mismatch) setMismatch(false);
        }}
        isRequired
        maxLength={128}
        errorMessage={mismatch ? t('auth.reset.mismatch') : undefined}
      />
      <div className={styles.actions}>
        <Button
          type="submit"
          variant="secondary"
          loading={change.isPending}
          isDisabled={current === '' || next === '' || repeat === ''}
        >
          {t('account.security.change')}
        </Button>
      </div>
    </form>
  );
}

function RenewCodesForm({ onDone, onCancel }: { onDone: (codes: string[]) => void; onCancel: () => void }) {
  const t = useT();
  const [code, setCode] = useState('');
  const renew = useMutation((api, value: string) => api.public.auth.mfaRecoveryCodes(value));
  const value = code.replace(/\s+/g, '');

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (renew.isPending || value.length !== 6) return;
    const result = await renew.run(value);
    if (result) onDone(result.data.recovery_codes);
  };

  return (
    <form className={styles.block} onSubmit={(event) => void submit(event)} noValidate>
      <p className={styles.text}>{t('account.security.recoveryRenewText')}</p>
      {renew.error ? (
        <Banner tone="crit">
          {renew.error.fieldErrors.code ? t('account.security.mfaFailed') : (renew.error.problem.detail ?? t('ui.error.generic'))}
        </Banner>
      ) : null}
      <div className={styles.narrow}>
        <Input
          label={t('account.security.mfaCode')}
          value={code}
          onChange={setCode}
          inputMode="numeric"
          autoComplete="one-time-code"
          mono
          maxLength={7}
          isRequired
        />
      </div>
      <div className={styles.actions}>
        <Button type="submit" variant="primary" loading={renew.isPending} isDisabled={value.length !== 6}>
          {t('account.security.recoveryRenew')}
        </Button>
        <Button variant="ghost" onPress={onCancel}>
          {t('account.security.mfaCancel')}
        </Button>
      </div>
    </form>
  );
}

function DisableForm({
  keepsPasskeys,
  onDone,
  onCancel,
}: {
  /** Passkeys remain as the second factor after the app is gone. */
  keepsPasskeys: boolean;
  onDone: () => void;
  onCancel: () => void;
}) {
  const t = useT();
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');
  const disable = useMutation((api, body: { password: string; code: string }) => api.public.auth.mfaDisable(body));
  const value = code.trim();

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (disable.isPending || password === '' || value === '') return;
    const result = await disable.run({ password, code: value });
    if (result) onDone();
  };

  const error = disable.error;
  const passwordError = error?.fieldErrors.password ? t('account.security.wrongPassword') : undefined;
  const codeError = error?.fieldErrors.code ? t('account.security.mfaFailed') : undefined;
  const general = error && !passwordError && !codeError ? (error.problem.detail ?? t('ui.error.generic')) : null;

  return (
    <form className={styles.formWide} onSubmit={(event) => void submit(event)} noValidate>
      <Banner tone={keepsPasskeys ? 'info' : 'warn'}>
        {keepsPasskeys
          ? t('account.security.mfaDisableKeepsPasskeys')
          : t('account.security.mfaDisableWarning')}
      </Banner>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <Input
        label={t('account.security.current')}
        type="password"
        autoComplete="current-password"
        value={password}
        onChange={setPassword}
        isRequired
        errorMessage={passwordError}
      />
      <Input
        label={t('account.security.mfaCodeOrRecovery')}
        value={code}
        onChange={setCode}
        autoComplete="one-time-code"
        mono
        maxLength={32}
        isRequired
        errorMessage={codeError}
      />
      <div className={styles.actions}>
        <Button
          type="submit"
          variant="danger"
          loading={disable.isPending}
          isDisabled={password === '' || value === ''}
        >
          {t('account.security.mfaDisable')}
        </Button>
        <Button variant="ghost" onPress={onCancel}>
          {t('account.security.mfaCancel')}
        </Button>
      </div>
    </form>
  );
}

/** The key in groups of four, easier to type into an app by hand. */
function groupKey(secret: string): string[] {
  return secret.match(/.{1,4}/g) ?? [secret];
}

/** The authenticator app (TOTP). Passkeys are a second factor of their own, see PasskeyList. */
function SecondFactor({
  enabled,
  passkeys,
  mayDisable,
  brand,
  onEnabled,
}: {
  enabled: boolean;
  /** Number of passkeys of the account: they stay the second factor without the app. */
  passkeys: number;
  mayDisable: boolean;
  brand: string;
  onEnabled: () => void;
}) {
  const t = useT();
  const [setup, setSetup] = useState<TOTPSetup | null>(null);
  const [code, setCode] = useState('');
  const [recovery, setRecovery] = useState<{ codes: string[]; notice: string } | null>(null);
  const [mode, setMode] = useState<'idle' | 'renew' | 'disable'>('idle');
  const start = useMutation((api) => api.public.auth.mfaSetup());
  const enable = useMutation((api, value: string) => api.public.auth.mfaEnable(value));

  if (recovery) {
    return (
      <RecoveryCodes
        codes={recovery.codes}
        notice={recovery.notice}
        brand={brand}
        onDone={() => {
          setRecovery(null);
          setSetup(null);
          setCode('');
          onEnabled();
        }}
      />
    );
  }

  if (enabled && mode === 'renew') {
    return (
      <RenewCodesForm
        onDone={(codes) => {
          setRecovery({ codes, notice: t('account.security.recoveryRenewed') });
          setMode('idle');
        }}
        onCancel={() => setMode('idle')}
      />
    );
  }

  if (enabled && mode === 'disable') {
    return (
      <DisableForm
        keepsPasskeys={passkeys > 0}
        onDone={() => {
          setMode('idle');
          toast.ok(t('account.security.mfaDisabledDone'));
          onEnabled();
        }}
        onCancel={() => setMode('idle')}
      />
    );
  }

  if (enabled) {
    return (
      <div className={styles.block}>
        <p className={styles.text}>{t('account.security.mfaOn')}</p>
        <p className={styles.quiet}>
          {mayDisable ? t('account.security.mfaLostDevice') : t('account.security.mfaRequiredByRole')}
        </p>
        <div className={styles.actions}>
          <Button variant="secondary" onPress={() => setMode('renew')}>
            {t('account.security.recoveryRenew')}
          </Button>
          {mayDisable ? (
            <Button variant="ghost" onPress={() => setMode('disable')}>
              {t('account.security.mfaDisable')}
            </Button>
          ) : null}
        </div>
      </div>
    );
  }

  if (!setup) {
    return (
      <div className={styles.block}>
        <p className={styles.text}>
          {passkeys > 0 ? t('account.security.appOffWithPasskeys') : t('account.security.mfaOff')}
        </p>
        {start.error ? (
          <Banner tone="crit">{start.error.problem.detail ?? t('ui.error.generic')}</Banner>
        ) : null}
        <div className={styles.actions}>
          <Button
            variant="secondary"
            loading={start.isPending}
            onPress={() => {
              void start.run(undefined).then((result) => {
                if (result) setSetup(result.data);
              });
            }}
          >
            {t('account.security.mfaSetup')}
          </Button>
        </div>
      </div>
    );
  }

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const value = code.replace(/\s+/g, '');
    if (enable.isPending || value.length !== 6) return;
    const result = await enable.run(value);
    if (result) setRecovery({ codes: result.data.recovery_codes, notice: t('account.security.mfaEnabledDone') });
  };

  return (
    <form className={styles.block} onSubmit={(event) => void submit(event)} noValidate>
      <ol className={styles.steps}>
        <li>
          <span>{t('account.security.mfaStep1')}</span>
          <div className={styles.key} aria-label={t('account.security.mfaKey')}>
            {groupKey(setup.secret).map((group, index) => (
              <span key={`${group}-${index}`}>{group}</span>
            ))}
            <CopyButton value={setup.secret} label={t('account.security.mfaCopyKey')} />
          </div>
          <Link href={setup.provisioning_uri}>{t('account.security.mfaOpenApp')}</Link>
        </li>
        <li>
          <span>{t('account.security.mfaStep2')}</span>
          {enable.error ? <Banner tone="crit">{t('account.security.mfaFailed')}</Banner> : null}
          <div className={styles.narrow}>
            <Input
              label={t('account.security.mfaCode')}
              value={code}
              onChange={setCode}
              inputMode="numeric"
              autoComplete="one-time-code"
              mono
              maxLength={7}
              isRequired
            />
          </div>
        </li>
      </ol>
      <div className={styles.actions}>
        <Button
          type="submit"
          variant="primary"
          loading={enable.isPending}
          isDisabled={code.replace(/\s+/g, '').length !== 6}
        >
          {t('account.security.mfaEnable')}
        </Button>
        <Button
          variant="ghost"
          onPress={() => {
            setSetup(null);
            setCode('');
            enable.reset();
          }}
        >
          {t('account.security.mfaCancel')}
        </Button>
      </div>
    </form>
  );
}

function Sessions({ sessions, onChange }: { sessions: SessionView[]; onChange: () => void }) {
  const t = useT();
  const fmt = useFormatters();
  const router = useRouter();
  const confirm = useConfirm();
  const revoke = useMutation((api, id: string) => api.public.auth.sessions.revoke(id));

  const end = async (entry: SessionView) => {
    const confirmed = await confirm({
      title: t('account.security.endConfirm'),
      description: entry.current
        ? t('account.security.endCurrentText')
        : t('account.security.endText'),
      confirmLabel: t('account.security.end'),
      ...(entry.current ? { tone: 'danger' as const } : {}),
    });
    if (!confirmed) return;
    const result = await revoke.run(entry.id);
    if (!result) {
      toast.error(t('ui.error.generic'));
      return;
    }
    toast.ok(t('account.security.ended'));
    if (entry.current) router.refresh();
    else onChange();
  };

  const ordered = [...sessions].sort((a, b) => Number(b.current) - Number(a.current));
  return (
    <div className={styles.block}>
      <ul className={styles.list} aria-label={t('account.security.sessionsLabel')}>
        {ordered.map((entry) => (
          <li key={entry.id}>
            <div className={styles.listMain}>
              <span title={entry.user_agent}>
                {entry.user_agent ? browserName(entry.user_agent) : t('account.security.browser')}
                {entry.current ? (
                  <>
                    {' '}
                    <Tag size="sm">{t('account.security.thisSession')}</Tag>
                  </>
                ) : null}
              </span>
              <span className={styles.listDetail}>
                {entry.ip ? (
                  <>
                    {t('account.security.address')} <span className="np-mono">{entry.ip}</span>
                    ,{' '}
                  </>
                ) : null}
                {t('account.security.started')} {fmt.date(entry.created_at)},{' '}
                {t('account.security.lastSeen')} <TimeAgo at={entry.last_seen_at} />
              </span>
            </div>
            <Button
              size="sm"
              variant="ghost"
              onPress={() => void end(entry)}
              isDisabled={revoke.isPending}
            >
              {t('account.security.end')}
            </Button>
          </li>
        ))}
      </ul>
      {ordered.length <= 1 ? (
        <p className={styles.quiet}>{t('account.security.emptySessions')}</p>
      ) : null}
    </div>
  );
}
