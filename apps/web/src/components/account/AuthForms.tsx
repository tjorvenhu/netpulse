'use client';

import { useState, type FormEvent } from 'react';

import { useMutation } from '@netpulse/api-client/react';
import { useLocale } from '@netpulse/i18n/react';
import { Banner, Button, Input, Link } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { fieldMessage } from './problems';

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

function useKnownErrors() {
  const t = useT();
  return {
    tooShort: t('auth.errors.tooShort'),
    tooLong: t('auth.errors.tooLong'),
    reservedName: t('auth.errors.reservedName'),
    nameNotAllowed: t('auth.errors.nameNotAllowed'),
  };
}

/** Registration: name, email, password. The account stays inactive until the address is confirmed. */
export function RegisterForm() {
  const t = useT();
  const locale = useLocale();
  const known = useKnownErrors();
  const [name, setName] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [checked, setChecked] = useState(false);
  const register = useMutation(
    (api, body: { display_name: string; email: string; password: string }) =>
      api.public.auth.register({ ...body, locale }),
  );
  const [done, setDone] = useState(false);

  if (done) {
    return (
      <div className={styles.narrow}>
        <Banner tone="ok" title={t('auth.register.doneTitle')}>
          {t('auth.register.doneText')}
        </Banner>
        <p className={styles.links}>
          <Link href="/login">{t('auth.register.toSignIn')}</Link>
        </p>
      </div>
    );
  }

  const localErrors = {
    name: name.trim() === '' ? t('auth.errors.required') : undefined,
    email: !EMAIL.test(email.trim()) ? t('auth.errors.email') : undefined,
    password:
      password.length < 10 ? known.tooShort : password.length > 128 ? known.tooLong : undefined,
  };

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setChecked(true);
    if (register.isPending || localErrors.name || localErrors.email || localErrors.password) return;
    const result = await register.run({ display_name: name.trim(), email: email.trim(), password });
    if (result) setDone(true);
  };

  const shown = (field: 'name' | 'email' | 'password', apiField: string) =>
    (checked ? localErrors[field] : undefined) ?? fieldMessage(register.error, apiField, known);
  const general =
    register.error && Object.keys(register.error.fieldErrors).length === 0
      ? (register.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <form className={styles.narrow} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <Input
        label={t('auth.register.name')}
        description={t('auth.register.nameHint')}
        value={name}
        onChange={setName}
        autoComplete="name"
        maxLength={80}
        isRequired
        errorMessage={shown('name', 'display_name')}
      />
      <Input
        label={t('auth.register.email')}
        type="email"
        value={email}
        onChange={setEmail}
        autoComplete="email"
        isRequired
        errorMessage={shown('email', 'email')}
      />
      <Input
        label={t('auth.register.password')}
        description={t('auth.register.passwordHint')}
        type="password"
        value={password}
        onChange={setPassword}
        autoComplete="new-password"
        maxLength={128}
        isRequired
        errorMessage={shown('password', 'password')}
      />
      <p className={styles.quiet}>
        {t('auth.register.privacy')} <Link href="/privacy">{t('auth.register.privacyLink')}</Link>
      </p>
      <div className={styles.actions}>
        <Button type="submit" variant="primary" loading={register.isPending}>
          {t('auth.register.submit')}
        </Button>
      </div>
      <p className={styles.links}>
        <span>
          {t('auth.register.haveAccount')} <Link href="/login">{t('auth.signIn.title')}</Link>
        </span>
      </p>
    </form>
  );
}

/**
 * Confirms the address with the token from the mail. It waits for a press: mail scanners open
 * links on their own, and a GET must not use up the token.
 */
export function VerifyEmailForm({ token }: { token: string | null }) {
  const t = useT();
  const verify = useMutation((api, value: string) => api.public.auth.verifyEmail(value));
  const [done, setDone] = useState(false);

  if (!token) return <Banner tone="warn">{t('auth.verify.missingToken')}</Banner>;
  if (done) {
    return (
      <div className={styles.narrow}>
        <Banner tone="ok" title={t('auth.verify.doneTitle')}>
          {t('auth.verify.doneText')}
        </Banner>
        <p className={styles.links}>
          <Link href="/login">{t('auth.register.toSignIn')}</Link>
        </p>
      </div>
    );
  }
  return (
    <div className={styles.narrow}>
      {verify.error ? (
        <Banner tone="crit">
          {verify.error.problem.detail ?? t('ui.error.generic')} {t('auth.verify.failedHint')}
        </Banner>
      ) : null}
      <div className={styles.actions}>
        <Button
          variant="primary"
          loading={verify.isPending}
          onPress={() => {
            void verify.run(token).then((result) => {
              if (result) setDone(true);
            });
          }}
        >
          {t('auth.verify.submit')}
        </Button>
      </div>
    </div>
  );
}

/**
 * Cancels a requested account deletion with the token of the confirmation mail. Nothing happens
 * on opening the page: a mail scanner that follows the link must not cancel anything.
 */
