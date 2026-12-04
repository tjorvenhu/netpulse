'use client';

import { useRouter } from 'next/navigation';
import { useState, useSyncExternalStore } from 'react';

import {
  DEMO_LOGIN_EMAIL,
  DEMO_LOGIN_PASSWORD,
  DEMO_MFA_CODE,
  DEMO_SETUP_EMAIL,
  getPasskey,
  PasskeyError,
  passkeysSupported,
  toApiError,
  type ApiClient,
  type Envelope,
  type LoginRequest,
  type MFAStatus,
  type PasskeyOptions,
  type Problem,
  type SessionInfo,
} from '@netpulse/api-client';
import { useApiClient, useMutation, useQuery } from '@netpulse/api-client/react';
import { Banner, Logo, SignInForm } from '@netpulse/ui';

import { useT } from '@/i18n/client';
import { needsSetup } from '@/lib/setup';

import styles from './login.module.css';

export interface LoginViewProps {
  brandName: string;
  initialStep: 'credentials' | 'mfa';
  demo: boolean;
  /** Shown above the form, e.g. when the API did not answer. */
  notice: string | null;
}

const noSubscription = () => () => {};

/**
 * The server refused the passkey itself: unknown, removed, of another site, or the challenge
 * expired. Its detail is English, the dictionary says it in the language of the page. A 403
 * keeps the detail: it names a reason of its own (no access, passkey blocked).
 */
const rejectedStatus = new Set([400, 401, 422]);

/** What the last passkey attempt left to say. A cancelled ceremony leaves nothing. */
type PasskeyOutcome =
  | { kind: 'unavailable'; text: string }
  | { kind: 'browser'; text: string }
  | { kind: 'rejected'; text: string }
  | { kind: 'problem'; problem: Problem };

