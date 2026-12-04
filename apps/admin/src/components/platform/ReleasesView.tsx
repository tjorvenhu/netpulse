'use client';

import { ClipboardPaste, Ellipsis, Eye, Plus, Trash2, X } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  Envelope,
  Release,
  ReleaseArtifact,
  ReleaseCreate,
  ReleaseListParams,
  ReleasePatch,
} from '@netpulse/api-client';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import {
  Button,
  DataTable,
  DefinitionList,
  Drawer,
  FilterBar,
  IconButton,
  Input,
  Link,
  Menu,
  PageHeader,
  Select,
  Tag,
  Textarea,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type MenuEntry,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { FormDialog, type FieldErrors } from '@/components/work/FormDialog';
import { parseTime } from '@/components/work/forms';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import { StateLabel } from './parts';
import { parseReleaseFile, type ArtifactDraft } from './releaseFile';
import styles from './platform.module.css';

const CHANNELS = ['stable', 'beta', 'canary'] as const;
const STATUSES = ['available', 'withdrawn'] as const;


const EMPTY_ARTIFACT: Omit<ArtifactDraft, 'key'> = {
  os: 'linux',
  arch: '',
  url: '',
  sha256: '',
  size: '',
  manifest: '',
  signature: '',
  keyId: '',
};

/** The artifacts of a manifest. `manifest` is an open object in the contract. */
export function artifactsOf(release: Release): ReleaseArtifact[] {
  const list = (release.manifest as { artifacts?: unknown }).artifacts;
  return Array.isArray(list) ? (list as ReleaseArtifact[]) : [];
}

function wholeNumber(text: string): number | null {
  return /^\d+$/.test(text.trim()) ? Number(text.trim()) : null;
}

function useChannelItems() {
  const t = useT();
  return useMemo(() => CHANNELS.map((id) => ({ id, label: t(`platform.channel.${id}`) })), [t]);
}

export interface ReleasesViewProps {
  initial: Envelope<Release[]> | undefined;
}

/** The order of the server without ?sort=, which the first page from the server component has. */
const RELEASE_DEFAULT_SORT = { id: 'released_at', desc: true };

export function ReleasesView({ initial }: ReleasesViewProps) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('releases.write');
  const act = useAction();

  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => ({ q: q || undefined, channel: filters.channel, status: filters.status }), [q, filters]);
  const { table, list } = useListTable(
    'admin/releases',
    (client, request, signal) =>
      client.admin.releases.list({ ...params, ...request, sort: request.sort as ReleaseListParams['sort'] }, { signal }),
    { initial, params, defaultSort: RELEASE_DEFAULT_SORT },
  );
  const { reload } = list;

  const [shown, setShown] = useState<Release | null>(null);
  const [editing, setEditing] = useState<Release | null>(null);
  const [registering, setRegistering] = useState(false);

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'channel',
        label: t('platform.releases.filters.channel'),
        options: CHANNELS.map((id) => ({ id, label: t(`platform.channel.${id}`) })),
      },
      {
        id: 'status',
        label: t('platform.releases.filters.status'),
        options: STATUSES.map((id) => ({ id, label: t(`platform.releaseStatus.${id}`) })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<Release>[]>(() => {
    const setStatus = async (release: Release, status: 'available' | 'withdrawn') => {
      const withdraw = status === 'withdrawn';
      const result = await act(() => api.admin.releases.update(release.id, { status }), {
        confirm: withdraw
          ? {
              title: t('platform.releases.withdrawTitle', { version: release.version }),
              description: t('platform.releases.withdrawText'),
              confirmLabel: t('platform.releases.withdraw'),
              tone: 'danger',
            }
          : undefined,
        success: t(withdraw ? 'platform.releases.withdrawn' : 'platform.releases.restored', { version: release.version }),
        failure: t('platform.releases.failed'),
      });
      if (result.ok) reload();
    };
    const remove = async (release: Release) => {
      const result = await act(() => api.admin.releases.remove(release.id), {
        confirm: {
          title: t('platform.releases.deleteTitle', { version: release.version }),
          description: t('platform.releases.deleteText'),
          confirmLabel: t('platform.releases.delete'),
          tone: 'danger',
        },
        success: t('platform.releases.deleted', { version: release.version }),
        failure: t('platform.releases.failed'),
      });
      if (result.ok) reload();
    };
    const menu = (release: Release): MenuEntry[] => [
      { id: 'edit', label: t('platform.releases.edit'), onAction: () => setEditing(release) },
      release.status === 'withdrawn'
        ? { id: 'restore', label: t('platform.releases.restore'), onAction: () => void setStatus(release, 'available') }
        : {
            id: 'withdraw',
            label: t('platform.releases.withdraw'),
            danger: true,
            onAction: () => void setStatus(release, 'withdrawn'),
          },
      { type: 'separator', id: 'separator' },
      {
        id: 'delete',
        label: t('platform.releases.delete'),
        icon: <Trash2 aria-hidden="true" />,
        danger: true,
        disabled: release.rollouts > 0,
        ...(release.rollouts > 0 ? { description: t('platform.releases.deleteBlocked') } : {}),
        onAction: () => void remove(release),
      },
    ];
    return [
      {
        id: 'version',
        header: t('platform.releases.columns.version'),
        accessor: (row) => row.version,
        mono: true,
        hideable: false,
        width: 170,
      },
      {
        id: 'channel',
        header: t('platform.releases.columns.channel'),
        sortable: true,
        accessor: (row) => row.channel,
        cell: (row) => (
          <Tag size="sm" tone={row.channel === 'stable' ? 'neutral' : 'info'}>
            {t.dynamic(`platform.channel.${row.channel}`, undefined, row.channel)}
          </Tag>
        ),
        width: 110,
      },
      {
        id: 'status',
        header: t('platform.releases.columns.status'),
        sortable: true,
        accessor: (row) => row.status,
        cell: (row) => (
          <StateLabel state={row.status} label={t.dynamic(`platform.releaseStatus.${row.status}`, undefined, row.status)} />
        ),
        width: 150,
      },
      {
        id: 'signature_status',
        header: t('platform.releases.columns.signature'),
        accessor: (row) => row.signature_status,
        cell: (row) => (
          <StateLabel
            state={`signature_${row.signature_status}`}
            label={t.dynamic(`platform.signatureStatus.${row.signature_status}`, undefined, row.signature_status)}
          />
        ),
        width: 170,
      },
      {
        id: 'released_at',
        header: t('platform.releases.columns.released'),
        sortable: true,
        accessor: (row) => row.released_at,
        cell: (row) => <TimeAgo at={row.released_at} />,
        width: 150,
      },
      {
        id: 'nodes',
        header: t('platform.releases.columns.nodes'),
        sortable: true,
        accessor: (row) => row.nodes,
        cell: (row) => <Value value={row.nodes} />,
        align: 'end',
        width: 100,
      },
      {
        id: 'rollouts',
        header: t('platform.releases.columns.rollouts'),
        accessor: (row) => row.rollouts,
        cell: (row) => <Value value={row.rollouts} />,
        align: 'end',
        width: 100,
      },
      {
        id: 'artifacts',
        header: t('platform.releases.columns.artifacts'),
        accessor: (row) => artifactsOf(row).length,
        cell: (row) => <Value value={artifactsOf(row).length} />,
        align: 'end',
        width: 90,
      },
      {
        id: 'actions',
        header: t('work.actions'),
        accessor: () => null,
        cell: (row) => (
          <span className={workStyles.cellActions}>
            <IconButton label={t('platform.releases.details')} size="sm" onPress={() => setShown(row)}>
              <Eye />
            </IconButton>
            {canWrite ? (
              <Menu
                aria-label={t('platform.releases.actions', { version: row.version })}
                items={menu(row)}
                trigger={
                  <IconButton label={t('platform.releases.actions', { version: row.version })} size="sm">
                    <Ellipsis />
                  </IconButton>
                }
              />
            ) : null}
          </span>
        ),
        hideable: false,
        width: canWrite ? 96 : 64,
      },
    ];
  }, [t, act, api, reload, canWrite]);

  return (
    <>
      <PageHeader
        title={t('routes.releases.title')}
        description={t('routes.releases.description')}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setRegistering(true)}>
              {t('platform.releases.register')}
            </Button>
          ) : null
        }
        demo={table.demo}
      />
      <DataTable
        {...table}
        aria-label={t('platform.releases.list')}
        columns={columns}
        getRowId={(row) => row.id}
        onRowAction={(row) => setShown(row)}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={setFilters}
            search={q}
            onSearchChange={setQ}
            searchPlaceholder={t('platform.releases.searchPlaceholder')}
          />
        }
        emptyTitle={t('platform.releases.empty')}
        emptyDescription={t('platform.releases.emptyText')}
      />
      <ReleaseDrawer release={shown} onClose={() => setShown(null)} />
      {canWrite ? (
        <>
          <RegisterDialog isOpen={registering} onOpenChange={setRegistering} onDone={reload} />
          <EditDialog release={editing} onClose={() => setEditing(null)} onDone={reload} />
        </>
      ) : null}
    </>
  );
}

