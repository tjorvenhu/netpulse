'use client';

import '@netpulse/ui/styles.css';

import { useEffect } from 'react';

import { ErrorState } from '@netpulse/ui';

import { useT } from '@/i18n/client';

/** Replaces the root layout when it fails itself. No providers are available here. */
export default function GlobalError({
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
    <html lang="en">
      <body>
        <main className="np-page">
          <ErrorState
            title={t('errors.errorTitle')}
            description={t('errors.errorText')}
            onRetry={reset}
          />
        </main>
      </body>
    </html>
  );
}