/** Sign-in of the operations center, wired to /api/admin/v1/auth. */
export function LoginView({ brandName, initialStep, demo, notice }: LoginViewProps) {
  const t = useT();
  const router = useRouter();
  const api = useApiClient();
  const [step, setStep] = useState(initialStep);
  const [ceremony, setCeremony] = useState(false);
  const [outcome, setOutcome] = useState<PasskeyOutcome | null>(null);
  // The server cannot know what the browser supports: it renders without the passkey button.
  const supported = useSyncExternalStore(noSubscription, passkeysSupported, () => false);
  const login = useMutation((client, input: LoginRequest) => client.admin.auth.login(input));
  const verify = useMutation((client, code: string) => client.admin.auth.mfaVerify({ code }));
  const logout = useMutation((client) => client.admin.auth.logout());

  const problem = step === 'credentials' ? login.error?.problem : verify.error?.problem;
  const mfaRequired = problem?.code === 'mfa_required';
  const current = mfaRequired ? 'mfa' : step;

  const factors = useQuery<MFAStatus>(current === 'mfa' ? 'admin/auth/mfa' : null, (client, signal) =>
    client.admin.auth.mfaStatus({ signal }),
  );
  const status = factors.data;

  const enter = () => {
    router.replace('/');
    router.refresh();
  };

  const onCredentials = async (email: string, password: string) => {
    setOutcome(null);
    const result = await login.run({ email, password });
    if (!result) return;
    if (result.data.user.mfa_enabled && !result.data.mfa_verified) setStep('mfa');
    else if (needsSetup(result.data)) {
      router.replace('/setup');
      router.refresh();
    } else enter();
  };

  const onCode = async (code: string) => {
    setOutcome(null);
    const result = await verify.run(code);
    if (result) enter();
  };

  const onBack = async () => {
    await logout.run(undefined);
    verify.reset();
    login.reset();
    setOutcome(null);
    setStep('credentials');
  };

  /**
   * One passkey ceremony: options from the server, the browser signs, the server checks. A
   * closed browser dialog leaves the form as it was.
   */
  const withPasskey = async (
    begin: (client: ApiClient) => Promise<Envelope<PasskeyOptions>>,
    finish: (
      client: ApiClient,
      body: { challenge_id: string; credential: unknown },
    ) => Promise<Envelope<SessionInfo>>,
    rejectedText: 'login.passkeyRejected' | 'login.passkeyFactorRejected',
  ) => {
    setOutcome(null);
    login.reset();
    verify.reset();
    setCeremony(true);
    try {
      const options = await begin(api);
      const credential = await getPasskey(options.data.public_key);
      await finish(api, { challenge_id: options.data.challenge_id, credential });
      enter();
    } catch (error) {
      if (error instanceof PasskeyError) {
        if (error.code === 'unsupported') {
          setOutcome({ kind: 'browser', text: t('login.passkeyUnsupported') });
        } else if (error.code === 'failed') {
          setOutcome({ kind: 'browser', text: t('login.passkeyFailed') });
        }
        return;
      }
      const failed = toApiError(error).problem;
      if (rejectedStatus.has(failed.status)) {
        setOutcome({ kind: 'rejected', text: t(rejectedText) });
      } else if (failed.status === 503) {
        setOutcome({
          kind: 'unavailable',
          text: demo ? t('login.passkeyDemo') : failed.detail || t('login.passkeyUnavailable'),
        });
      } else {
        setOutcome({ kind: 'problem', problem: failed });
      }
    } finally {
      setCeremony(false);
    }
  };

  const onPasskeyLogin = () =>
    void withPasskey(
      (client) => client.admin.auth.passkeyLoginBegin(),
      (client, body) => client.admin.auth.passkeyLoginFinish(body),
      'login.passkeyRejected',
    );

  const onPasskeyFactor = () =>
    void withPasskey(
      (client) => client.admin.auth.mfaPasskeyBegin(),
      (client, body) => client.admin.auth.mfaPasskeyVerify(body),
      'login.passkeyFactorRejected',
    );

  const passkeyHere = status !== undefined && status.passkeys_here > 0;
  const codeAvailable = status === undefined || status.totp || status.recovery_codes > 0;
  const onPasskey =
    current === 'credentials'
      ? supported
        ? onPasskeyLogin
        : undefined
      : passkeyHere
        ? onPasskeyFactor
        : undefined;

  const mfaText = !codeAvailable
    ? t('login.mfaPasskeyText')
    : onPasskey
      ? t('login.mfaEitherText')
      : t('login.mfaText');

  return (
    <main id="content" className={styles.page}>
      <div className={styles.card}>
        <Logo name={brandName} suffix={t('shell.suffix')} size="md" />
        <div className={styles.head}>
          <h1 className={styles.title}>{current === 'mfa' ? t('login.mfaTitle') : t('login.title')}</h1>
          <p className={styles.text}>
            {current === 'mfa' ? mfaText : t('login.text', { brand: brandName })}
          </p>
        </div>
        {notice ? <Banner tone="warn">{notice}</Banner> : null}
        {outcome?.kind === 'unavailable' ? (
          <Banner tone="info" title={t('login.passkeyUnavailableTitle')}>
            {outcome.text}
          </Banner>
        ) : null}
        {outcome?.kind === 'browser' ? (
          <Banner tone="warn" title={t('login.passkeyFailedTitle')}>
            {outcome.text}
          </Banner>
        ) : null}
        {outcome?.kind === 'rejected' ? (
          <Banner tone="crit" title={t('login.passkeyFailedTitle')}>
            {outcome.text}
          </Banner>
        ) : null}
        {outcome?.kind === 'problem' ? (
          <Banner tone="crit" title={t('login.passkeyFailedTitle')}>
            {outcome.problem.detail || outcome.problem.title}
          </Banner>
        ) : null}
        <SignInForm
          step={current}
          onCredentials={(email, password) => void onCredentials(email, password)}
          onCode={(code) => void onCode(code)}
          onBack={() => void onBack()}
          onPasskey={onPasskey}
          codeAvailable={current === 'mfa' ? codeAvailable : true}
          pending={login.isPending || verify.isPending || ceremony}
          problem={mfaRequired ? null : problem}
          hint={
            demo
              ? `${t('login.demoHint', {
                  email: DEMO_LOGIN_EMAIL,
                  password: DEMO_LOGIN_PASSWORD,
                  code: DEMO_MFA_CODE,
                })} ${t('login.demoSetupHint', { email: DEMO_SETUP_EMAIL })}`
              : undefined
          }
        />
      </div>
    </main>
  );
}
