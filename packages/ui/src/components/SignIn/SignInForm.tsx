'use client';

import type { Problem } from '@netpulse/api-client';
import { useSharedT } from '@netpulse/i18n/react';
import { KeyRound } from 'lucide-react';
import { useState, type FormEvent, type ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { Banner } from '../Banner/Banner';
import { Button } from '../Button/Button';
import { Input } from '../Input/Input';
import styles from './SignInForm.module.css';

export interface SignInFormProps {
  /** credentials: email and password. mfa: the six-digit code of the second factor. */
  step: 'credentials' | 'mfa';
  onCredentials: (email: string, password: string) => void;
  onCode: (code: string) => void;
  /**
   * Offers a passkey: on the credentials step as a sign-in without email and password, on the
   * code step instead of the code. The app runs the ceremony (webauthn.ts of the api client).
   */
  onPasskey?: (() => void) | undefined;
  /** False on the code step when the account has no authenticator app, only passkeys. */
  codeAvailable?: boolean;
  /** True while a request runs: the button shows it and the fields are locked. */
  pending?: boolean;
  /** The problem of the failed request. 401 and validation errors get a plain sentence. */
  problem?: Problem | null | undefined;
  /** Leaves the code step, e.g. signs out and returns to the credentials. */
  onBack?: () => void;
  /** A note above the fields, e.g. the demo credentials. */
  hint?: ReactNode;
  className?: string;
}

/**
 * Sign-in in two steps, the same in both apps. The form does not talk to the API itself: the
 * app passes the handlers and the problem of the last attempt.
 */
export function SignInForm({
  step,
  onCredentials,
  onCode,
  onPasskey,
  codeAvailable = true,
  pending = false,
  problem,
  onBack,
  hint,
  className,
}: SignInFormProps) {
  const t = useSharedT();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending) return;
    if (step === 'credentials') onCredentials(email.trim(), password);
    else if (codeAvailable) onCode(code.trim());
  };

  const rejected =
    problem &&
    (problem.status === 401 || problem.status === 403 || problem.status === 400 || problem.status === 422);
  const message = !problem
    ? null
    : rejected
      ? step === 'credentials'
        ? t('ui.signIn.failed')
        : t('ui.signIn.codeFailed')
      : (problem.detail ?? t.dynamic(`ui.error.${problem.code}`, undefined, t('ui.error.generic')));

  const passkey = onPasskey ? (
    <Button
      variant={step === 'mfa' && !codeAvailable ? 'primary' : 'secondary'}
      iconStart={<KeyRound aria-hidden size={16} />}
      onPress={onPasskey}
      isDisabled={pending}
      fullWidth
    >
      {step === 'credentials' ? t('ui.signIn.passkey') : t('ui.signIn.usePasskey')}
    </Button>
  ) : null;

  return (
    <form className={cx(styles.form, className)} onSubmit={submit} noValidate>
      {hint ? <Banner tone="info">{hint}</Banner> : null}
      {message ? <Banner tone="crit">{message}</Banner> : null}
      {step === 'credentials' ? (
        <>
          <Input
            label={t('ui.signIn.email')}
            type="email"
            name="email"
            autoComplete="username webauthn"
            value={email}
            onChange={setEmail}
            isRequired
            isDisabled={pending}
            autoFocus
          />
          <Input
            label={t('ui.signIn.password')}
            type="password"
            name="password"
            autoComplete="current-password"
            value={password}
            onChange={setPassword}
            isRequired
            isDisabled={pending}
          />
          <Button type="submit" variant="primary" loading={pending} fullWidth>
            {t('ui.signIn.submit')}
          </Button>
          {passkey ? (
            <>
              <p className={styles.or}>{t('ui.signIn.or')}</p>
              {passkey}
            </>
          ) : null}
        </>
      ) : (
        <>
          {codeAvailable ? (
            <>
              <Input
                label={t('ui.signIn.code')}
                description={t('ui.signIn.codeHint')}
                name="code"
                autoComplete="one-time-code"
                inputMode="numeric"
                maxLength={6}
                pattern="[0-9]{6}"
                mono
                value={code}
                onChange={setCode}
                isRequired
                isDisabled={pending}
                autoFocus
              />
              <Button type="submit" variant="primary" loading={pending} fullWidth>
                {t('ui.signIn.verify')}
              </Button>
            </>
          ) : (
            <p className={styles.note}>{t('ui.signIn.passkeyOnly')}</p>
          )}
          {passkey}
          {onBack ? (
            <Button variant="ghost" onPress={onBack} isDisabled={pending} fullWidth>
              {t('ui.signIn.back')}
            </Button>
          ) : null}
        </>
      )}
    </form>
  );
}
