'use client';

import { useRouter } from 'next/navigation';
import { useState } from 'react';

import {
  DEMO_LOGIN_EMAIL,
  DEMO_LOGIN_PASSWORD,
  DEMO_MFA_CODE,
  type LoginRequest,
} from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { Link, SignInForm } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';

export interface SignInPanelProps {
  initialStep: 'credentials' | 'mfa';
  demo: boolean;
  /** Where to go after signing in. Without it the current page renders again. */
  next?: string | undefined;
  /** Shows the link to the registration. */
  registration: boolean;
}

/**
 * Sign-in of the public site, wired to /api/v1/auth: email and password, then the code of the
 * second factor if the account has one. Links to the password reset and the registration.
 */
export function SignInPanel({ initialStep, demo, next, registration }: SignInPanelProps) {
  const t = useT();
  const router = useRouter();
  const [step, setStep] = useState(initialStep);
  const login = useMutation((api, input: LoginRequest) => api.public.auth.login(input));
  const verify = useMutation((api, code: string) => api.public.auth.mfaVerify({ code }));
  const logout = useMutation((api) => api.public.auth.logout());

  const done = () => {
    if (next) router.replace(next);
    router.refresh();
  };

  const onCredentials = async (email: string, password: string) => {
    const result = await login.run({ email, password });
    if (!result) return;
    if (result.data.user.mfa_enabled && !result.data.mfa_verified) setStep('mfa');
    else done();
  };

  const onCode = async (code: string) => {
    const result = await verify.run(code);
    if (result) done();
  };

  const onBack = async () => {
    await logout.run(undefined);
    verify.reset();
    setStep('credentials');
  };

  const problem = step === 'credentials' ? login.error?.problem : verify.error?.problem;
  const mfaRequired = problem?.code === 'mfa_required';
  const showCode = mfaRequired || step === 'mfa';

  return (
    <div className={styles.narrow}>
      <SignInForm
        step={showCode ? 'mfa' : 'credentials'}
        onCredentials={(email, password) => void onCredentials(email, password)}
        onCode={(code) => void onCode(code)}
        onBack={() => void onBack()}
        pending={login.isPending || verify.isPending}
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
