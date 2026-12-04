'use client';

import { useState, type FormEvent } from 'react';

import type { ContributorNode } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { Banner, Button, Input } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';

export interface ClaimFormProps {
  /** Code from the claim link of the agent (/claim?code=...). */
  initialCode?: string | undefined;
  onClaimed: (node: ContributorNode) => void;
}

/** Links a node to the account with the one-time code the agent printed. */
export function ClaimForm({ initialCode, onClaimed }: ClaimFormProps) {
  const t = useT();
  const [code, setCode] = useState(initialCode ?? '');
  const claim = useMutation((api, value: string) => api.public.contributor.nodes.claim(value));

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (claim.isPending || code.trim() === '') return;
    const result = await claim.run(code.trim());
    if (result) onClaimed(result.data);
  };

  // Wrong, used and expired codes get the same answer from the API, on purpose.
  const failed =
    claim.error &&
    (claim.error.status === 400 || claim.error.status === 404 || claim.error.status === 409);

  return (
    <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
      {failed ? <Banner tone="crit">{t('account.claim.failed')}</Banner> : null}
      {claim.error && !failed ? (
        <Banner tone="crit">{claim.error.problem.detail ?? t('ui.error.generic')}</Banner>
      ) : null}
      <Input
        label={t('account.claim.code')}
        description={t('account.claim.codeHint')}
        name="code"
        autoComplete="off"
        mono
        value={code}
        onChange={setCode}
        isRequired
        isDisabled={claim.isPending}
        maxLength={64}
      />
      <p className={styles.quiet}>{t('account.claim.treatLikePassword')}</p>
      <div className={styles.actions}>
        <Button
          type="submit"
          variant="primary"
          loading={claim.isPending}
          isDisabled={code.trim() === ''}
        >
          {t('account.claim.submit')}
        </Button>
      </div>
    </form>
  );
}
