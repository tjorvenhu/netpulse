'use client';

import { useRef, useState } from 'react';

import type { AdminIncidentDetail } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Select, Switch, Textarea, Input, useConfirm, useToast } from '@netpulse/ui';

import { FormDialog } from '@/components/work/FormDialog';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import { CATEGORIES, formProblem, IMPACTS, INCIDENT_STATUSES, SEVERITIES } from './shared';

/** Mount each dialog with a new key per opening, so it starts from the current incident. */
interface DialogProps {
  incident: AdminIncidentDetail;
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  /** Called after the change was saved. */
  onDone: () => void;
}

/**
 * FormDialog closes when its action resolves. A cancelled confirmation resolves too, so the
 * dialogs below swallow that one close to keep what the operator typed.
 */
function useKeepOpen(onOpenChange: (open: boolean) => void) {
  const keep = useRef(false);
  return {
    keepOpen: () => {
      keep.current = true;
    },
    changeOpen: (open: boolean) => {
      if (!open && keep.current) {
        keep.current = false;
        return;
      }
      onOpenChange(open);
    },
  };
}

/** PATCH status and message. Closing the incident asks first. */
export function StatusDialog({ incident, isOpen, onOpenChange, onDone }: DialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const confirm = useConfirm();
  const choices = INCIDENT_STATUSES.filter((status) => status !== incident.status);
  const [status, setStatus] = useState<string>(choices[0] ?? '');
  const [message, setMessage] = useState('');
  const [eventPublic, setEventPublic] = useState(incident.public);
  const { keepOpen, changeOpen } = useKeepOpen(onOpenChange);

  const submit = async () => {
    if (status === incident.status || status === '') throw formProblem([{ field: 'status', message: t('intel.incident.sameStatus') }], t('intel.incident.statusFailed'));
    if (status === 'false_positive' || status === 'resolved') {
      const falsePositive = status === 'false_positive';
      const ok = await confirm({
        title: t(falsePositive ? 'intel.incident.confirmFalsePositiveTitle' : 'intel.incident.confirmResolveTitle'),
        description: t(falsePositive ? 'intel.incident.confirmFalsePositiveText' : 'intel.incident.confirmResolveText'),
        confirmLabel: t(falsePositive ? 'intel.incident.confirmFalsePositive' : 'intel.incident.confirmResolve'),
        tone: falsePositive ? 'danger' : 'default',
      });
      if (!ok) {
        keepOpen();
        return;
      }
    }
    await api.admin.incidents.update(incident.id, { status, message: message.trim(), event_public: eventPublic });
    toast.ok(t('intel.incident.statusChanged', { status: t.dynamic(`state.incident.${status}`, undefined, status) }));
    onDone();
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={changeOpen}
      title={t('intel.incident.statusTitle')}
      description={t('intel.incident.statusText')}
      submitLabel={t('intel.incident.actions.status')}
      onSubmit={submit}
      canSubmit={status !== ''}
    >
      {(errors) => (
        <>
          <Select
            label={t('intel.incident.newStatus')}
            items={choices.map((id) => ({ id, label: t(`state.incident.${id}`) }))}
            selectedKey={status}
            onSelectionChange={setStatus}
            errorMessage={errors.status}
            isInvalid={Boolean(errors.status)}
          />
          <Textarea
            label={t('intel.incident.message')}
            value={message}
            onChange={setMessage}
            description={t('intel.incident.messageHint')}
            rows={3}
            maxLength={4000}
            errorMessage={errors.message}
            isInvalid={Boolean(errors.message)}
          />
          <Switch isSelected={eventPublic} onChange={setEventPublic}>
            {t('intel.incident.eventPublicSwitch')}
          </Switch>
        </>
      )}
    </FormDialog>
  );
}

function lines(text: string): string[] {
  return text
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line !== '');
}

function initialForm(incident: AdminIncidentDetail) {
  return {
    title: incident.title,
    summary: incident.summary,
    severity: incident.severity,
    impact: incident.impact,
    category: incident.category,
    observations: incident.analysis.observations.join('\n'),
    hypotheses: incident.analysis.hypotheses.join('\n'),
    cause: incident.analysis.confirmed_cause ?? '',
    isPublic: incident.public,
  };
}

