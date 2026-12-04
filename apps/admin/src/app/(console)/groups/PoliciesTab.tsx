'use client';

import { Pencil, Plus, Trash2 } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, NodePolicy, PolicyListParams } from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import {
  Button,
  CodeBlock,
  DataTable,
  DefinitionList,
  Drawer,
  FilterBar,
  Input,
  Select,
  StatusMark,
  Switch,
  Tag,
  Textarea,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import styles from '@/components/ops/ops.module.css';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import local from './groups.module.css';

const ALL = '__all__';

function Enabled({ enabled }: { enabled: boolean }) {
  const t = useT();
  return (
    <span className={styles.actions}>
      <StatusMark state={enabled ? 'operational' : 'unknown'} size="sm" />
      {enabled ? t('opsNodes.policies.on') : t('opsNodes.policies.off')}
    </span>
  );
}

export interface PoliciesTabProps {
  initial: Envelope<NodePolicy[]> | undefined;
  openId: string | null;
}

export function PoliciesTab({ initial, openId }: PoliciesTabProps) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('policies.write');
  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const enabledFilter = filters.enabled?.[0];
  const params = useMemo(
    () => ({
      q: q || undefined,
      enabled: enabledFilter === undefined ? undefined : enabledFilter === 'true',
    }),
    [q, enabledFilter],
  );

  const { table, list } = useListTable(
    'admin/policies',
    (client, request, signal) =>
      client.admin.policies.list(
        { ...params, ...request, sort: request.sort as PolicyListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: { id: 'priority', desc: true } },
  );

  const [selectedId, setSelectedId] = useState<string | null>(openId);
  const inList = list.rows.find((row) => row.id === selectedId);
  const single = useQuery(
    selectedId && !inList ? `admin/policies/${selectedId}` : null,
    (client, signal) => client.admin.policies.get(selectedId ?? '', { signal }),
  );
  const selected = inList ?? single.data ?? null;
  const [form, setForm] = useState<{ policy: NodePolicy | null; key: number } | null>(null);
  const [deleting, setDeleting] = useState<NodePolicy | null>(null);

  const columns = useMemo<DataTableColumn<NodePolicy>[]>(
    () => [
      {
        id: 'name',
        sortable: true,
        header: t('opsNodes.policies.name'),
        accessor: (row) => row.name,
        hideable: false,
        width: 280,
      },
      {
        id: 'group',
        sortable: true,
        header: t('opsNodes.policies.group'),
        accessor: (row) => row.group?.name ?? null,
        cell: (row) =>
          row.group?.name ?? <span className={styles.quiet}>{t('opsNodes.allNodes')}</span>,
        width: 200,
      },
      {
        id: 'priority',
        sortable: true,
        header: t('opsNodes.policies.priority'),
        accessor: (row) => row.priority,
        cell: (row) => <Value value={row.priority} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'enabled',
        sortable: true,
        header: t('opsNodes.policies.enabled'),
        accessor: (row) => (row.enabled ? 1 : 0),
        cell: (row) => <Enabled enabled={row.enabled} />,
        width: 110,
      },
      {
        id: 'nodes',
        header: t('opsNodes.policies.nodes'),
        accessor: (row) => row.nodes,
        cell: (row) => <Value value={row.nodes} unit="integer" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'settings',
        header: t('opsNodes.policies.settings'),
        accessor: (row) => Object.keys(row.settings).join(' '),
        cell: (row) => (
          <span className={styles.tags}>
            {Object.keys(row.settings).map((key) => (
              <Tag key={key} size="sm" mono>
                {key}
              </Tag>
            ))}
          </span>
        ),
        width: 320,
      },
      {
        id: 'updated_at',
        sortable: true,
        header: t('opsNodes.policies.updated'),
        accessor: (row) => row.updated_at,
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 140,
      },
    ],
    [t],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'enabled',
        label: t('opsNodes.policies.enabled'),
        multiple: false,
        options: [
          { id: 'true', label: t('opsNodes.policies.on') },
          { id: 'false', label: t('opsNodes.policies.off') },
        ],
      },
    ],
    [t],
  );
  const filtered = q !== '' || enabledFilter !== undefined;

  return (
    <>
      <DataTable
        {...table}
        aria-label={t('opsNodes.policies.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        onRowAction={(row) => setSelectedId(row.id)}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={setFilters}
            search={q}
            onSearchChange={(next) => setQ(next.trim())}
            searchPlaceholder={t('opsNodes.policies.search')}
          />
        }
        toolbarEnd={
          canWrite ? (
            <Button
              size="sm"
              variant="primary"
              iconStart={<Plus />}
              onPress={() => setForm({ policy: null, key: Date.now() })}
            >
              {t('opsNodes.policies.create')}
            </Button>
          ) : null
        }
        emptyTitle={t('opsNodes.policies.emptyTitle')}
        emptyDescription={
          filtered ? t('opsNodes.policies.emptyFiltered') : t('opsNodes.policies.emptyText')
        }
      />

      <Drawer
        isOpen={selected !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setSelectedId(null);
        }}
        title={selected?.name ?? ''}
        size="md"
        footer={
          selected && canWrite ? (
            <>
              <Button variant="ghost" iconStart={<Trash2 />} onPress={() => setDeleting(selected)}>
                {t('opsNodes.policies.delete')}
              </Button>
              <Button
                variant="primary"
                iconStart={<Pencil />}
                onPress={() => setForm({ policy: selected, key: Date.now() })}
              >
                {t('opsNodes.policies.edit')}
              </Button>
            </>
          ) : undefined
        }
      >
        {selected ? (
          <div className={local.drawerBody}>
            <DefinitionList
              variant="stacked"
              items={[
                {
                  id: 'description',
                  term: t('opsNodes.policies.description'),
                  value: selected.description || (
                    <span className={styles.quiet}>{t('opsNodes.policies.noDescription')}</span>
                  ),
                },
                {
                  id: 'group',
                  term: t('opsNodes.policies.group'),
                  value: selected.group?.name ?? t('opsNodes.allNodes'),
                },
                {
                  id: 'priority',
                  term: t('opsNodes.policies.priority'),
                  value: <Value value={selected.priority} unit="integer" />,
                },
                {
                  id: 'enabled',
                  term: t('opsNodes.policies.enabled'),
                  value: <Enabled enabled={selected.enabled} />,
                },
                {
                  id: 'nodes',
                  term: t('opsNodes.policies.nodes'),
                  value: <Value value={selected.nodes} unit="integer" />,
                },
                {
                  id: 'updated',
                  term: t('opsNodes.policies.updated'),
                  value: <TimeAgo at={selected.updated_at} />,
                },
              ]}
            />
            {Object.keys(selected.settings).length === 0 ? (
              <p className={styles.hint}>{t('opsNodes.policies.noSettings')}</p>
            ) : (
              <CodeBlock
                code={JSON.stringify(selected.settings, null, 2)}
                language="json"
                title={t('opsNodes.policies.settings')}
              />
            )}
          </div>
        ) : null}
      </Drawer>

      {form ? (
        <PolicyForm
          key={form.key}
          policy={form.policy}
          onClose={() => setForm(null)}
          onSaved={(saved) => {
            list.reload();
            setSelectedId(saved.id);
          }}
        />
      ) : null}

      <ActionDialog
        isOpen={deleting !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setDeleting(null);
        }}
        title={t('opsNodes.policies.deleteTitle', { name: deleting?.name ?? '' })}
        description={t('opsNodes.policies.deleteText')}
        confirmLabel={t('common.delete')}
        tone="danger"
        onConfirm={async () => {
          if (!deleting) return;
          await api.admin.policies.remove(deleting.id);
          setSelectedId(null);
          list.reload();
        }}
        successMessage={t('opsNodes.policies.deleted')}
      />
    </>
  );
}

