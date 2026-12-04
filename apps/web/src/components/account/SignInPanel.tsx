'use client';

import { useRouter } from 'next/navigation';
import { useState } from 'react';

import {
  DEMO_LOGIN_EMAIL,
  DEMO_LOGIN_PASSWORD,
  DEMO_MFA_CODE,
  getPasskey,
  type ApiError,
  type LoginRequest,
} from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { Link, SignInForm } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { PasskeyNote, usePasskeyAction, usePasskeysSupported } from './passkeys';
import { useFreshQuery } from './useFreshQuery';

export interface SignInPanelProps {
  initialStep: 'credentials' | 'mfa';
  demo: boolean;
  /** Where to go after signing in. Without it the current page renders again. */
  next?: string | undefined;
  /** Shows the link to the registration. */
  registration: boolean;
}

/** The API refused the passkey itself (unknown, removed, or of another site). */
function rejected(error: ApiError): boolean {
  return (
    error.status === 400 || error.status === 401 || error.status === 403 || error.status === 422
  );
}

/**
 * Sign-in of the public site, wired to /api/v1/auth: email and password or a passkey, then the
 * second factor if the account has one (code from the app, recovery code or passkey). Links to
 * the password reset and the registration.
 */
export function SignInPanel({ initialStep, demo, next, registration }: SignInPanelProps) {
  const t = useT();
  const router = useRouter();
  const supported = usePasskeysSupported();
  const [step, setStep] = useState(initialStep);
  // Counts the sign-ins of this panel, so that the factors load again for every account.
  const [attempt, setAttempt] = useState(0);
  const login = useMutation((api, input: LoginRequest) => api.public.auth.login(input));
  const verify = useMutation((api, code: string) => api.public.auth.mfaVerify({ code }));
  const logout = useMutation((api) => api.public.auth.logout());
  const passkeyLogin = usePasskeyAction(async (api, _: undefined) => {
    const begin = await api.public.auth.passkeyLoginBegin();
    const credential = await getPasskey(begin.data.public_key);
    return api.public.auth.passkeyLoginFinish({
      challenge_id: begin.data.challenge_id,
      credential,
    });
  }, demo);
  const passkeyFactor = usePasskeyAction(async (api, _: undefined) => {
    const begin = await api.public.auth.mfaPasskeyBegin();
    const credential = await getPasskey(begin.data.public_key);
    return api.public.auth.mfaPasskeyVerify({ challenge_id: begin.data.challenge_id, credential });
  }, demo);

  const problem = step === 'credentials' ? login.error?.problem : verify.error?.problem;
  const mfaRequired = problem?.code === 'mfa_required';
  const showCode = mfaRequired || step === 'mfa';

  const factors = useFreshQuery(showCode ? `auth/mfa#sign-in-${attempt}` : null, (api, signal) =>
    api.public.auth.mfaStatus({ signal }),
  );

  const done = () => {
    if (next) router.replace(next);
    router.refresh();
  };

  const onCredentials = async (email: string, password: string) => {
    passkeyLogin.reset();
    const result = await login.run({ email, password });
    if (!result) return;
    if (result.data.user.mfa_enabled && !result.data.mfa_verified) {
      setAttempt((value) => value + 1);
      setStep('mfa');
    } else done();
  };

  const onCode = async (code: string) => {
    passkeyFactor.reset();
    const result = await verify.run(code);
    if (result) done();
  };

  const onPasskeyLogin = async () => {
    login.reset();
    const result = await passkeyLogin.run(undefined);
    if (result) done();
  };

  const onPasskeyFactor = async () => {
    verify.reset();
    const result = await passkeyFactor.run(undefined);
    if (result) done();
  };

  const onBack = async () => {
    await logout.run(undefined);
    verify.reset();
    passkeyFactor.reset();
    setStep('credentials');
  };

  const status = factors.data;
  const passkeyHere = supported && status !== undefined && status.passkeys_here > 0;
  // Until the factors are known the code field stays, it is the classic way.
  const codeAvailable = status ? status.totp || status.recovery_codes > 0 : true;
  const pending =
    login.isPending || verify.isPending || passkeyLogin.pending || passkeyFactor.pending;

  let onPasskey: (() => void) | undefined;
  if (showCode) {
    if (passkeyHere) onPasskey = () => void onPasskeyFactor();
  } else if (supported) {
    onPasskey = () => void onPasskeyLogin();
  }

  return (
    <div className={styles.narrow}>
      {showCode ? (
        <PasskeyNote
          failure={passkeyFactor.failure}
          apiMessage={(error) =>
            rejected(error) ? t('auth.signIn.passkeyFactorRejected') : undefined
          }
        />
      ) : (
        <PasskeyNote
          failure={passkeyLogin.failure}
          apiMessage={(error) => (rejected(error) ? t('auth.signIn.passkeyRejected') : undefined)}
        />
      )}
      <SignInForm
        step={showCode ? 'mfa' : 'credentials'}
        onCredentials={(email, password) => void onCredentials(email, password)}
        onCode={(code) => void onCode(code)}
        onBack={() => void onBack()}
        onPasskey={onPasskey}
        codeAvailable={showCode ? codeAvailable : true}
        pending={pending}
        problem={mfaRequired ? null : problem}
        hint={
          demo
            ? t('auth.signIn.demoHint', {
                email: DEMO_LOGIN_EMAIL,
                password: DEMO_LOGIN_PASSWORD,
                code: DEMO_MFA_CODE,
              })
            : undefined
        }
      />
      {showCode ? null : (
        <p className={styles.links}>
          <Link href="/account/forgot-password">{t('auth.signIn.forgot')}</Link>
          {registration ? (
            <span>
              {t('auth.signIn.noAccount')} <Link href="/register">{t('auth.signIn.register')}</Link>
            </span>
          ) : null}
        </p>
      )}
    </div>
  );
}
