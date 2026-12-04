'use client';

import { Download, RotateCcw, Search } from 'lucide-react';
import { useState, type FormEvent } from 'react';

import type {
  AdminMeasurementListParams,
  Envelope,
  MeasurementRow,
  MeasurementType,
} from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  Button,
  DataTable,
  downloadText,
  Input,
  PageHeader,
  Panel,
  Select,
  toCsv,
  useToast,
} from '@netpulse/ui';

import { fromLocalInput, numberOrNull, splitList } from '@/components/ops/form';
import opsStyles from '@/components/ops/ops.module.css';
import { LIMITS, MEASUREMENT_TYPES, PAGE_SIZE } from '@/components/ops/planning/constants';
import { useMeasurementColumns } from '@/components/ops/planning/measurement-columns';
import {
  loadAnyTarget,
  loadNodes,
  SinglePicker,
  type Picked,
} from '@/components/ops/planning/pickers';
import { useT } from '@/i18n/client';

const ANY = 'any';

interface Criteria {
  from: string;
  to: string;
  node: Picked | null;
  target: Picked | null;
  type: string;
  outcome: string;
  ip: string;
  country: string;
  asn: string;
  errorClass: string;
}

const EMPTY: Criteria = {
  from: '',
  to: '',
  node: null,
  target: null,
  type: ANY,
  outcome: ANY,
  ip: ANY,
  country: '',
  asn: '',
  errorClass: '',
};

const NO_PARAMS: AdminMeasurementListParams = {};

