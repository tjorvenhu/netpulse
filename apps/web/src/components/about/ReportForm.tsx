'use client';

import { useState, type FormEvent } from 'react';

import type { ReportCreate, ReportReceipt } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { Banner, Button, Input, RadioGroup, Textarea } from '@netpulse/ui';

import { fieldMessage } from '@/components/account/problems';
import { useT } from '@/i18n/client';

import styles from './report.module.css';

export const REPORT_KINDS = ['opt_out', 'abuse', 'data_removal', 'other'] as const;
export type ReportKind = (typeof REPORT_KINDS)[number];

/** Limits of backend/internal/publicapi/account/reports.go. */
const MAX_CONTACT = 200;
const MAX_SUBJECT = 300;
const MAX_MESSAGE = 5000;

/** The form for POST /api/v1/reports. The server checks everything again and names the fields. */
export function ReportForm({ initialKind }: { initialKind: ReportKind }) {
  const t = useT();
  const [kind, setKind] = useState<ReportKind>(initialKind);
  const [subject, setSubject] = useState('');
  const [contact, setContact] = useState('');
  const [message, setMessage] = useState('');
  const [missing, setMissing] = useState(false);
  const [receipt, setReceipt] = useState<{ data: ReportReceipt; demo: boolean } | null>(null);
  const send = useMutation((api, body: ReportCreate) => api.public.reports.create(body));

  if (receipt) {
    return (
      <div className={styles.form}>
        <Banner tone="ok" title={t('report.doneTitle')}>
          {t('report.doneText')}
        </Banner>
        {receipt.demo ? <Banner tone="info">{t('report.demoDone')}</Banner> : null}
        <p className={styles.reference}>
          {t('report.reference')} <span className="np-mono">{receipt.data.id}</span>
        </p>
        <div className={styles.actions}>
          <Button
            variant="secondary"
            onPress={() => {
              setReceipt(null);
              setSubject('');
              setMessage('');
            }}
          >
            {t('report.another')}
          </Button>
        </div>
      </div>
    );
  }

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (send.isPending) return;
    if (subject.trim() === '' && message.trim() === '') {
      setMissing(true);
      return;
    }
    setMissing(false);
    const result = await send.run({
      kind,
      subject: subject.trim(),
      contact: contact.trim(),
      message: message.trim(),
    });
    if (result) setReceipt({ data: result.data, demo: result.meta.demo === true });
  };

  const error = send.error;
  const subjectError = fieldMessage(error, 'subject');
  const contactError = fieldMessage(error, 'contact');
  const messageError = missing ? t('report.needSubject') : fieldMessage(error, 'message');
  const kindError = fieldMessage(error, 'kind');
  const retryAfter = error?.problem.retry_after_sec;
  const general = !error
    ? null
    : error.code === 'rate_limited'
      ? retryAfter !== undefined && retryAfter > 0
        ? t('report.rateLimitedIn', { minutes: Math.max(1, Math.ceil(retryAfter / 60)) })
        : t('report.rateLimited')
      : !subjectError && !contactError && !messageError && !kindError
        ? (error.problem.detail ?? t('ui.error.generic'))
        : null;

  return (
    <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <RadioGroup<ReportKind>
        label={t('report.kind')}
        value={kind}
        onChange={setKind}
        isRequired
        errorMessage={kindError}
        options={REPORT_KINDS.map((id) => ({
          id,
          label: t(`report.kinds.${id}`),
          description: t(`report.kindHints.${id}`),
        }))}
      />
      <Input
        label={t('report.subject')}
        description={t('report.subjectHint')}
        value={subject}
        onChange={(value) => {
          setSubject(value);
          if (missing) setMissing(false);
        }}
        maxLength={MAX_SUBJECT}
        mono
        errorMessage={subjectError}
      />
      <Input
        label={t('report.contact')}
        description={t('report.contactHint')}
        value={contact}
        onChange={setContact}
        autoComplete="email"
        maxLength={MAX_CONTACT}
        errorMessage={contactError}
      />
      <Textarea
        label={t('report.message')}
        description={t('report.messageHint')}
        value={message}
        onChange={(value) => {
          setMessage(value);
          if (missing) setMissing(false);
        }}
        rows={6}
        maxLength={MAX_MESSAGE}
        errorMessage={messageError}
      />
      <p className={styles.note}>{t('report.privacy')}</p>
      <div className={styles.actions}>
        <Button type="submit" variant="primary" loading={send.isPending}>
          {t('report.submit')}
        </Button>
      </div>
    </form>
  );
}
