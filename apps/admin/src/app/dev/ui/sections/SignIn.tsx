'use client';

import { useState } from 'react';

import type { Problem } from '@netpulse/api-client';
import { SegmentedControl, SignInForm, Switch, toast, type SegmentOption } from '@netpulse/ui';

import { PROBLEM_UNAUTHENTICATED, PROBLEM_UNAVAILABLE } from '../fixtures';
import { Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

type Step = 'credentials' | 'mfa';
type Outcome = 'none' | 'rejected' | 'unavailable';

const STEPS: SegmentOption<Step>[] = [
  { id: 'credentials', label: 'credentials' },
  { id: 'mfa', label: 'mfa' },
];

const OUTCOMES: SegmentOption<Outcome>[] = [
  { id: 'none', label: 'none' },
  { id: 'rejected', label: '401' },
  { id: 'unavailable', label: '503' },
];

const PROBLEMS: Record<Outcome, Problem | null> = {
  none: null,
  rejected: PROBLEM_UNAUTHENTICATED,
  unavailable: PROBLEM_UNAVAILABLE,
};

function SignInFormExample() {
  // The form focuses its first field when it mounts. It is mounted on request, so that opening
  // this page does not move the focus to the end of it.
  const [mounted, setMounted] = useState(false);
  const [step, setStep] = useState<Step>('credentials');
  const [outcome, setOutcome] = useState<Outcome>('none');
  const [pending, setPending] = useState(false);
  const [hint, setHint] = useState(true);

  return (
    <>
      <Variant label="mounted">
        <Switch isSelected={mounted} onChange={setMounted}>
          Mount the form
        </Switch>
      </Variant>
      <Variant label="step">
        <SegmentedControl aria-label="Step of the sign-in form" options={STEPS} value={step} onChange={setStep} />
      </Variant>
      <Variant label="problem">
        <SegmentedControl
          aria-label="Problem of the last attempt"
          options={OUTCOMES}
          value={outcome}
          onChange={setOutcome}
        />
      </Variant>
      <Variant label="pending, hint">
        <Switch isSelected={pending} onChange={setPending}>
          pending
        </Switch>
        <Switch isSelected={hint} onChange={setHint}>
          hint
        </Switch>
      </Variant>
      {mounted ? (
        <Variant label="SignInForm" layout="block">
          <div className={styles.field}>
            <SignInForm
              step={step}
              pending={pending}
              problem={PROBLEMS[outcome]}
              hint={hint ? 'Fixture form. Nothing is sent.' : undefined}
              onCredentials={(email) => {
                toast.show({ title: 'onCredentials', description: email });
                setStep('mfa');
              }}
              onCode={(code) => toast.show({ title: 'onCode', description: code })}
              onBack={() => setStep('credentials')}
            />
          </div>
        </Variant>
      ) : null}
    </>
  );
}

export const signIn: SectionDef = {
  id: 'sign-in',
  title: 'Sign-in',
  examples: [{ name: 'SignInForm', Component: SignInFormExample }],
};
