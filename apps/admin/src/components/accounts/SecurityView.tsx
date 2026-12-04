'use client';

import { Pencil, Plus, Trash2 } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useCallback, useMemo, useState, useSyncExternalStore, type FormEvent } from 'react';

import {
  createPasskey,
  isDemoMode,
  PasskeyError,
  passkeysSupported,
  toApiError,
  type Envelope,
  type MFAStatus,
  type Passkey,
  type PasskeyRegistered,
  type Problem,
} from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  CodeBlock,
  DataTable,
  DefinitionList,
  Dialog,
  IconButton,
  Input,
  NoData,
  PageHeader,
  Section,
  Skeleton,
  TimeAgo,
  useToast,
  type DataTableColumn,
} from '@netpulse/ui';

import { FormDialog, fieldErrors } from '@/components/work/FormDialog';
import { ProblemView } from '@/components/work/ProblemView';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';
import { Mark } from './parts';

const noSubscription = () => () => {};

/** Length limit of a passkey name on the server. */
const NAME_MAX = 60;

export interface SecurityViewProps {
  initialStatus: Envelope<MFAStatus> | undefined;
  initialPasskeys: Envelope<Passkey[]> | undefined;
}

/**
 * Second factors of the signed-in operator: the overview of /auth/mfa and the passkeys, with
 * add, rename and delete. Every operator sees this page for the own account.
 */
