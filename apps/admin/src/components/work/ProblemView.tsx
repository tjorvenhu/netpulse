'use client';

import type { Problem } from '@netpulse/api-client';
import { EmptyState, ErrorState } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export interface ProblemViewProps {
  problem: Problem;
  onRetry?: (() => void) | undefined;
  compact?: boolean;
}

/**
 * A failed request in place of its content. A 503 is not an error of the page: the component
 * behind the route is not connected. It is said as "not available", with the words of the
 * server, and without a retry that would only fail again.
 */
export function ProblemView({ problem, onRetry, compact }: ProblemViewProps) {
  const t = useT();
  if (problem.status === 503 || problem.code === 'unavailable') {
    return (
      <EmptyState
        title={t('work.unavailableTitle')}
        description={problem.detail || t('work.unavailableText')}
        {...(compact ? { compact } : {})}
      />
    );
  }
  return <ErrorState problem={problem} onRetry={onRetry} {...(compact ? { compact } : {})} />;
}
