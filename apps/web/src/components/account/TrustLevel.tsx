'use client';

import type { TrustLevel as TrustLevelValue } from '@netpulse/api-client';
import { DefinitionList } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';

const LEVELS: TrustLevelValue[] = ['pending', 'trusted', 'reduced', 'quarantined', 'revoked'];

/** The trust level as a word, with its meaning as the tooltip. */
export function TrustLevelText({ level }: { level: TrustLevelValue }) {
  const t = useT();
  return <span title={t(`account.trust.level.${level}`)}>{t(`state.trust.${level}`)}</span>;
}

/** What every trust level means, with the level of the node set apart by a word, not a color. */
export function TrustExplanation({ current }: { current?: TrustLevelValue | undefined }) {
  const t = useT();
  return (
    <div className={styles.block}>
      <p className={styles.text}>{t('account.trust.intro')}</p>
      <DefinitionList
        variant="rows"
        dense
        aria-label={t('account.trust.title')}
        items={LEVELS.map((level) => ({
          id: level,
          term:
            level === current ? (
              <strong>
                {t(`state.trust.${level}`)} ({t('account.trust.current')})
              </strong>
            ) : (
              t(`state.trust.${level}`)
            ),
          value: t(`account.trust.level.${level}`),
        }))}
      />
    </div>
  );
}
