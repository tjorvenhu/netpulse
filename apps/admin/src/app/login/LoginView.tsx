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
import { Banner, Logo, SignInForm } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './login.module.css';

export interface LoginViewProps {
  brandName: string;
  initialStep: 'credentials' | 'mfa';
  demo: boolean;
  /** Shown above the form, e.g. when the API did not answer. */
  notice: string | null;
}

/** Sign-in of the operations center, wired to /api/admin/v1/auth. */
export function LoginView({ brandName, initialStep, demo, notice }: LoginViewProps) {
  const t = useT();
  const router = useRouter();
  const [step, setStep] = useState(initialStep);
  const login = useMutation((api, input: LoginRequest) => api.admin.auth.login(input));
  const verify = useMutation((api, code: string) => api.admin.auth.mfaVerify({ code }));
  const logout = useMutation((api) => api.admin.auth.logout());

  const enter = () => {
    router.replace('/');
    router.refresh();
  };

  const onCredentials = async (email: string, password: string) => {
    const result = await login.run({ email, password });
    if (!result) return;
    if (result.data.user.mfa_enabled && !result.data.mfa_verified) setStep('mfa');
    else enter();
  };

  const onCode = async (code: string) => {
    const result = await verify.run(code);
    if (result) enter();
  };

  const onBack = async () => {
    await logout.run(undefined);
    verify.reset();
    login.reset();
    setStep('credentials');
  };

  const problem = step === 'credentials' ? login.error?.problem : verify.error?.problem;
  const mfaRequired = problem?.code === 'mfa_required';
  const current = mfaRequired ? 'mfa' : step;

  return (
    <main id="content" className={styles.page}>
      <div className={styles.card}>
        <Logo name={brandName} suffix={t('shell.suffix')} size="md" />
        <div className={styles.head}>
          <h1 className={styles.title}>{current === 'mfa' ? t('login.mfaTitle') : t('login.title')}</h1>
          <p className={styles.text}>
            {current === 'mfa' ? t('login.mfaText') : t('login.text', { brand: brandName })}
          </p>
        </div>
        {notice ? <Banner tone="warn">{notice}</Banner> : null}
        <SignInForm
          step={current}
          onCredentials={(email, password) => void onCredentials(email, password)}
          onCode={(code) => void onCode(code)}
          onBack={() => void onBack()}
          pending={login.isPending || verify.isPending}
          problem={mfaRequired ? null : problem}
          hint={
            demo
              ? t('login.demoHint', {
                  email: DEMO_LOGIN_EMAIL,
                  password: DEMO_LOGIN_PASSWORD,
                  code: DEMO_MFA_CODE,
                })
              : undefined
          }
        />
      </div>
    </main>
  );
}
