'use client';

import { CircleCheck, CircleDashed, CircleDot, CircleQuestionMark, CircleSlash, Eye, Globe, Lock } from 'lucide-react';
import { useCallback, type ReactNode } from 'react';

import { ApiError, type Meta, type Problem, type Severity } from '@netpulse/api-client';
import { SeverityTag, Tag } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './intel.module.css';
import { isClosed, SEVERITIES } from './statuses';

export { CATEGORIES, IMPACTS, INCIDENT_STATUSES, isClosed, OPEN_STATUSES, SEVERITIES } from './statuses';

/** Status of an incident as word and shape: open, resolved and false positive differ in form. */
export function IncidentStatusText({ status }: { status: string }) {
  const t = useT();
  const Icon =
    status === 'resolved' ? CircleCheck : status === 'false_positive' ? CircleSlash : status === 'suspected' ? CircleDashed : CircleDot;
  return (
    <span className={styles.status} data-closed={isClosed(status) || undefined}>
      <Icon aria-hidden size={14} />
      {t.dynamic(`state.incident.${status}`, undefined, status)}
    </span>
  );
}

/** Public or internal, with a globe or a lock. */
export function VisibilityTag({ visibility }: { visibility: string }) {
  const t = useT();
  const isPublic = visibility === 'public';
  return (
    <Tag size="sm" tone={isPublic ? 'info' : 'neutral'}>
      <span className={styles.tagInner}>
        {isPublic ? <Globe aria-hidden size={12} /> : <Lock aria-hidden size={12} />}
        {t.dynamic(`intel.visibility.${visibility}`, undefined, visibility)}
      </span>
    </Tag>
  );
}

/** Observation, hypothesis or confirmed: each with its own icon and word, never only a color. */
export function ClassificationTag({ classification }: { classification: string }) {
  const t = useT();
  const Icon = classification === 'confirmed' ? CircleCheck : classification === 'hypothesis' ? CircleQuestionMark : Eye;
  const tone = classification === 'confirmed' ? 'accent' : classification === 'hypothesis' ? 'warn' : 'neutral';
  return (
    <Tag size="sm" tone={tone}>
      <span className={styles.tagInner}>
        <Icon aria-hidden size={12} />
        {t.dynamic(`intel.incident.classification.${classification}`, undefined, classification)}
      </span>
    </Tag>
  );
}

/** A word of the API vocabulary in the namespace, or the raw value when the word is unknown. */
export function useWord() {
  const t = useT();
  return useCallback(
    (namespace: string, value: string | null | undefined): string =>
      value ? t.dynamic(`${namespace}.${value}`, undefined, value) : '',
    [t],
  );
}

/** A validation problem raised in the browser, for FormDialog: it shows the banner and the field errors. */
export function formProblem(errors: { field: string; message: string }[], detail: string): ApiError {
  return new ApiError({ type: 'about:blank', title: detail, status: 400, code: 'validation', detail, errors });
}

/** The first value of a single-choice filter as a boolean, or undefined. */
export function boolFilter(values: string[] | undefined): boolean | undefined {
  const value = values?.[0];
  return value === 'true' ? true : value === 'false' ? false : undefined;
}

/** A labelled column of short facts, for the head of the detail page. */
export function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className={styles.fact}>
      <span className={styles.factLabel}>{label}</span>
      <span className={styles.factValue}>{children}</span>
    </div>
  );
}

/** The severity tag for a value of the API, or the plain word when the value is not a known severity. */
export function SeverityLabel({ severity }: { severity: string }) {
  if ((SEVERITIES as string[]).includes(severity)) return <SeverityTag severity={severity as Severity} />;
  return <span>{severity}</span>;
}

/**
 * Why a list shows nothing: the error of the last request in the browser, or the problem of the
 * server render until the browser has an answer of its own.
 */
export function listFailure(
  list: { rows: unknown[]; isLoading: boolean; error: ApiError | undefined; meta: Meta | undefined },
  problem: Problem | undefined,
): Problem | undefined {
  if (list.rows.length > 0 || list.isLoading) return undefined;
  return list.error?.problem ?? (list.meta ? undefined : problem);
}