export function CancelDeletionForm({ token }: { token: string | null }) {
  const t = useT();
  const cancel = useMutation((api, value: string) => api.public.me.cancelDeletion(value));
  const [done, setDone] = useState(false);

  if (!token) {
    return (
      <div className={styles.narrow}>
        <Banner tone="warn">{t('auth.cancelDeletion.missingToken')}</Banner>
        <p className={styles.links}>
          <Link href="/login">{t('auth.register.toSignIn')}</Link>
        </p>
      </div>
    );
  }
  if (done) {
    return (
      <div className={styles.narrow}>
        <Banner tone="ok" title={t('auth.cancelDeletion.doneTitle')}>
          {t('auth.cancelDeletion.doneText')}
        </Banner>
        <p className={styles.links}>
          <Link href="/login">{t('auth.register.toSignIn')}</Link>
        </p>
      </div>
    );
  }
  return (
    <div className={styles.narrow}>
      {cancel.error ? (
        <Banner tone="crit">
          {cancel.error.problem.detail ?? t('ui.error.generic')}{' '}
          {t('auth.cancelDeletion.failedHint')}
        </Banner>
      ) : null}
      <div className={styles.actions}>
        <Button
          variant="primary"
          loading={cancel.isPending}
          onPress={() => {
            void cancel.run(token).then((result) => {
              if (result) setDone(true);
            });
          }}
        >
          {t('auth.cancelDeletion.submit')}
        </Button>
      </div>
      <p className={styles.links}>
        <Link href="/login">{t('auth.register.toSignIn')}</Link>
      </p>
    </div>
  );
}

/** Asks for a reset link. The answer is the same whether the address has an account or not. */
export function ForgotPasswordForm() {
  const t = useT();
  const [email, setEmail] = useState('');
  const [checked, setChecked] = useState(false);
  const [done, setDone] = useState(false);
  const forgot = useMutation((api, value: string) => api.public.auth.passwordForgot(value));

  if (done) {
    return (
      <div className={styles.narrow}>
        <Banner tone="ok" title={t('auth.forgot.doneTitle')}>
          {t('auth.forgot.doneText')}
        </Banner>
        <p className={styles.links}>
          <Link href="/login">{t('auth.register.toSignIn')}</Link>
        </p>
      </div>
    );
  }

  const invalid = !EMAIL.test(email.trim());
  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setChecked(true);
    if (forgot.isPending || invalid) return;
    const result = await forgot.run(email.trim());
    if (result) setDone(true);
  };

  return (
    <form className={styles.narrow} onSubmit={(event) => void submit(event)} noValidate>
      {forgot.error ? (
        <Banner tone="crit">{forgot.error.problem.detail ?? t('ui.error.generic')}</Banner>
      ) : null}
      <Input
        label={t('auth.register.email')}
        type="email"
        value={email}
        onChange={setEmail}
        autoComplete="email"
        isRequired
        errorMessage={
          checked && invalid ? t('auth.errors.email') : fieldMessage(forgot.error, 'email')
        }
      />
      <div className={styles.actions}>
        <Button type="submit" variant="primary" loading={forgot.isPending}>
          {t('auth.forgot.submit')}
        </Button>
      </div>
      <p className={styles.links}>
        <Link href="/login">{t('auth.register.toSignIn')}</Link>
      </p>
    </form>
  );
}

/** Sets a new password with the token from the reset mail. */
export function ResetPasswordForm({ token }: { token: string | null }) {
  const t = useT();
  const known = useKnownErrors();
  const [password, setPassword] = useState('');
  const [repeat, setRepeat] = useState('');
  const [checked, setChecked] = useState(false);
  const [done, setDone] = useState(false);
  const reset = useMutation((api, body: { token: string; new_password: string }) =>
    api.public.auth.passwordReset(body),
  );

  if (!token) {
    return (
      <div className={styles.narrow}>
        <Banner tone="warn">{t('auth.reset.missingToken')}</Banner>
        <p className={styles.links}>
          <Link href="/account/forgot-password">{t('auth.reset.requestNew')}</Link>
        </p>
      </div>
    );
  }
  if (done) {
    return (
      <div className={styles.narrow}>
        <Banner tone="ok" title={t('auth.reset.doneTitle')}>
          {t('auth.reset.doneText')}
        </Banner>
        <p className={styles.links}>
          <Link href="/login">{t('auth.register.toSignIn')}</Link>
        </p>
      </div>
    );
  }

  const passwordError =
    password.length < 10 ? known.tooShort : password.length > 128 ? known.tooLong : undefined;
  const mismatch = repeat !== password;

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setChecked(true);
    if (reset.isPending || passwordError || mismatch) return;
    const result = await reset.run({ token, new_password: password });
    if (result) setDone(true);
  };

  const apiPasswordError = fieldMessage(reset.error, 'new_password', known);
  const general =
    reset.error && !apiPasswordError ? (reset.error.problem.detail ?? t('ui.error.generic')) : null;

  return (
    <form className={styles.narrow} onSubmit={(event) => void submit(event)} noValidate>
      {general ? (
        <Banner tone="crit">
          {general} <Link href="/account/forgot-password">{t('auth.reset.requestNew')}</Link>
        </Banner>
      ) : null}
      <Input
        label={t('auth.reset.password')}
        description={t('auth.register.passwordHint')}
        type="password"
        value={password}
        onChange={setPassword}
        autoComplete="new-password"
        maxLength={128}
        isRequired
        errorMessage={(checked ? passwordError : undefined) ?? apiPasswordError}
      />
      <Input
        label={t('auth.reset.repeat')}
        type="password"
        value={repeat}
        onChange={setRepeat}
        autoComplete="new-password"
        maxLength={128}
        isRequired
        errorMessage={checked && mismatch ? t('auth.reset.mismatch') : undefined}
      />
      <div className={styles.actions}>
        <Button type="submit" variant="primary" loading={reset.isPending}>
          {t('auth.reset.submit')}
        </Button>
      </div>
    </form>
  );
}
