'use client';

import { Plus, Unlock } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, ReservedHandle } from '@netpulse/api-client';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import { Button, DataTable, FilterBar, Input, Section, Tag, Textarea, useToast, type DataTableColumn } from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { FormDialog } from '@/components/work/FormDialog';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

const HANDLE = /^[a-z0-9][a-z0-9-]{1,28}[a-z0-9]$/;

export interface ReservedHandlesProps {
  initial: Envelope<ReservedHandle[]> | undefined;
}

/** Handles nobody can choose. Entries of the platform stay; own entries can be released. */
export function ReservedHandles({ initial }: ReservedHandlesProps) {
  const t = useT();
  const client = useApiClient();
  const act = useAction();
  const canWrite = useCan('community.write');
  const [q, setQ] = useState('');
  const [adding, setAdding] = useState(false);
  const params = useMemo(() => ({ q: q || undefined }), [q]);
  const { table, list } = useListTable(
    'admin/community/reserved-handles',
    (api, request, signal) => api.admin.community.reservedHandles.list({ ...params, cursor: request.cursor, limit: request.limit }, { signal }),
    { initial, params },
  );
  const { reload } = list;

  const columns = useMemo<DataTableColumn<ReservedHandle>[]>(() => {
    const release = async (entry: ReservedHandle) => {
      const result = await act(() => client.admin.community.reservedHandles.remove(entry.handle), {
        confirm: {
          title: t('community.handles.releaseTitle', { handle: entry.handle }),
          description: t('community.handles.releaseText'),
          confirmLabel: t('community.handles.release'),
          tone: 'danger',
        },
        success: t('community.handles.released'),
        failure: t('community.handles.releaseFailed'),
      });
      if (result.ok) reload();
    };
    return [
      { id: 'handle', header: t('community.handles.handle'), accessor: (row) => row.handle, mono: true, width: 200 },
      {
        id: 'reason',
        header: t('community.handles.reason'),
        accessor: (row) => (row.system ? t.dynamic(`community.handles.systemReason.${row.reason}`, undefined, row.reason) : row.reason),
        width: 320,
      },
      {
        id: 'origin',
        header: t('community.handles.origin'),
        cell: (row) =>
          row.system ? <Tag size="sm">{t('community.handles.system')}</Tag> : <Tag size="sm" tone="accent">{t('community.handles.own')}</Tag>,
        width: 120,
      },
      ...(canWrite
        ? [
            {
              id: 'actions',
              header: t('work.actions'),
              hideable: false,
              resizable: false,
              width: 130,
              cell: (row: ReservedHandle) =>
                row.system ? null : (
                  <span className={workStyles.cellActions}>
                    <Button size="sm" variant="ghost" iconStart={<Unlock />} onPress={() => void release(row)}>
                      {t('community.handles.release')}
                    </Button>
                  </span>
                ),
            } satisfies DataTableColumn<ReservedHandle>,
          ]
        : []),
    ];
  }, [t, canWrite, act, client, reload]);

  return (
    <Section
      title={t('community.handles.title')}
      description={t('community.handles.description')}
      aside={
        canWrite ? (
          <Button size="sm" iconStart={<Plus />} onPress={() => setAdding(true)}>
            {t('community.handles.add')}
          </Button>
        ) : undefined
      }
    >
      <DataTable
        {...table}
        aria-label={t('community.handles.tableLabel')}
        columns={columns}
        getRowId={(row) => row.handle}
        storageKey="admin.community.reserved-handles"
        emptyTitle={t('community.handles.empty')}
        height={360}
        toolbar={<FilterBar filters={[]} value={{}} onChange={() => {}} search={q} onSearchChange={setQ} searchPlaceholder={t('community.handles.search')} />}
      />
      {canWrite && adding ? <AddHandleDialog onClose={() => setAdding(false)} onAdded={reload} /> : null}
    </Section>
  );
}

function AddHandleDialog({ onClose, onAdded }: { onClose: () => void; onAdded: () => void }) {
  const t = useT();
  const client = useApiClient();
  const toast = useToast();
  const [handle, setHandle] = useState('');
  const [reason, setReason] = useState('');
  const normalized = handle.trim().toLowerCase();
  const handleOk = HANDLE.test(normalized) && !normalized.includes('--');

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('community.handles.addTitle')}
      description={t('community.handles.addText')}
      submitLabel={t('community.handles.add')}
      canSubmit={handleOk && reason.trim() !== ''}
      onSubmit={async () => {
        const created = await client.admin.community.reservedHandles.create({ handle: normalized, reason: reason.trim() });
        toast.ok(t('community.handles.added'), created.data.handle);
        onAdded();
      }}
    >
      {(errors) => (
        <>
          <Input
            label={t('community.handles.handle')}
            value={handle}
            onChange={setHandle}
            errorMessage={errors.handle}
            maxLength={30}
            mono
            isRequired
            autoFocus
          />
          <Textarea
            label={t('community.handles.reason')}
            description={t('community.handles.reasonHint')}
            value={reason}
            onChange={setReason}
            rows={2}
            maxLength={200}
            errorMessage={errors.reason}
            isRequired
          />
        </>
      )}
    </FormDialog>
  );
}
