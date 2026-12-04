'use client';

import { Download } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useState, type FormEvent } from 'react';

import type { SessionView, TOTPSetup } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  CopyButton,
  downloadText,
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
import { fieldMessage } from './problems';
import { useFreshQuery } from './useFreshQuery';

const SESSION_KEY = 'me/session';
const SESSIONS_KEY = 'auth/sessions';

/** Password, second factor and the sessions of the account. */
export function SecurityView({ brand }: { brand: string }) {
  const t = useT();
  const session = useFreshQuery(SESSION_KEY, (api, signal) => api.public.me.session({ signal }));
  const sessions = useFreshQuery(SESSIONS_KEY, (api, signal) =>
    api.public.auth.sessions.list({ signal }),
  );
  const demo = session.meta?.demo ?? sessions.meta?.demo;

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
            {session.data ? (
              <SecondFactor
                enabled={session.data.user.mfa_enabled}
                brand={brand}
                onEnabled={() => {
                  void session.reload();
                  void sessions.reload();
                }}
              />
            ) : session.error ? (
              <ErrorState problem={session.error.problem} onRetry={() => void session.reload()} />
            ) : (
              <Skeleton height={80} />
            )}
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

/** The key in groups of four, easier to type into an app by hand. */
function groupKey(secret: string): string[] {
  return secret.match(/.{1,4}/g) ?? [secret];
}

function SecondFactor({
  enabled,
  brand,
  onEnabled,
}: {
  enabled: boolean;
  brand: string;
  onEnabled: () => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const [setup, setSetup] = useState<TOTPSetup | null>(null);
  const [code, setCode] = useState('');
  const [recovery, setRecovery] = useState<string[] | null>(null);
  const start = useMutation((api) => api.public.auth.mfaSetup());
  const enable = useMutation((api, value: string) => api.public.auth.mfaEnable(value));

  if (recovery) {
    const download = () => {
      const head = t('account.security.recoveryFile', { brand, date: fmt.date(new Date()) });
      downloadText(
        'recovery-codes.txt',
        `${head}\n\n${recovery.join('\n')}\n`,
        'text/plain;charset=utf-8',
      );
    };
    return (
      <div className={styles.block}>
        <Banner tone="ok">{t('account.security.mfaEnabledDone')}</Banner>
        <h3 className={styles.subhead}>{t('account.security.recoveryTitle')}</h3>
        <p className={styles.text}>{t('account.security.recoveryText')}</p>
        <ul className={styles.codes} aria-label={t('account.security.recoveryTitle')}>
          {recovery.map((entry) => (
            <li key={entry}>{entry}</li>
          ))}
        </ul>
        <div className={styles.actions}>
          <Button
            variant="secondary"
            iconStart={<Download aria-hidden="true" />}
            onPress={download}
          >
            {t('account.security.recoveryDownload')}
          </Button>
          <CopyButton
            value={recovery.join('\n')}
            label={t('account.security.recoveryTitle')}
            size="md"
          />
          <Button
            variant="primary"
            onPress={() => {
              setRecovery(null);
              setSetup(null);
              setCode('');
              onEnabled();
            }}
          >
            {t('account.security.recoveryDone')}
          </Button>
        </div>
      </div>
    );
  }

  if (enabled) {
    return (
      <div className={styles.block}>
        <p className={styles.text}>{t('account.security.mfaOn')}</p>
        <p className={styles.quiet}>{t('account.security.mfaNoDisable')}</p>
      </div>
    );
  }

  if (!setup) {
    return (
      <div className={styles.block}>
        <p className={styles.text}>{t('account.security.mfaOff')}</p>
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
    if (result) setRecovery(result.data.recovery_codes);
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

/** A short name for a user agent string, the full string stays in the tooltip. */
function browserName(userAgent: string): string {
  const browser = /Edg\//.test(userAgent)
    ? 'Edge'
    : /Firefox\//.test(userAgent)
      ? 'Firefox'
      : /Chrome\//.test(userAgent)
        ? 'Chrome'
        : /Safari\//.test(userAgent)
          ? 'Safari'
          : null;
  const system = /Android/.test(userAgent)
    ? 'Android'
    : /iPhone|iPad/.test(userAgent)
      ? 'iOS'
      : /Windows/.test(userAgent)
        ? 'Windows'
        : /Mac OS X/.test(userAgent)
          ? 'macOS'
          : /Linux/.test(userAgent)
            ? 'Linux'
            : null;
  if (browser && system) return `${browser}, ${system}`;
  return browser ?? system ?? userAgent;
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