export function SecurityView({ initialStatus, initialPasskeys }: SecurityViewProps) {
  const t = useT();
  const router = useRouter();
  const factors = useQuery<MFAStatus>(
    'admin/auth/mfa',
    (client, signal) => client.admin.auth.mfaStatus({ signal }),
    { fallbackData: initialStatus },
  );
  const keys = useQuery<Passkey[]>(
    'admin/auth/passkeys',
    (client, signal) => client.admin.auth.passkeys.list({ signal }),
    { fallbackData: initialPasskeys },
  );
  // The server cannot know what the browser supports: it renders without the add button.
  const supported = useSyncExternalStore(noSubscription, passkeysSupported, () => false);

  const [adding, setAdding] = useState(false);
  const [renaming, setRenaming] = useState<Passkey | null>(null);
  const [removing, setRemoving] = useState<Passkey | null>(null);
  const [unavailable, setUnavailable] = useState<string | null>(null);
  const [codes, setCodes] = useState<string[] | null>(null);

  const status = factors.data;
  const site = status?.passkey_site ?? '';
  const canAdd = supported && site !== '';
  const { reload: reloadFactors } = factors;
  const { reload: reloadKeys } = keys;

  const changed = useCallback(() => {
    void reloadFactors();
    void reloadKeys();
    // The session in the layout carries mfa_enabled.
    router.refresh();
  }, [reloadFactors, reloadKeys, router]);

  const columns = useMemo<DataTableColumn<Passkey>[]>(
    () => [
      {
        id: 'name',
        header: t('security.passkeys.columns.name'),
        accessor: (row) => row.name,
        hideable: false,
        width: 200,
      },
      {
        id: 'site',
        header: t('security.passkeys.columns.site'),
        accessor: (row) => row.site,
        cell: (row) => (
          <span className={styles.person}>
            <span className="np-mono">{row.site}</span>
            <span className={styles.secondary}>
              {row.usable_here ? t('security.passkeys.here') : t('security.passkeys.elsewhere')}
            </span>
          </span>
        ),
        width: 230,
      },
      {
        id: 'state',
        header: t('security.passkeys.columns.state'),
        accessor: (row) =>
          row.clone_warning_at ? 'warning' : row.usable_here ? 'usable' : 'other',
        cell: (row) =>
          row.clone_warning_at ? (
            <span
              title={t('security.passkeys.cloneWarningText', {
                time: new Date(row.clone_warning_at).toISOString().slice(0, 16).replace('T', ' '),
              })}
            >
              <Mark kind="warn" label={t('security.passkeys.cloneWarning')} />
            </span>
          ) : row.usable_here ? (
            <Mark kind="ok" label={t('security.passkeys.usable')} />
          ) : (
            <Mark kind="waiting" label={t('security.passkeys.notUsable')} />
          ),
        width: 170,
      },
      {
        id: 'synced',
        header: t('security.passkeys.columns.kind'),
        accessor: (row) => row.synced,
        cell: (row) => (row.synced ? t('security.passkeys.synced') : t('security.passkeys.device')),
        width: 170,
      },
      {
        id: 'transports',
        header: t('security.passkeys.columns.transports'),
        accessor: (row) => row.transports.join(' '),
        cell: (row) =>
          row.transports.length > 0 ? (
            <span className="np-mono">{row.transports.join(', ')}</span>
          ) : (
            <NoData />
          ),
        defaultHidden: true,
        width: 150,
      },
      {
        id: 'created_at',
        header: t('security.passkeys.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 140,
      },
      {
        id: 'last_used_at',
        header: t('security.passkeys.columns.lastUsed'),
        accessor: (row) => row.last_used_at,
        cell: (row) =>
          row.last_used_at ? (
            <TimeAgo at={row.last_used_at} />
          ) : (
            <span className={workStyles.quiet}>{t('accounts.never')}</span>
          ),
        width: 150,
      },
      {
        id: 'actions',
        header: t('work.actions'),
        hideable: false,
        resizable: false,
        width: 96,
        cell: (row) => (
          <span className={workStyles.cellActions}>
            <IconButton
              label={t('security.passkeys.rename', { name: row.name })}
              size="sm"
              onPress={() => setRenaming(row)}
            >
              <Pencil />
            </IconButton>
            <IconButton
              label={t('security.passkeys.remove', { name: row.name })}
              size="sm"
              onPress={() => setRemoving(row)}
            >
              <Trash2 />
            </IconButton>
          </span>
        ),
      },
    ],
    [t],
  );

  return (
    <>
      <PageHeader
        title={t('routes.security.title')}
        description={t('routes.security.description')}
        demo={factors.meta?.demo}
      />

      <Section title={t('security.factors.title')}>
        {status ? (
          <FactorList status={status} />
        ) : factors.error ? (
          <ProblemView problem={factors.error.problem} onRetry={() => void reloadFactors()} />
        ) : (
          <Skeleton variant="block" height={120} />
        )}
      </Section>

      <Section
        title={t('security.passkeys.title')}
        description={
          site !== ''
            ? t('security.passkeys.siteText', { site })
            : status
              ? t('security.passkeys.noSiteText')
              : undefined
        }
        aside={
          canAdd ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setAdding(true)}>
              {t('security.passkeys.add')}
            </Button>
          ) : null
        }
      >
        <div className={styles.stack}>
          {unavailable ? (
            <Banner
              tone="info"
              title={t('security.passkeys.unavailableTitle')}
              onDismiss={() => setUnavailable(null)}
            >
              {unavailable}
            </Banner>
          ) : null}
          {status && site !== '' && !supported ? (
            <Banner tone="info" title={t('security.passkeys.unsupportedTitle')}>
              {t('security.passkeys.unsupportedText')}
            </Banner>
          ) : null}
          <DataTable
            aria-label={t('security.passkeys.title')}
            columns={columns}
            rows={keys.data ?? []}
            getRowId={(row) => row.id}
            loading={keys.isLoading}
            error={keys.data ? null : (keys.error?.problem ?? null)}
            onRetry={() => void reloadKeys()}
            storageKey="admin.security.passkeys"
            emptyTitle={t('security.passkeys.empty')}
            emptyDescription={canAdd ? t('security.passkeys.emptyText') : undefined}
            demo={keys.meta?.demo}
            hideToolbar
          />
        </div>
      </Section>

      {canAdd ? (
        <AddPasskeyDialog
          isOpen={adding}
          onOpenChange={setAdding}
          onUnavailable={setUnavailable}
          onAdded={(registered) => {
            if (registered.recovery_codes.length > 0) setCodes(registered.recovery_codes);
            changed();
          }}
        />
      ) : null}
      {renaming ? (
        <RenameDialog
          key={renaming.id}
          passkey={renaming}
          onClose={() => setRenaming(null)}
          onDone={changed}
        />
      ) : null}
      {removing ? (
        <RemoveDialog
          key={removing.id}
          passkey={removing}
          onClose={() => setRemoving(null)}
          onDone={changed}
        />
      ) : null}
      <RecoveryCodesDialog codes={codes} onClose={() => setCodes(null)} />
    </>
  );
}