export function ResultsView({ initial }: { initial: Envelope<MeasurementRow[]> }) {
  const t = useT();
  const toast = useToast();
  const [criteria, setCriteria] = useState<Criteria>(EMPTY);
  const [params, setParams] = useState<AdminMeasurementListParams>(NO_PARAMS);
  const [windowError, setWindowError] = useState<string | null>(null);

  const { table, list } = useListTable(
    'admin/results',
    (client, request, signal) =>
      client.admin.measurements.list({ ...params, ...request }, { signal }),
    { initial, params, pageSize: PAGE_SIZE },
  );
  const columns = useMeasurementColumns(true);

  const set = <K extends keyof Criteria>(key: K, value: Criteria[K]) =>
    setCriteria((current) => ({ ...current, [key]: value }));

  const search = (event?: FormEvent) => {
    event?.preventDefault();
    setWindowError(null);
    const from = fromLocalInput(criteria.from);
    const to = fromLocalInput(criteria.to);
    const end = to ? Date.parse(to) : Date.now();
    const start = from ? Date.parse(from) : end - 3_600_000;
    if (start >= end) {
      setWindowError(t('opsPlanning.results.windowOrder'));
      return;
    }
    if (end - start > LIMITS.maxResultWindowMs) {
      setWindowError(t('opsPlanning.results.windowTooLong'));
      return;
    }
    const asns = splitList(criteria.asn)
      .map((value) => numberOrNull(value.replace(/^AS/i, '')))
      .filter((value): value is number => value !== null);
    const countries = splitList(criteria.country).map((code) => code.toUpperCase());
    const errors = splitList(criteria.errorClass);
    setParams({
      from: from ?? undefined,
      to: to ?? undefined,
      node: criteria.node?.id,
      target: criteria.target?.id,
      type: criteria.type === ANY ? undefined : (criteria.type as MeasurementType),
      success: criteria.outcome === ANY ? undefined : criteria.outcome === 'true',
      ip_version: criteria.ip === '4' ? 4 : criteria.ip === '6' ? 6 : undefined,
      country: countries.length > 0 ? countries : undefined,
      asn: asns.length > 0 ? asns : undefined,
      error_class: errors.length > 0 ? errors : undefined,
    });
  };

  const reset = () => {
    setCriteria(EMPTY);
    setWindowError(null);
    setParams(NO_PARAMS);
  };

  const exportCsv = () => {
    const text = toCsv(
      columns.map((column) => ({
        id: column.id,
        header: typeof column.header === 'string' ? column.header : column.id,
        value: (row: MeasurementRow) => column.accessor?.(row),
      })),
      list.rows,
    );
    downloadText(
      `results-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')}.csv`,
      text,
    );
    toast.ok(t('opsPlanning.results.exported'));
  };

  const anyItem = { id: ANY, label: t('opsPlanning.results.any') };

  return (
    <>
      <PageHeader
        title={t('routes.results.title')}
        description={t('routes.results.description')}
        demo={list.meta?.demo}
        actions={
          <Button iconStart={<Download />} isDisabled={list.rows.length === 0} onPress={exportCsv}>
            {t('opsPlanning.results.export')}
          </Button>
        }
      />
      <Panel title={t('opsPlanning.results.criteria')} level={2}>
        <form className={opsStyles.form} onSubmit={search} noValidate>
          <div className={opsStyles.grid}>
            <Input
              label={t('opsPlanning.results.from')}
              type="datetime-local"
              value={criteria.from}
              onChange={(value) => set('from', value)}
              description={t('opsPlanning.results.windowHint')}
              errorMessage={windowError ?? undefined}
            />
            <Input
              label={t('opsPlanning.results.to')}
              type="datetime-local"
              value={criteria.to}
              onChange={(value) => set('to', value)}
            />
            <SinglePicker
              label={t('opsPlanning.results.node')}
              placeholder={t('opsPlanning.results.nodePlaceholder')}
              load={loadNodes}
              value={criteria.node}
              onChange={(value) => set('node', value)}
            />
            <SinglePicker
              label={t('opsPlanning.results.target')}
              placeholder={t('opsPlanning.results.targetPlaceholder')}
              load={loadAnyTarget}
              value={criteria.target}
              onChange={(value) => set('target', value)}
            />
            <Select
              label={t('opsPlanning.results.type')}
              items={[
                anyItem,
                ...MEASUREMENT_TYPES.map((type) => ({
                  id: type,
                  label: t(`opsPlanning.type.${type}`),
                })),
              ]}
              selectedKey={criteria.type}
              onSelectionChange={(key) => set('type', key)}
            />
            <Select
              label={t('opsPlanning.results.outcome')}
              items={[
                anyItem,
                { id: 'true', label: t('opsPlanning.measurements.outcome.ok') },
                { id: 'false', label: t('opsPlanning.measurements.outcome.failed') },
              ]}
              selectedKey={criteria.outcome}
              onSelectionChange={(key) => set('outcome', key)}
            />
            <Select
              label={t('opsPlanning.results.ipVersion')}
              items={[
                anyItem,
                { id: '4', label: t('opsPlanning.ipVersion.v4') },
                { id: '6', label: t('opsPlanning.ipVersion.v6') },
              ]}
              selectedKey={criteria.ip}
              onSelectionChange={(key) => set('ip', key)}
            />
            <Input
              label={t('opsPlanning.results.country')}
              value={criteria.country}
              onChange={(value) => set('country', value)}
              description={t('opsPlanning.results.countryHint')}
            />
            <Input
              label={t('opsPlanning.results.asn')}
              value={criteria.asn}
              onChange={(value) => set('asn', value)}
              inputMode="numeric"
            />
            <Input
              label={t('opsPlanning.results.errorClass')}
              value={criteria.errorClass}
              onChange={(value) => set('errorClass', value)}
              mono
            />
          </div>
          <div className={opsStyles.actions}>
            <Button type="submit" variant="primary" iconStart={<Search />}>
              {t('opsPlanning.results.search')}
            </Button>
            <Button variant="ghost" iconStart={<RotateCcw />} onPress={reset}>
              {t('opsPlanning.results.reset')}
            </Button>
          </div>
        </form>
      </Panel>
      <DataTable
        {...table}
        aria-label={t('opsPlanning.measurements.tableLabel')}
        columns={columns}
        getRowId={(row) => row.result_id}
        storageKey="admin.results"
        emptyTitle={t('opsPlanning.results.emptyTitle')}
        emptyDescription={t('opsPlanning.results.emptyText')}
      />
    </>
  );
}