/** PATCH of the texts the public site shows, and of severity, impact, category and visibility. */
export function EditDialog({ incident, isOpen, onOpenChange, onDone }: DialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const confirm = useConfirm();
  const [form, setForm] = useState(() => initialForm(incident));
  const set = <K extends keyof ReturnType<typeof initialForm>>(key: K, value: ReturnType<typeof initialForm>[K]) =>
    setForm((previous) => ({ ...previous, [key]: value }));
  const { keepOpen, changeOpen } = useKeepOpen(onOpenChange);

  const submit = async () => {
    const title = form.title.trim();
    if (title.length < 3) throw formProblem([{ field: 'title', message: t('work.required') }], t('intel.incident.saveFailed'));
    if (form.isPublic && !incident.public) {
      const ok = await confirm({
        title: t('intel.incident.confirmPublishTitle'),
        description: t('intel.incident.confirmPublishText'),
        confirmLabel: t('intel.incident.actions.publish'),
      });
      if (!ok) {
        keepOpen();
        return;
      }
    }
    const cause = form.cause.trim();
    await api.admin.incidents.update(incident.id, {
      title,
      summary: form.summary.trim(),
      severity: form.severity,
      impact: form.impact,
      category: form.category,
      public: form.isPublic,
      analysis: {
        observations: lines(form.observations),
        hypotheses: lines(form.hypotheses),
        confirmed_cause: cause === '' ? null : cause,
        explanation: incident.analysis.explanation,
      },
    });
    toast.ok(t('intel.incident.saved'));
    onDone();
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={changeOpen}
      title={t('intel.incident.editTitle')}
      description={t('intel.incident.editText')}
      submitLabel={t('common.save')}
      onSubmit={submit}
      canSubmit={form.title.trim().length > 0}
      size="lg"
    >
      {(errors) => (
        <>
          <Input
            label={t('intel.incidents.fields.title')}
            value={form.title}
            onChange={(value) => set('title', value)}
            isRequired
            maxLength={200}
            errorMessage={errors.title}
            isInvalid={Boolean(errors.title)}
          />
          <Textarea
            label={t('intel.incidents.fields.summary')}
            value={form.summary}
            onChange={(value) => set('summary', value)}
            rows={3}
            maxLength={4000}
            errorMessage={errors.summary}
            isInvalid={Boolean(errors.summary)}
          />
          <div className={workStyles.row}>
            <Select
              label={t('intel.incidents.fields.severity')}
              items={SEVERITIES.map((id) => ({ id, label: t(`state.severity.${id}`) }))}
              selectedKey={form.severity}
              onSelectionChange={(key) => set('severity', key)}
              errorMessage={errors.severity}
              isInvalid={Boolean(errors.severity)}
            />
            <Select
              label={t('intel.incidents.fields.impact')}
              items={IMPACTS.map((id) => ({ id, label: t(`state.impact.${id}`) }))}
              selectedKey={form.impact}
              onSelectionChange={(key) => set('impact', key)}
              errorMessage={errors.impact}
              isInvalid={Boolean(errors.impact)}
            />
            <Select
              label={t('intel.incidents.fields.category')}
              items={CATEGORIES.map((id) => ({ id, label: t(`state.category.${id}`) }))}
              selectedKey={form.category}
              onSelectionChange={(key) => set('category', key)}
              errorMessage={errors.category}
              isInvalid={Boolean(errors.category)}
            />
          </div>
          <Textarea
            label={t('intel.incident.observations')}
            value={form.observations}
            onChange={(value) => set('observations', value)}
            description={t('intel.incident.linesHint')}
            rows={4}
            errorMessage={errors['analysis.observations']}
            isInvalid={Boolean(errors['analysis.observations'])}
          />
          <Textarea
            label={t('intel.incident.hypotheses')}
            value={form.hypotheses}
            onChange={(value) => set('hypotheses', value)}
            description={`${t('intel.incident.hypothesesText')} ${t('intel.incident.linesHint')}`}
            rows={3}
            errorMessage={errors['analysis.hypotheses']}
            isInvalid={Boolean(errors['analysis.hypotheses'])}
          />
          <Textarea
            label={t('intel.incident.confirmedCause')}
            value={form.cause}
            onChange={(value) => set('cause', value)}
            description={t('intel.incident.confirmedCauseHint')}
            rows={2}
            maxLength={2000}
            errorMessage={errors['analysis.confirmed_cause']}
            isInvalid={Boolean(errors['analysis.confirmed_cause'])}
          />
          <Switch isSelected={form.isPublic} onChange={(value) => set('isPublic', value)}>
            {t('intel.incident.publicSwitch')}
          </Switch>
        </>
      )}
    </FormDialog>
  );
}

/** POST events with kind note. */
export function NoteDialog({ incident, isOpen, onOpenChange, onDone }: DialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [message, setMessage] = useState('');
  const [isPublic, setIsPublic] = useState(false);

  const submit = async () => {
    const text = message.trim();
    if (text === '') throw formProblem([{ field: 'message', message: t('work.required') }], t('intel.incident.noteFailed'));
    await api.admin.incidents.addEvent(incident.id, { kind: 'note', message: text, public: isPublic });
    toast.ok(t('intel.incident.noteAdded'));
    onDone();
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={t('intel.incident.noteTitle')}
      description={t('intel.incident.noteText')}
      submitLabel={t('intel.incident.actions.note')}
      onSubmit={submit}
      canSubmit={message.trim() !== ''}
    >
      {(errors) => (
        <>
          <Textarea
            label={t('work.note')}
            value={message}
            onChange={setMessage}
            rows={4}
            maxLength={4000}
            autoFocus
            isRequired
            errorMessage={errors.message}
            isInvalid={Boolean(errors.message)}
          />
          <Switch isSelected={isPublic} onChange={setIsPublic}>
            {t('intel.incident.notePublic')}
          </Switch>
        </>
      )}
    </FormDialog>
  );
}