function FactorList({ status }: { status: MFAStatus }) {
  const t = useT();
  const hasFactor = status.totp || status.passkeys > 0;
  return (
    <DefinitionList
      items={[
        {
          id: 'totp',
          term: t('security.factors.totp'),
          value: status.totp ? (
            <Mark kind="ok" label={t('security.factors.totpOn')} />
          ) : (
            <Mark kind="waiting" label={t('security.factors.totpOff')} />
          ),
        },
        {
          id: 'passkeys',
          term: t('security.factors.passkeys'),
          value: (
            <Mark
              kind={status.passkeys_here > 0 ? 'ok' : 'waiting'}
              label={
                status.passkeys === 0
                  ? t('security.factors.passkeysNone')
                  : t('security.factors.passkeysCount', {
                      count: status.passkeys,
                      here: status.passkeys_here,
                    })
              }
            />
          ),
        },
        {
          id: 'codes',
          term: t('security.factors.recoveryCodes'),
          value:
            status.recovery_codes > 0 ? (
              <Mark
                kind="ok"
                label={t('security.factors.recoveryLeft', { count: status.recovery_codes })}
              />
            ) : (
              <Mark
                kind={hasFactor ? 'warn' : 'waiting'}
                label={t('security.factors.recoveryNone')}
              />
            ),
        },
        {
          id: 'required',
          term: t('security.factors.required'),
          value: status.required ? (
            <Mark kind="info" label={t('security.factors.requiredYes')} />
          ) : (
            <Mark kind="off" label={t('security.factors.requiredNo')} />
          ),
        },
      ]}
    />
  );
}

interface AddPasskeyDialogProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  /** The server cannot run the ceremony (503), e.g. in the demo. Its words. */
  onUnavailable: (detail: string) => void;
  onAdded: (registered: PasskeyRegistered) => void;
}

/**
 * Password, name, then the browser creates the passkey. Not a FormDialog: a closed browser
 * dialog keeps the form open without an error, and a 503 is a note, not a failure.
 */
function AddPasskeyDialog({ isOpen, onOpenChange, onUnavailable, onAdded }: AddPasskeyDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [pending, setPending] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);
  const [browserError, setBrowserError] = useState<string | null>(null);

  const valid = name.trim() !== '' && password !== '';
  const errors = fieldErrors(problem);

  const close = () => {
    setName('');
    setPassword('');
    setProblem(null);
    setBrowserError(null);
    onOpenChange(false);
  };

  const submit = async (event?: FormEvent) => {
    event?.preventDefault();
    if (pending || !valid) return;
    setPending(true);
    setProblem(null);
    setBrowserError(null);
    try {
      const options = await api.admin.auth.passkeys.registerBegin(password);
      const credential = await createPasskey(options.data.public_key);
      const registered = await api.admin.auth.passkeys.registerFinish({
        challenge_id: options.data.challenge_id,
        name: name.trim(),
        credential,
      });
      toast.ok(t('security.passkeys.added', { name: registered.data.passkey.name }));
      close();
      onAdded(registered.data);
    } catch (error) {
      if (error instanceof PasskeyError) {
        if (error.code === 'unsupported')
          setBrowserError(t('security.passkeys.browserUnsupported'));
        else if (error.code === 'failed') setBrowserError(t('security.passkeys.browserFailed'));
        return;
      }
      const failed = toApiError(error).problem;
      if (failed.status === 503) {
        close();
        onUnavailable(
          isDemoMode
            ? t('security.passkeys.demoText')
            : failed.detail || t('security.passkeys.unavailableText'),
        );
        return;
      }
      setProblem(failed);
    } finally {
      setPending(false);
    }
  };

  return (
    <Dialog
      isOpen={isOpen}
      onOpenChange={(open) => {
        if (pending) return;
        if (open) onOpenChange(true);
        else close();
      }}
      title={t('security.passkeys.addTitle')}
      description={t('security.passkeys.addText')}
      size="md"
      isDismissable={!pending}
      isKeyboardDismissDisabled={pending}
      footer={(dismiss) => (
        <>
          <Button onPress={dismiss} isDisabled={pending}>
            {t('common.cancel')}
          </Button>
          <Button
            type="submit"
            form="add-passkey"
            variant="primary"
            loading={pending}
            isDisabled={!valid}
          >
            {t('security.passkeys.addSubmit')}
          </Button>
        </>
      )}
    >
      <form
        id="add-passkey"
        className={workStyles.form}
        onSubmit={(event) => void submit(event)}
        noValidate
      >
        {problem ? (
          <Banner tone="crit" title={t('work.failed')}>
            {problem.detail || problem.title}
          </Banner>
        ) : null}
        {browserError ? (
          <Banner tone="warn" title={t('security.passkeys.browserTitle')}>
            {browserError}
          </Banner>
        ) : null}
        <Input
          label={t('security.passkeys.name')}
          description={t('security.passkeys.nameHint')}
          value={name}
          onChange={setName}
          maxLength={NAME_MAX}
          isRequired
          isDisabled={pending}
          errorMessage={errors.name}
        />
        <Input
          label={t('security.password')}
          description={t('security.passwordHint')}
          type="password"
          autoComplete="current-password"
          value={password}
          onChange={setPassword}
          isRequired
          isDisabled={pending}
          errorMessage={errors.password}
        />
      </form>
    </Dialog>
  );
}

