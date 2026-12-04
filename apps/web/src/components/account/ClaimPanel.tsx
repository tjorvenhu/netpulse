'use client';

import { useRouter } from 'next/navigation';

import { toast } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { ClaimForm } from './ClaimForm';

/** The claim form on its own page. After the claim the node opens. */
export function ClaimPanel({ code }: { code: string | undefined }) {
  const t = useT();
  const router = useRouter();
  return (
    <div className={styles.narrow}>
      <ClaimForm
        initialCode={code}
        onClaimed={(node) => {
          toast.ok(t('account.claim.done', { name: node.display_name || node.name }));
          router.push(`/account/nodes/${encodeURIComponent(node.id)}`);
        }}
      />
      <div className={styles.block}>
        <h2 className={styles.subhead}>{t('account.claim.whereTitle')}</h2>
        <p className={styles.text}>{t('account.claim.whereText')}</p>
      </div>
    </div>
  );
}