interface PolicyFormProps {
  policy: NodePolicy | null;
  onClose: () => void;
  onSaved: (policy: NodePolicy) => void;
}

function PolicyForm({ policy, onClose, onSaved }: PolicyFormProps) {
  const t = useT();
  const api = useApiClient();
  const [name, setName] = useState(policy?.name ?? '');
  const [description, setDescription] = useState(policy?.description ?? '');
  const [groupId, setGroupId] = useState<string>(policy?.group?.id ?? ALL);
  const [priority, setPriority] = useState(String(policy?.priority ?? 100));
  const [enabled, setEnabled] = useState(policy?.enabled ?? true);
  const [settings, setSettings] = useState(JSON.stringify(policy?.settings ?? {}, null, 2));
  const [errors, setErrors] = useState<FieldErrors>({});

  const groups = useQuery('admin/node-groups/all', (client, signal) =>
    client.admin.groups.list({ limit: 200 }, { signal }),
  );
  const groupItems = [
    { id: ALL, label: t('opsNodes.allNodes') },
    ...(groups.data ?? []).map((group) => ({ id: group.id, label: group.name })),
  ];
  if (policy?.group && !groupItems.some((item) => item.id === policy.group?.id)) {
    groupItems.push({ id: policy.group.id, label: policy.group.name });
  }

  const submit = async () => {
    const check: FieldErrors = {};
    if (name.trim() === '') check.name = t('opsNodes.groups.nameRequired');
    const number = Number(priority.trim());
    if (!/^\d+$/.test(priority.trim()) || number > 1000)
      check.priority = t('opsNodes.policies.priorityInvalid');
    let parsed: unknown;
    try {
      parsed = JSON.parse(settings);
    } catch {
      parsed = undefined;
    }
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed))
      check.settings = t('opsNodes.policies.settingsInvalid');
    if (Object.keys(check).length > 0) throw new FormCheck(check);

    const body = {
      name: name.trim(),
      description: description.trim(),
      group_id: groupId === ALL ? null : groupId,
      priority: number,
      enabled,
      settings: parsed,
    };
    const saved = policy
      ? await api.admin.policies.update(policy.id, body)
      : await api.admin.policies.create(body);
    onSaved(saved.data);
  };

  const settingsError = Object.entries(errors).find(
    ([key]) => key === 'settings' || key.startsWith('settings.'),
  );

  return (
    <FormDialog
      isOpen
      onOpenChange={(isOpen) => {
        if (!isOpen) onClose();
      }}
      title={
        policy
          ? t('opsNodes.policies.editTitle', { name: policy.name })
          : t('opsNodes.policies.createTitle')
      }
      submitLabel={policy ? t('common.save') : t('common.create')}
      size="lg"
      onSubmit={submit}
      onFieldErrors={setErrors}
      successMessage={policy ? t('opsNodes.policies.saved') : t('opsNodes.policies.created')}
    >
      <div className={styles.grid}>
        <Input
          label={t('opsNodes.policies.nameLabel')}
          value={name}
          onChange={setName}
          maxLength={100}
          isRequired
          autoFocus
          errorMessage={errors.name}
        />
        <Select
          label={t('opsNodes.policies.groupLabel')}
          items={groupItems}
          selectedKey={groupId}
          onSelectionChange={setGroupId}
          errorMessage={errors.group_id}
          fullWidth
        />
        <Textarea
          className={styles.full}
          label={t('opsNodes.policies.descriptionLabel')}
          value={description}
          onChange={setDescription}
          rows={2}
          maxLength={500}
          errorMessage={errors.description}
        />
        <Input
          label={t('opsNodes.policies.priorityLabel')}
          description={t('opsNodes.policies.priorityHint')}
          value={priority}
          onChange={setPriority}
          inputMode="numeric"
          mono
          errorMessage={errors.priority}
        />
        <Switch isSelected={enabled} onChange={setEnabled}>
          {t('opsNodes.policies.enabledLabel')}
        </Switch>
      </div>
      <Textarea
        label={t('opsNodes.policies.settingsLabel')}
        description={t('opsNodes.policies.settingsHint')}
        value={settings}
        onChange={setSettings}
        rows={8}
        mono
        errorMessage={
          settingsError
            ? settingsError[0] === 'settings'
              ? settingsError[1]
              : `${settingsError[0]}: ${settingsError[1]}`
            : undefined
        }
      />
    </FormDialog>
  );
}
