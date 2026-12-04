'use client';

import { BookOpen, PencilLine } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, Report, ReportListParams } from '@netpulse/api-client';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import {
  Button,
  DataTable,
  DefinitionList,
  Drawer,
  FilterBar,
  IconButton,
  Select,
  Tag,
  Textarea,
  TimeAgo,
  useToast,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { FormDialog } from '@/components/work/FormDialog';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './community.module.css';
import { REPORT_KINDS, REPORT_STATUSES, reportTone } from './labels';

type Translate = ReturnType<typeof useT>;

function statusWord(t: Translate, value: string): string {
  return t.dynamic(`community.reports.statusValue.${value}`, undefined, value);
}

function kindWord(t: Translate, value: string): string {
  return t.dynamic(`community.reports.kindValue.${value}`, undefined, value);
}

/** The order of the server without ?sort=: newest reports first. */
const REPORT_DEFAULT_SORT = { id: 'created_at', desc: true };

export interface ReportsViewProps {
  initial: Envelope<Report[]>;
}

/** Opt-out and abuse reports: filter, read in a drawer, set status and resolution. */
export function ReportsView({ initial }: ReportsViewProps) {
  const t = useT();
  const canWrite = useCan('reports.write');

  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const [q, setQ] = useState('');
  const params = useMemo(
    () => ({
      status: filters.status?.length ? filters.status : undefined,
      kind: filters.kind?.length ? filters.kind : undefined,
      q: q || undefined,
    }),
    [filters, q],
  );
  const { table, list } = useListTable(
    'admin/reports',
    (api, request, signal) =>
      api.admin.reports.list({ ...params, ...request, sort: request.sort as ReportListParams['sort'] }, { signal }),
    { initial, params, defaultSort: REPORT_DEFAULT_SORT },
  );
  const { update } = list;

  const [readId, setReadId] = useState<string | null>(null);
  const [editing, setEditing] = useState<Report | null>(null);
  const reading = table.rows.find((row) => row.id === readId) ?? null;

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('community.reports.status'),
        options: REPORT_STATUSES.map((id) => ({ id, label: statusWord(t, id) })),
      },
      {
        id: 'kind',
        label: t('community.reports.kind'),
        options: REPORT_KINDS.map((id) => ({ id, label: kindWord(t, id) })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<Report>[]>(
    () => [
      {
        id: 'created_at',
        sortable: true,
        header: t('community.reports.received'),
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 130,
      },
      { id: 'kind', sortable: true, header: t('community.reports.kind'), cell: (row) => <Tag>{kindWord(t, row.kind)}</Tag>, width: 140 },
      {
        id: 'status',
        sortable: true,
        header: t('community.reports.status'),
        cell: (row) => <Tag tone={reportTone(row.status)}>{statusWord(t, row.status)}</Tag>,
        width: 130,
      },
      { id: 'subject', sortable: true, header: t('community.reports.subject'), accessor: (row) => row.subject, width: 240 },
      { id: 'contact', sortable: true, header: t('community.reports.contact'), accessor: (row) => row.contact, mono: true, width: 220 },
      {
        id: 'handler',
        header: t('community.reports.handler'),
        cell: (row) => row.handler_name ?? <span className={styles.quiet}>{t('community.reports.nobody')}</span>,
        width: 160,
      },
      {
        id: 'actions',
        header: t('work.actions'),
        hideable: false,
        resizable: false,
        width: canWrite ? 96 : 56,
        cell: (row) => (
          <span className={workStyles.cellActions}>
            <IconButton label={t('community.reports.read')} size="sm" onPress={() => setReadId(row.id)}>
              <BookOpen />
            </IconButton>
            {canWrite ? (
              <IconButton label={t('community.reports.edit')} size="sm" onPress={() => setEditing(row)}>
                <PencilLine />
              </IconButton>
            ) : null}
          </span>
        ),
      },
    ],
    [t, canWrite],
  );

  return (
    <>
      <DataTable
        {...table}
        aria-label={t('community.reports.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.reports"
        onRowAction={(row) => setReadId(row.id)}
        emptyTitle={t('community.reports.empty')}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={setFilters}
            search={q}
            onSearchChange={setQ}
            searchPlaceholder={t('community.reports.search')}
          />
        }
      />

      <Drawer
        isOpen={reading !== null}
        onOpenChange={(open) => {
          if (!open) setReadId(null);
        }}
        title={reading?.subject ?? ''}
        size="md"
        footer={
          reading && canWrite ? (
            <Button
              iconStart={<PencilLine />}
              onPress={() => {
                setReadId(null);
                setEditing(reading);
              }}
            >
              {t('community.reports.edit')}
            </Button>
          ) : undefined
        }
      >
        {reading ? <ReportDetails report={reading} /> : null}
      </Drawer>

      {canWrite && editing ? (
        <ReportEditDialog
          key={editing.id}
          report={editing}
          onClose={() => setEditing(null)}
          onSaved={(saved) => update((rows) => rows.map((row) => (row.id === saved.id ? saved : row)))}
        />
      ) : null}
    </>
  );
}

function ReportDetails({ report }: { report: Report }) {
  const t = useT();
  const nobody = <span className={styles.quiet}>{t('community.reports.nobody')}</span>;
  return (
    <DefinitionList
      variant="stacked"
      items={[
        { id: 'kind', term: t('community.reports.kind'), value: kindWord(t, report.kind) },
        {
          id: 'status',
          term: t('community.reports.status'),
          value: <Tag tone={reportTone(report.status)}>{statusWord(t, report.status)}</Tag>,
        },
        { id: 'contact', term: t('community.reports.contact'), value: <span className={styles.mono}>{report.contact}</span> },
        { id: 'received', term: t('community.reports.received'), value: <TimeAgo at={report.created_at} /> },
        { id: 'updated', term: t('community.reports.updated'), value: <TimeAgo at={report.updated_at} /> },
        { id: 'handler', term: t('community.reports.handler'), value: report.handler_name ?? nobody },
        { id: 'message', term: t('community.reports.message'), value: <p className={styles.message}>{report.message}</p> },
        {
          id: 'resolution',
          term: t('community.reports.resolution'),
          value: report.resolution ? (
            <p className={styles.message}>{report.resolution}</p>
          ) : (
            <span className={styles.quiet}>{t('community.reports.noResolution')}</span>
          ),
        },
      ]}
    />
  );
}

interface ReportEditDialogProps {
  report: Report;
  onClose: () => void;
  onSaved: (report: Report) => void;
}

function ReportEditDialog({ report, onClose, onSaved }: ReportEditDialogProps) {
  const t = useT();
  const client = useApiClient();
  const toast = useToast();
  const [status, setStatus] = useState(report.status);
  const [resolution, setResolution] = useState(report.resolution);
  const closing = status === 'resolved' || status === 'rejected';
  const missing = closing && resolution.trim() === '';

  const save = async () => {
    const saved = await client.admin.reports.update(report.id, { status, resolution: resolution.trim() });
    onSaved(saved.data);
    toast.ok(t('community.reports.saved'));
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('community.reports.editTitle')}
      description={report.subject}
      submitLabel={t('common.save')}
      onSubmit={save}
      canSubmit={!missing}
    >
      {(errors) => (
        <>
          <Select
            label={t('community.reports.status')}
            items={REPORT_STATUSES.map((id) => ({ id, label: statusWord(t, id) }))}
            selectedKey={status}
            onSelectionChange={setStatus}
            errorMessage={errors.status}
            fullWidth
          />
          <Textarea
            label={t('community.reports.resolution')}
            description={t('community.reports.resolutionHint')}
            value={resolution}
            onChange={setResolution}
            rows={5}
            maxLength={5000}
            isRequired={closing}
            errorMessage={errors.resolution ?? (missing ? t('community.reports.resolutionRequired') : undefined)}
          />
        </>
      )}
    </FormDialog>
  );
}
