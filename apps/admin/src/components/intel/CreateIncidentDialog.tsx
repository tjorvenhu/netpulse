'use client';

import { useState } from 'react';

import type { AdminIncident } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Input, Select, Switch, Textarea, useToast } from '@netpulse/ui';

import { FormDialog } from '@/components/work/FormDialog';
import { parseAsnList, parseCountryList, parseList, parseNumber, parseTime } from '@/components/work/forms';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import { CATEGORIES, formProblem, IMPACTS, OPEN_STATUSES, SEVERITIES } from './shared';

export interface CreateIncidentDialogProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: (incident: AdminIncident) => void;
}

const EMPTY = {
  title: '',
  summary: '',
  category: 'service_outage',
  severity: 'minor',
  impact: 'unknown',
  status: 'investigating',
  confidence: '',
  started: '',
  countries: '',
  asns: '',
  providers: '',
  message: '',
  isPublic: false,
};

/** POST /incidents: an incident an operator opens by hand. Mount with a new key per opening. */
export function CreateIncidentDialog({ isOpen, onOpenChange, onCreated }: CreateIncidentDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [form, setForm] = useState(EMPTY);
  const set = <K extends keyof typeof EMPTY>(key: K, value: (typeof EMPTY)[K]) =>
    setForm((previous) => ({ ...previous, [key]: value }));

  const submit = async () => {
    const errors: { field: string; message: string }[] = [];
    const title = form.title.trim();
    if (title.length < 3) errors.push({ field: 'title', message: t('work.required') });
    const confidence = form.confidence.trim() === '' ? null : parseNumber(form.confidence, 0, 1);
    if (confidence === null && form.confidence.trim() !== '') {
      errors.push({ field: 'confidence', message: t('work.invalidNumber', { min: 0, max: 1 }) });
    }
    const started = parseTime(form.started);
    if (started === undefined) errors.push({ field: 'started_at', message: t('work.invalidTime') });
    const countries = parseCountryList(form.countries);
    if (countries === null) errors.push({ field: 'affected_countries', message: t('work.invalidList') });
    const asns = parseAsnList(form.asns);
    if (asns === null) errors.push({ field: 'affected_asns', message: t('work.invalidList') });
    if (errors.length > 0) throw formProblem(errors, t('intel.incidents.createFailed'));

    const envelope = await api.admin.incidents.create({
      title,
      summary: form.summary.trim(),
      category: form.category,
      severity: form.severity,
      impact: form.impact,
      status: form.status,
      confidence,
      started_at: started ?? null,
      affected_countries: countries ?? [],
      affected_asns: asns ?? [],
      affected_providers: parseList(form.providers).map((slug) => slug.toLowerCase()),
      affected_targets: [],
      message: form.message.trim(),
      public: form.isPublic,
    });
    toast.ok(t('intel.incidents.created', { id: envelope.data.public_id }));
    onCreated(envelope.data);
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={t('intel.incidents.createTitle')}
      description={t('intel.incidents.createText')}
      submitLabel={t('intel.incidents.createSubmit')}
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
            autoFocus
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
              label={t('intel.incidents.fields.category')}
              items={CATEGORIES.map((id) => ({ id, label: t(`state.category.${id}`) }))}
              selectedKey={form.category}
              onSelectionChange={(key) => set('category', key)}
              errorMessage={errors.category}
              isInvalid={Boolean(errors.category)}
            />
            <Select
              label={t('intel.incidents.fields.status')}
              items={OPEN_STATUSES.map((id) => ({ id, label: t(`state.incident.${id}`) }))}
              selectedKey={form.status}
              onSelectionChange={(key) => set('status', key)}
              errorMessage={errors.status}
              isInvalid={Boolean(errors.status)}
            />
          </div>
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
          </div>
          <div className={workStyles.row}>
            <Input
              label={t('intel.incidents.fields.started')}
              value={form.started}
              onChange={(value) => set('started', value)}
              description={t('work.timeHint')}
              mono
              errorMessage={errors.started_at}
              isInvalid={Boolean(errors.started_at)}
            />
            <Input
              label={t('intel.incidents.fields.confidence')}
              value={form.confidence}
              onChange={(value) => set('confidence', value)}
              description={t('intel.incidents.fields.confidenceHint')}
              inputMode="decimal"
              errorMessage={errors.confidence}
              isInvalid={Boolean(errors.confidence)}
            />
          </div>
          <div className={workStyles.row}>
            <Input
              label={t('intel.incidents.fields.countries')}
              value={form.countries}
              onChange={(value) => set('countries', value)}
              description={t('intel.incidents.fields.countriesHint')}
              errorMessage={errors.affected_countries}
              isInvalid={Boolean(errors.affected_countries)}
            />
            <Input
              label={t('intel.incidents.fields.asns')}
              value={form.asns}
              onChange={(value) => set('asns', value)}
              description={t('intel.incidents.fields.asnsHint')}
              errorMessage={errors.affected_asns}
              isInvalid={Boolean(errors.affected_asns)}
            />
          </div>
          <Input
            label={t('intel.incidents.fields.providers')}
            value={form.providers}
            onChange={(value) => set('providers', value)}
            description={t('intel.incidents.fields.providersHint')}
            errorMessage={errors.affected_providers}
            isInvalid={Boolean(errors.affected_providers)}
          />
          <Textarea
            label={t('intel.incidents.fields.message')}
            value={form.message}
            onChange={(value) => set('message', value)}
            description={t('intel.incidents.fields.messageHint')}
            rows={2}
            maxLength={4000}
            errorMessage={errors.message}
            isInvalid={Boolean(errors.message)}
          />
          <Switch isSelected={form.isPublic} onChange={(value) => set('isPublic', value)}>
            {t('intel.incidents.fields.public')}
          </Switch>
        </>
      )}
    </FormDialog>
  );
}
