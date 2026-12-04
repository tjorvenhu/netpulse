'use client';

import {
  Ban,
  CircleCheck,
  CircleDashed,
  CircleDot,
  CirclePause,
  CircleX,
  Info,
  OctagonAlert,
  ShieldCheck,
  ShieldOff,
  ShieldQuestionMark,
  ShieldX,
  TriangleAlert,
  type LucideIcon,
} from 'lucide-react';

import { Section } from '@netpulse/ui';

import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './platform.module.css';

type Tone = 'ok' | 'warn' | 'crit' | 'info' | 'muted';

const STATES: Record<string, { icon: LucideIcon; tone: Tone }> = {
  available: { icon: CircleCheck, tone: 'ok' },
  withdrawn: { icon: Ban, tone: 'muted' },
  draft: { icon: CircleDashed, tone: 'muted' },
  running: { icon: CircleDot, tone: 'info' },
  paused: { icon: CirclePause, tone: 'warn' },
  completed: { icon: CircleCheck, tone: 'ok' },
  aborted: { icon: CircleX, tone: 'crit' },
  info: { icon: Info, tone: 'info' },
  warning: { icon: TriangleAlert, tone: 'warn' },
  critical: { icon: OctagonAlert, tone: 'crit' },
  signature_verified: { icon: ShieldCheck, tone: 'ok' },
  signature_unsigned: { icon: ShieldOff, tone: 'warn' },
  signature_invalid: { icon: ShieldX, tone: 'crit' },
  signature_no_key: { icon: ShieldQuestionMark, tone: 'warn' },
  signature_no_artifacts: { icon: CircleDashed, tone: 'muted' },
};

/** A state as icon and word, so it never rests on color alone. */
export function StateLabel({ state, label }: { state: string; label: string }) {
  const entry = STATES[state] ?? { icon: CircleDashed, tone: 'muted' as const };
  const Icon = entry.icon;
  return (
    <span className={styles.state}>
      <Icon className={styles[entry.tone]} aria-hidden="true" />
      {label}
    </span>
  );
}

/** The `notes` of a response: what the server says about gaps in its own answer. */
export function ServerNotes({
  notes,
  level = 3,
}: {
  notes: readonly string[] | null | undefined;
  /** 2 where the notes follow the page title directly. */
  level?: 2 | 3;
}) {
  const t = useT();
  if (!notes || notes.length === 0) return null;
  return (
    <Section title={t('work.notes')} level={level}>
      <ul className={workStyles.notes}>
        {notes.map((note) => (
          <li key={note}>{note}</li>
        ))}
      </ul>
    </Section>
  );
}
