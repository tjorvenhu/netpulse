'use client';

import { CircleCheck, CircleDashed, CircleDot } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useState, useSyncExternalStore, type ReactNode } from 'react';

import { passkeysSupported, type MFAStatus } from '@netpulse/api-client';
import { useMutation, useQuery } from '@netpulse/api-client/react';
import { Banner, Button, Logo, SegmentedControl, Skeleton, useToast } from '@netpulse/ui';

import {
  AddPasskeyDialog,
  AppSetup,
  PasswordForm,
  RecoveryCodes,
} from '@/components/accounts/OwnAccount';
import { useT } from '@/i18n/client';

import styles from './setup.module.css';

export interface SetupViewProps {
  brandName: string;
  email: string;
  passwordRequired: boolean;
  factorRequired: boolean;
}

type StepState = 'done' | 'current' | 'waiting';
type Method = 'app' | 'passkey';

const noSubscription = () => () => {};

/**
 * The steps of a first sign-in in their order: a new password (a passkey needs it, and the
 * one-time password should not protect a second factor), then the second factor and its
 * recovery codes. Then the console.
 */
export function SetupView({ brandName, email, passwordRequired, factorRequired }: SetupViewProps) {
  const t = useT();
  const router = useRouter();
  const toast = useToast();
  const [passwordDone, setPasswordDone] = useState(!passwordRequired);
  const [codes, setCodes] = useState<string[] | null>(null);
  const logout = useMutation((client) => client.admin.auth.logout());

  const enter = () => {
    router.replace('/');
    router.refresh();
  };

  const steps: { id: string; title: string; state: StepState; body: ReactNode }[] = [];
  if (passwordRequired) {
    steps.push({
      id: 'password',
      title: t('setup.password.title'),
      state: passwordDone ? 'done' : 'current',
      body: passwordDone ? null : (
        <>
          <p className={styles.text}>{t('setup.password.text')}</p>
          <PasswordForm
            firstSignIn
            onChanged={() => {
              setPasswordDone(true);
              toast.ok(t('setup.password.done'));
              if (!factorRequired) enter();
            }}
          />
        </>
      ),
    });
  }
  if (factorRequired) {
    const waiting = !passwordDone;
    steps.push({
      id: 'factor',
      title: codes ? t('setup.codes.title') : t('setup.factor.title'),
      state: waiting ? 'waiting' : 'current',
      body: waiting ? (
        <p className={styles.quiet}>{t('setup.factor.waiting')}</p>
      ) : codes ? (
        <RecoveryCodes
          codes={codes}
          brandName={brandName}
          instruction={t('setup.codes.text')}
          doneLabel={t('setup.codes.done')}
          onDone={enter}
        />
      ) : (
        <FactorStep
          onDone={(created) => {
            if (created.length > 0) setCodes(created);
            else enter();
          }}
        />
      ),
    });
  }

  return (
    <main id="content" className={styles.page}>
      <div className={styles.card}>
        <Logo name={brandName} suffix={t('shell.suffix')} size="md" />
        <div className={styles.head}>
          <h1 className={styles.title}>{t('setup.title')}</h1>
          <p className={styles.text}>{t('setup.text', { brand: brandName })}</p>
          <p className={styles.quiet}>{t('setup.signedInAs', { email })}</p>
        </div>
        <ol className={styles.steps} aria-label={t('setup.stepsLabel')}>
          {steps.map((step, index) => (
            <li
              key={step.id}
              className={styles.step}
              data-state={step.state}
              aria-current={step.state === 'current' ? 'step' : undefined}
            >
              <StepHead number={index + 1} title={step.title} state={step.state} />
              {step.body ? <div className={styles.body}>{step.body}</div> : null}
            </li>
          ))}
        </ol>
        <div className={styles.foot}>
          <Button
            variant="ghost"
            loading={logout.isPending}
            onPress={() => {
              void logout.run(undefined).then(() => {
                router.replace('/login');
                router.refresh();
              });
            }}
          >
            {t('setup.logout')}
          </Button>
        </div>
      </div>
    </main>
  );
}

const STATE_ICONS = { done: CircleCheck, current: CircleDot, waiting: CircleDashed } as const;

function StepHead({ number, title, state }: { number: number; title: string; state: StepState }) {
  const t = useT();
  const Icon = STATE_ICONS[state];
  const label =
    state === 'done'
      ? t('setup.state.done')
      : state === 'current'
        ? t('setup.state.current')
        : t('setup.state.waiting', { number: number - 1 });
  return (
    <div className={styles.stepHead}>
      <Icon className={styles.stepIcon} aria-hidden="true" />
      <div className={styles.stepTitle}>
        <span className={styles.stepNumber}>{t('setup.step', { number })}</span>
        <h2 className={styles.stepName}>{title}</h2>
      </div>
      <span className={styles.stepState}>{label}</span>
    </div>
  );
}

/** Authenticator app or passkey. A passkey is offered where the browser and the server allow it. */
function FactorStep({ onDone }: { onDone: (codes: string[]) => void }) {
  const t = useT();
  const supported = useSyncExternalStore(noSubscription, passkeysSupported, () => false);
  const factors = useQuery<MFAStatus>('admin/auth/mfa', (client, signal) =>
    client.admin.auth.mfaStatus({ signal }),
  );
  const [method, setMethod] = useState<Method>('app');
  const [adding, setAdding] = useState(false);
  const [unavailable, setUnavailable] = useState<string | null>(null);

  const status = factors.data;
  const site = status?.passkey_site ?? '';
  const passkeyPossible = supported && site !== '';
  const passkeyNote = !status
    ? null
    : site === ''
      ? t('setup.factor.passkeyNoSite')
      : !supported
        ? t('setup.factor.passkeyUnsupported')
        : null;
  const current: Method = passkeyPossible ? method : 'app';

  return (
    <div className={styles.factor}>
      <p className={styles.text}>{t('setup.factor.text')}</p>
      {!status && factors.isLoading ? <Skeleton variant="block" height={36} /> : null}
      {passkeyPossible ? (
        <SegmentedControl<Method>
          aria-label={t('setup.factor.method')}
          options={[
            { id: 'app', label: t('setup.factor.app') },
            { id: 'passkey', label: t('setup.factor.passkey') },
          ]}
          value={current}
          onChange={setMethod}
        />
      ) : null}
      {current === 'app' ? (
        <AppSetup
          intro={<p className={styles.text}>{t('setup.factor.appIntro')}</p>}
          onEnabled={onDone}
        />
      ) : (
        <div className={styles.factor}>
          <p className={styles.text}>{t('setup.factor.passkeyText')}</p>
          {unavailable ? (
            <Banner
              tone="info"
              title={t('security.passkeys.unavailableTitle')}
              onDismiss={() => setUnavailable(null)}
            >
              {unavailable}
            </Banner>
          ) : null}
          <div>
            <Button variant="primary" onPress={() => setAdding(true)}>
              {t('setup.factor.passkeyStart')}
            </Button>
          </div>
          <AddPasskeyDialog
            isOpen={adding}
            onOpenChange={setAdding}
            onUnavailable={setUnavailable}
            onAdded={(registered) => onDone(registered.recovery_codes)}
          />
        </div>
      )}
      {passkeyNote ? <p className={styles.quiet}>{passkeyNote}</p> : null}
    </div>
  );
}
