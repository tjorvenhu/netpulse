'use client';

import { useEffect } from 'react';

import { ErrorState } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export default function RouteError({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  const t = useT();
  useEffect(() => {
    console.error(error);
  }, [error]);

  return (
    <div className="np-page">
      <ErrorState
        title={t('errors.errorTitle')}
        description={
          <>
            {t('errors.errorText')}
            {error.digest ? (
              <>
                {' '}
                <span className="np-mono">{t('errors.digest', { digest: error.digest })}</span>
              </>
            ) : null}
          </>
        }
        onRetry={reset}
      />
    </div>
  );
}
