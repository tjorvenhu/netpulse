'use client';

import { useRouter } from 'next/navigation';
import { useState } from 'react';

import { DEMO_LOGIN_EMAIL, DEMO_LOGIN_PASSWORD, type LoginRequest } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { Section, SignInForm } from '@netpulse/ui';

import styles from '@/components/community/community.module.css';
import { useT } from '@/i18n/client';

export interface AccountSignInProps {
  initialStep: 'credentials' | 'mfa';
  demo: boolean;
}

/** Sign-in of the public site, wired to /api/v1/auth. After success the page renders again. */
export function AccountSignIn({ initialStep, demo }: AccountSignInProps) {
  const t = useT();
  const router = useRouter();
  const [step, setStep] = useState(initialStep);
  const login = useMutation((api, input: LoginRequest) => api.public.auth.login(input));
  const verify = useMutation((api, code: string) => api.public.auth.mfaVerify({ code }));
  const logout = useMutation((api) => api.public.auth.logout());

  const onCredentials = async (email: string, password: string) => {
    const result = await login.run({ email, password });
    if (!result) return;
    if (result.data.user.mfa_enabled && !result.data.mfa_verified) setStep('mfa');
    else router.refresh();
  };

  const onCode = async (code: string) => {
    const result = await verify.run(code);
    if (result) router.refresh();
  };

  const onBack = async () => {
    await logout.run(undefined);
    verify.reset();
    setStep('credentials');
  };

  const problem = step === 'credentials' ? login.error?.problem : verify.error?.problem;
  const mfaRequired = problem?.code === 'mfa_required';

  return (
    <Section title={t('account.signIn.title')} description={t('account.signIn.text')}>
      <div className={styles.signIn}>
        <SignInForm
          step={mfaRequired ? 'mfa' : step}
          onCredentials={(email, password) => void onCredentials(email, password)}
          onCode={(code) => void onCode(code)}
          onBack={() => void onBack()}
          pending={login.isPending || verify.isPending}
          problem={mfaRequired ? null : problem}
          hint={
            demo
              ? t('account.signIn.demoHint', { email: DEMO_LOGIN_EMAIL, password: DEMO_LOGIN_PASSWORD })
              : undefined
          }
        />
      </div>
    </Section>
  );
}
