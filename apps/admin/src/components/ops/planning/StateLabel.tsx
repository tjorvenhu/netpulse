'use client';

import {
  Archive,
  CircleCheck,
  CircleDashed,
  CircleDot,
  CirclePause,
  CircleSlash,
  CircleX,
  Clock,
  Hourglass,
  Loader,
  type LucideIcon,
} from 'lucide-react';

import { useT } from '@/i18n/client';

import styles from './planning.module.css';

type Tone = 'ok' | 'warn' | 'crit' | 'info' | 'neutral';

const LOOK: Record<string, [LucideIcon, Tone]> = {
  // Plans
  draft: [CircleDashed, 'neutral'],
  active: [CircleDot, 'ok'],
  paused: [CirclePause, 'warn'],
  archived: [Archive, 'neutral'],
  // Jobs
  queued: [Clock, 'info'],
  leased: [Loader, 'info'],
  completed: [CircleCheck, 'ok'],
  failed: [CircleX, 'crit'],
  expired: [Hourglass, 'warn'],
  cancelled: [CircleSlash, 'neutral'],
  // Campaigns
  scheduled: [Clock, 'info'],
  running: [CircleDot, 'ok'],
};

/** A status word with an icon in its tone. The word carries the meaning, the color only helps. */
function Label({ status, text }: { status: string; text: string }) {
  const [Icon, tone] = LOOK[status] ?? [CircleDashed, 'neutral'];
  return (
    <span className={styles.state} data-tone={tone}>
      <Icon aria-hidden="true" className={styles.stateIcon} />
      <span>{text}</span>
    </span>
  );
}

const PLAN = ['draft', 'active', 'paused', 'archived'] as const;
const JOB = ['queued', 'leased', 'completed', 'failed', 'expired', 'cancelled'] as const;
const CAMPAIGN = ['scheduled', 'running', 'paused', 'completed', 'cancelled', 'expired'] as const;

function known<T extends string>(list: readonly T[], value: string): value is T {
  return (list as readonly string[]).includes(value);
}

export function PlanStatusLabel({ status }: { status: string }) {
  const t = useT();
  return (
    <Label status={status} text={known(PLAN, status) ? t(`state.planStatus.${status}`) : status} />
  );
}

export function JobStatusLabel({ status }: { status: string }) {
  const t = useT();
  return (
    <Label
      status={status}
      text={known(JOB, status) ? t(`opsPlanning.jobs.status.${status}`) : status}
    />
  );
}

export function CampaignStatusLabel({ status }: { status: string }) {
  const t = useT();
  return (
    <Label
      status={status}
      text={known(CAMPAIGN, status) ? t(`opsPlanning.campaigns.status.${status}`) : status}
    />
  );
}

/** Success or failure of a single result, with icon and word. */
export function OutcomeLabel({ success }: { success: boolean }) {
  const t = useT();
  return (
    <Label
      status={success ? 'completed' : 'failed'}
      text={
        success
          ? t('opsPlanning.measurements.outcome.ok')
          : t('opsPlanning.measurements.outcome.failed')
      }
    />
  );
}