interface PasskeyDialogProps {
  passkey: Passkey;
  onClose: () => void;
  onDone: () => void;
}

function RenameDialog({ passkey, onClose, onDone }: PasskeyDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [name, setName] = useState(passkey.name);
  const trimmed = name.trim();

  const submit = async () => {
    await api.admin.auth.passkeys.rename(passkey.id, trimmed);
    toast.ok(t('security.passkeys.renamed'));
    onDone();
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('security.passkeys.renameTitle', { name: passkey.name })}
      submitLabel={t('common.save')}
      onSubmit={submit}
      canSubmit={trimmed !== '' && trimmed !== passkey.name}
    >
      {(errors) => (
        <Input
          label={t('security.passkeys.name')}
          description={t('security.passkeys.nameHint')}
          value={name}
          onChange={setName}
          maxLength={NAME_MAX}
          isRequired
          errorMessage={errors.name}
        />
      )}
    </FormDialog>
  );
}

function RemoveDialog({ passkey, onClose, onDone }: PasskeyDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [password, setPassword] = useState('');

  const submit = async () => {
    await api.admin.auth.passkeys.remove(passkey.id, password);
    toast.ok(t('security.passkeys.removed', { name: passkey.name }));
    onDone();
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('security.passkeys.removeTitle', { name: passkey.name })}
      description={t('security.passkeys.removeText')}
      submitLabel={t('security.passkeys.removeSubmit')}
      tone="danger"
      onSubmit={submit}
      canSubmit={password !== ''}
    >
      {(errors) => (
        <Input
          label={t('security.password')}
          type="password"
          autoComplete="current-password"
          value={password}
          onChange={setPassword}
          isRequired
          errorMessage={errors.password}
        />
      )}
    </FormDialog>
  );
}

function RecoveryCodesDialog({ codes, onClose }: { codes: string[] | null; onClose: () => void }) {
  const t = useT();
  return (
    <Dialog
      isOpen={codes !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('security.codes.title')}
      size="md"
      isDismissable={false}
      footer={
        <Button variant="primary" onPress={onClose}>
          {t('security.codes.done')}
        </Button>
      }
    >
      {codes ? (
        <div className={styles.secret}>
          <Banner tone="warn">{t('security.codes.text')}</Banner>
          <CodeBlock code={codes.join('\n')} title={t('security.codes.label')} />
        </div>
      ) : null}
    </Dialog>
  );
}