// ---------------------------------------------------------------------------
// Detail
// ---------------------------------------------------------------------------

function ReleaseDrawer({ release, onClose }: { release: Release | null; onClose: () => void }) {
  const t = useT();
  const artifacts = release ? artifactsOf(release) : [];
  return (
    <Drawer
      isOpen={release !== null}
      onOpenChange={(open) => (open ? undefined : onClose())}
      title={release?.version ?? ''}
      size="lg"
    >
      {release ? (
        <div className={styles.drawer}>
          <DefinitionList
            variant="columns"
            items={[
              {
                id: 'channel',
                term: t('platform.releases.columns.channel'),
                value: t.dynamic(`platform.channel.${release.channel}`, undefined, release.channel),
              },
              {
                id: 'status',
                term: t('platform.releases.columns.status'),
                value: (
                  <StateLabel
                    state={release.status}
                    label={t.dynamic(`platform.releaseStatus.${release.status}`, undefined, release.status)}
                  />
                ),
              },
              {
                id: 'signature',
                term: t('platform.releases.columns.signature'),
                value: (
                  <StateLabel
                    state={`signature_${release.signature_status}`}
                    label={t.dynamic(`platform.signatureStatus.${release.signature_status}`, undefined, release.signature_status)}
                  />
                ),
              },
              { id: 'released', term: t('platform.releases.columns.released'), value: <TimeAgo at={release.released_at} /> },
              { id: 'created', term: t('platform.releases.detail.created'), value: <TimeAgo at={release.created_at} /> },
              { id: 'protocol', term: t('platform.releases.detail.minProtocol'), value: <Value value={release.min_protocol} /> },
              { id: 'nodes', term: t('platform.releases.columns.nodes'), value: <Value value={release.nodes} /> },
              { id: 'rollouts', term: t('platform.releases.columns.rollouts'), value: <Value value={release.rollouts} /> },
            ]}
          />
          {release.signature_status !== 'verified' ? (
            <p className={workStyles.note}>{t('platform.releases.detail.notOffered')}</p>
          ) : null}
          <section>
            <h3 className={styles.drawerTitle}>{t('platform.releases.detail.notes')}</h3>
            <p className={styles.prose}>{release.notes || t('platform.releases.detail.noNotes')}</p>
          </section>
          <section>
            <h3 className={styles.drawerTitle}>{t('platform.releases.detail.artifacts')}</h3>
            {artifacts.length === 0 ? (
              <p className={workStyles.note}>{t('platform.releases.detail.noArtifacts')}</p>
            ) : (
              <ul className={styles.artifactList}>
                {artifacts.map((artifact) => (
                  <li key={`${artifact.os}/${artifact.arch}`} className={styles.artifactItem}>
                    <span className={styles.toolbar}>
                      <Tag mono size="sm">
                        {artifact.os}/{artifact.arch}
                      </Tag>
                      <Value value={artifact.size} unit="bytes" />
                    </span>
                    <Link href={artifact.url} variant="quiet" mono>
                      {artifact.url}
                    </Link>
                    <span className={styles.mono}>{artifact.sha256}</span>
                    <span className={styles.toolbar}>
                      {artifact.manifest && artifact.signature ? (
                        <StateLabel state="signature_verified" label={t('platform.releases.detail.signed')} />
                      ) : (
                        <StateLabel state="signature_unsigned" label={t('platform.releases.detail.unsigned')} />
                      )}
                      {artifact.key_id ? (
                        <span>
                          {t('platform.releases.detail.keyId')} <span className={styles.mono}>{artifact.key_id}</span>
                        </span>
                      ) : null}
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </div>
      ) : null}
    </Drawer>
  );
}

// ---------------------------------------------------------------------------
// Register
// ---------------------------------------------------------------------------

function RegisterDialog({
  isOpen,
  onOpenChange,
  onDone,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: () => void;
}) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const channels = useChannelItems();

  const [version, setVersion] = useState('');
  const [channel, setChannel] = useState<string>('stable');
  const [minProtocol, setMinProtocol] = useState('');
  const [releasedAt, setReleasedAt] = useState('');
  const [notes, setNotes] = useState('');
  const [artifacts, setArtifacts] = useState<ArtifactDraft[]>([]);
  const [nextKey, setNextKey] = useState(1);
  const [local, setLocal] = useState<FieldErrors>({});
  const [releaseFile, setReleaseFile] = useState('');

  const importFile = () => {
    const parsed = parseReleaseFile(releaseFile);
    if (!parsed) {
      setLocal({ release_file: t('platform.releases.fields.importInvalid') });
      return;
    }
    setVersion(parsed.version);
    setArtifacts(parsed.artifacts.map((artifact, index) => ({ key: nextKey + index, ...artifact })));
    setNextKey((key) => key + parsed.artifacts.length);
    setReleaseFile('');
    setLocal({});
  };

  const reset = () => {
    setReleaseFile('');
    setVersion('');
    setChannel('stable');
    setMinProtocol('');
    setReleasedAt('');
    setNotes('');
    setArtifacts([]);
    setLocal({});
  };

  const changeOpen = (open: boolean) => {
    if (!open) reset();
    onOpenChange(open);
  };

  const patchArtifact = (key: number, patch: Partial<ArtifactDraft>) =>
    setArtifacts((rows) => rows.map((row) => (row.key === key ? { ...row, ...patch } : row)));

  const submit = async () => {
    const errors: FieldErrors = {};
    const protocol = minProtocol.trim() === '' ? null : wholeNumber(minProtocol);
    if (protocol === null && minProtocol.trim() !== '') errors.min_protocol = t('work.invalidNumber', { min: 1, max: 99 });
    const released = parseTime(releasedAt);
    if (released === undefined) errors.released_at = t('work.invalidTime');
    setLocal(errors);
    if (Object.keys(errors).length > 0) throw new Error(t('work.failed'));

    const body: Partial<ReleaseCreate> & Pick<ReleaseCreate, 'version' | 'channel'> = {
      version: version.trim(),
      channel,
      notes,
      manifest: {
        artifacts: artifacts.map((row) => ({
          os: row.os.trim(),
          arch: row.arch.trim(),
          url: row.url.trim(),
          sha256: row.sha256.trim(),
          size: wholeNumber(row.size) ?? 0,
          manifest: row.manifest.trim(),
          signature: row.signature.trim(),
          key_id: row.keyId.trim(),
        })),
      },
    };
    if (protocol !== null) body.min_protocol = protocol;
    if (released) body.released_at = released;
    const created = await api.admin.releases.create(body);
    toast.ok(t('platform.releases.registered', { version: created.data.version }));
    reset();
    onDone();
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={changeOpen}
      title={t('platform.releases.registerTitle')}
      description={t('platform.releases.registerText')}
      submitLabel={t('platform.releases.register')}
      onSubmit={submit}
      canSubmit={version.trim() !== ''}
      size="lg"
    >
      {(server) => {
        const errors = { ...server, ...local };
        return (
          <>
            <div className={workStyles.form}>
              <Textarea
                label={t('platform.releases.fields.importFile')}
                description={t('platform.releases.fields.importHint')}
                value={releaseFile}
                onChange={setReleaseFile}
                errorMessage={errors.release_file}
                rows={3}
              />
              <div className={workStyles.actions}>
                <Button size="sm" iconStart={<ClipboardPaste />} onPress={importFile} isDisabled={releaseFile.trim() === ''}>
                  {t('platform.releases.fields.importApply')}
                </Button>
              </div>
            </div>
            <div className={workStyles.row}>
              <Input
                label={t('platform.releases.fields.version')}
                description={t('platform.releases.fields.versionHint')}
                value={version}
                onChange={setVersion}
                errorMessage={errors.version}
                mono
                isRequired
              />
              <Select
                label={t('platform.releases.fields.channel')}
                items={channels}
                selectedKey={channel}
                onSelectionChange={(key) => setChannel(String(key))}
                errorMessage={errors.channel}
                fullWidth
              />
            </div>
            <div className={workStyles.row}>
              <Input
                label={t('platform.releases.fields.minProtocol')}
                value={minProtocol}
                onChange={setMinProtocol}
                errorMessage={errors.min_protocol}
                placeholder="1"
                mono
              />
              <Input
                label={t('platform.releases.fields.releasedAt')}
                description={t('platform.releases.fields.releasedAtHint')}
                value={releasedAt}
                onChange={setReleasedAt}
                errorMessage={errors.released_at}
                mono
              />
            </div>
            <Textarea
              label={t('platform.releases.fields.notes')}
              value={notes}
              onChange={setNotes}
              errorMessage={errors.notes}
              rows={3}
            />
            <div className={workStyles.form}>
              <span className={styles.drawerTitle}>{t('platform.releases.fields.artifacts')}</span>
              <p className={workStyles.note}>{t('platform.releases.fields.artifactsHint')}</p>
              {errors['manifest.artifacts'] ? <p className={workStyles.note}>{errors['manifest.artifacts']}</p> : null}
              {artifacts.map((row, index) => {
                const at = `manifest.artifacts[${index}].`;
                const label = t('platform.releases.fields.artifact', { index: index + 1 });
                return (
                  <fieldset key={row.key} className={styles.artifact} aria-label={label}>
                    <div className={styles.artifactHead}>
                      <span>{label}</span>
                      <IconButton
                        label={t('platform.releases.fields.removeArtifact', { index: index + 1 })}
                        size="sm"
                        onPress={() => setArtifacts((rows) => rows.filter((entry) => entry.key !== row.key))}
                      >
                        <X />
                      </IconButton>
                    </div>
                    <div className={workStyles.row}>
                      <Input
                        label={t('platform.releases.fields.os')}
                        value={row.os}
                        onChange={(value) => patchArtifact(row.key, { os: value })}
                        errorMessage={errors[`${at}os`]}
                        mono
                      />
                      <Input
                        label={t('platform.releases.fields.arch')}
                        value={row.arch}
                        onChange={(value) => patchArtifact(row.key, { arch: value })}
                        errorMessage={errors[`${at}arch`]}
                        placeholder="amd64"
                        mono
                      />
                      <Input
                        label={t('platform.releases.fields.size')}
                        value={row.size}
                        onChange={(value) => patchArtifact(row.key, { size: value })}
                        errorMessage={errors[`${at}size`]}
                        mono
                      />
                    </div>
                    <Input
                      label={t('platform.releases.fields.url')}
                      type="url"
                      value={row.url}
                      onChange={(value) => patchArtifact(row.key, { url: value })}
                      errorMessage={errors[`${at}url`]}
                      placeholder="https://"
                      mono
                    />
                    <Input
                      label={t('platform.releases.fields.sha256')}
                      value={row.sha256}
                      onChange={(value) => patchArtifact(row.key, { sha256: value })}
                      errorMessage={errors[`${at}sha256`]}
                      mono
                    />
                    <Textarea
                      label={t('platform.releases.fields.manifest')}
                      description={t('platform.releases.fields.manifestHint')}
                      value={row.manifest}
                      onChange={(value) => patchArtifact(row.key, { manifest: value })}
                      errorMessage={errors[`${at}manifest`]}
                      rows={2}
                      mono
                    />
                    <div className={workStyles.row}>
                      <Input
                        label={t('platform.releases.fields.signature')}
                        value={row.signature}
                        onChange={(value) => patchArtifact(row.key, { signature: value })}
                        errorMessage={errors[`${at}signature`]}
                        mono
                      />
                      <Input
                        label={t('platform.releases.fields.keyId')}
                        value={row.keyId}
                        onChange={(value) => patchArtifact(row.key, { keyId: value })}
                        errorMessage={errors[`${at}key_id`]}
                        mono
                      />
                    </div>
                  </fieldset>
                );
              })}
              <div className={workStyles.actions}>
                <Button
                  size="sm"
                  iconStart={<Plus />}
                  onPress={() => {
                    setArtifacts((rows) => [...rows, { key: nextKey, ...EMPTY_ARTIFACT }]);
                    setNextKey((key) => key + 1);
                  }}
                >
                  {t('platform.releases.fields.addArtifact')}
                </Button>
              </div>
            </div>
          </>
        );
      }}
    </FormDialog>
  );
}

// ---------------------------------------------------------------------------
// Edit
// ---------------------------------------------------------------------------

function EditDialog({ release, onClose, onDone }: { release: Release | null; onClose: () => void; onDone: () => void }) {
  // A new key per release resets the fields without an effect.
  return release ? <EditForm key={release.id} release={release} onClose={onClose} onDone={onDone} /> : null;
}

function EditForm({ release, onClose, onDone }: { release: Release; onClose: () => void; onDone: () => void }) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const channels = useChannelItems();

  const [channel, setChannel] = useState(release.channel);
  const [minProtocol, setMinProtocol] = useState(String(release.min_protocol));
  const [notes, setNotes] = useState(release.notes);
  const [local, setLocal] = useState<FieldErrors>({});

  const submit = async () => {
    const protocol = wholeNumber(minProtocol);
    if (protocol === null) {
      setLocal({ min_protocol: t('work.invalidNumber', { min: 1, max: 99 }) });
      throw new Error(t('work.failed'));
    }
    setLocal({});
    const body: Partial<ReleasePatch> = {};
    if (channel !== release.channel) body.channel = channel;
    if (protocol !== release.min_protocol) body.min_protocol = protocol;
    if (notes !== release.notes) body.notes = notes;
    if (Object.keys(body).length > 0) {
      await api.admin.releases.update(release.id, body);
      toast.ok(t('platform.releases.saved', { version: release.version }));
      onDone();
    }
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => (open ? undefined : onClose())}
      title={t('platform.releases.editTitle', { version: release.version })}
      description={t('platform.releases.editText')}
      submitLabel={t('common.save')}
      onSubmit={submit}
    >
      {(server) => {
        const errors = { ...server, ...local };
        return (
          <>
            <div className={workStyles.row}>
              <Select
                label={t('platform.releases.fields.channel')}
                items={channels}
                selectedKey={channel}
                onSelectionChange={(key) => setChannel(String(key))}
                errorMessage={errors.channel}
                fullWidth
              />
              <Input
                label={t('platform.releases.fields.minProtocol')}
                value={minProtocol}
                onChange={setMinProtocol}
                errorMessage={errors.min_protocol}
                mono
              />
            </div>
            <Textarea
              label={t('platform.releases.fields.notes')}
              value={notes}
              onChange={setNotes}
              errorMessage={errors.notes}
              rows={5}
            />
          </>
        );
      }}
    </FormDialog>
  );
}
