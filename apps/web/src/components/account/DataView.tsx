'use client';

import { Download, KeyRound } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useState, type FormEvent } from 'react';

import {
  getPasskey,
  type AccountDeletionOptions,
  type AccountDeletionResult,
  type ApiClient,
  type DeleteAccountRequest,
  type Envelope,
  type MeasurementErasure,
} from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  Checkbox,
  Dialog,
  downloadText,
  ErrorState,
  Input,
  Link,
  PageHeader,
  RadioGroup,
  Section,
  Skeleton,
  toast,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { codeComplete, deletionRequest, erasureProgress, type DeletionProof } from './deletion';
import { ErasureStatus } from './ErasureStatus';
import { PasskeyNote, usePasskeyAction, usePasskeysSupported } from './passkeys';
import { fieldMessage } from './problems';
import { useFreshQuery } from './useFreshQuery';

/** Exports of the stored data, the deletion of the account and of the measurements of own nodes. */
export function DataView({ staff, demo }: { staff: boolean; demo: boolean }) {
  const t = useT();
  return (
    <>
      <PageHeader
        title={t('account.data.title')}
        description={t('account.data.description')}
        demo={demo}
      />
      <div className={styles.columns}>
        <Section title={t('account.data.exportTitle')}>
          <div className="np-stack">
            <ExportBlock
              title={t('account.data.exportAccount')}
              text={t('account.data.exportAccountText')}
              filename="account-export"
              load={(api) => api.public.me.export()}
            />
            <ExportBlock
              title={t('account.data.exportContributor')}
              text={t('account.data.exportContributorText')}
              filename="contributor-export"
              load={(api) => api.public.contributor.export()}
            />
          </div>
        </Section>
        <Section title={t('account.data.deleteTitle')}>
          <DeleteAccount staff={staff} demo={demo} />
        </Section>
      </div>
      <Erasures />
    </>
  );
}

function ExportBlock({
  title,
  text,
  filename,
  load,
}: {
  title: string;
  text: string;
  filename: string;
  load: (api: ApiClient) => Promise<Envelope<unknown>>;
}) {
  const t = useT();
  const run = useMutation((api) => load(api));
  const download = async () => {
    const result = await run.run(undefined);
    if (!result) {
      toast.error(t('ui.error.generic'));
      return;
    }
    const day = new Date().toISOString().slice(0, 10);
    downloadText(
      `${filename}-${day}.json`,
      `${JSON.stringify(result.data, null, 2)}\n`,
      'application/json',
    );
    toast.ok(t('account.data.downloaded'));
  };
  return (
    <div className={styles.block}>
      <h3 className={styles.subhead}>{title}</h3>
      <p className={styles.text}>{text}</p>
      <div className={styles.actions}>
        <Button
          variant="secondary"
          iconStart={<Download aria-hidden="true" />}
          loading={run.isPending}
          onPress={() => void download()}
        >
          {t('account.data.download')}
        </Button>
      </div>
    </div>
  );
}

type ProofKind = 'passkey' | 'code';

/**
 * The deletion of the account. By default it is scheduled after the grace period of the
 * installation; the owner may delete at once. Accounts without a password confirm with a passkey
 * or a mailed code.
 */
function DeleteAccount({ staff, demo }: { staff: boolean; demo: boolean }) {
  const t = useT();
  const fmt = useFormatters();
  const options = useFreshQuery(staff ? null : 'me/deletion', (api, signal) =>
    api.public.me.deletionOptions({ signal }),
  );
  const [scheduledAt, setScheduledAt] = useState<string | null>(null);

  if (staff || options.data?.allowed === false) {
    return (
      <div className={styles.block}>
        <p className={styles.text}>{t('account.data.deleteText')}</p>
        <Banner tone="info">{t('account.data.deleteStaff')}</Banner>
      </div>
    );
  }
  if (scheduledAt) {
    return (
      <div className={styles.block}>
        <Banner tone="warn" title={t('account.data.scheduledTitle')}>
          {t('account.data.scheduledText', { date: fmt.dateTime(scheduledAt) })}
        </Banner>
        <p className={styles.links}>
          <Link href="/">{t('account.data.toStart')}</Link>
        </p>
      </div>
    );
  }
  if (!options.data) {
    return options.error ? (
      <ErrorState problem={options.error.problem} onRetry={() => void options.reload()} />
    ) : (
      <Skeleton height={120} />
    );
  }

  return (
    <div className={styles.danger}>
      <p className={styles.text}>{t('account.data.deleteText')}</p>
      <p className={styles.text}>
        {t('account.data.deleteGrace', { days: options.data.grace_days })}
      </p>
      <div className={styles.actions}>
        <DeleteDialog options={options.data} demo={demo} onScheduled={setScheduledAt} />
      </div>
    </div>
  );
}

function DeleteDialog({
  options,
  demo,
  onScheduled,
}: {
  options: AccountDeletionOptions;
  demo: boolean;
  onScheduled: (at: string) => void;
}) {
  const t = useT();
  const router = useRouter();
  const supported = usePasskeysSupported();
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');
  const [codeSent, setCodeSent] = useState(false);
  const [proofKind, setProofKind] = useState<ProofKind>('passkey');
  const [immediately, setImmediately] = useState(false);
  const [erase, setErase] = useState(false);
  const remove = useMutation((api, body: DeleteAccountRequest) =>
    api.public.me.deleteAccount(body),
  );
  const sendCode = useMutation((api) => api.public.me.deletionCode());
  const withPasskey = usePasskeyAction(
    async (api, choices: { immediately: boolean; erase: boolean }) => {
      const begin = await api.public.auth.mfaPasskeyBegin();
      const credential = await getPasskey(begin.data.public_key);
      return api.public.me.deleteAccount(
        deletionRequest(
          { kind: 'passkey', challenge_id: begin.data.challenge_id, credential },
          choices,
        ),
      );
    },
    demo,
  );

  const passwordless = !options.has_password;
  const kind: ProofKind = proofKind === 'passkey' && !supported ? 'code' : proofKind;
  const byPasskey = passwordless && kind === 'passkey';
  const choices = { immediately, erase };

  const finish = (result: Envelope<AccountDeletionResult> | undefined) => {
    if (!result) return;
    if (result.data.status === 'scheduled' && result.data.scheduled_at) {
      onScheduled(result.data.scheduled_at);
      return;
    }
    toast.ok(t('account.data.deleted'));
    router.push('/');
    router.refresh();
  };

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (remove.isPending || withPasskey.pending) return;
    if (byPasskey) {
      finish(await withPasskey.run(choices));
      return;
    }
    let proof: DeletionProof;
    if (passwordless) {
      if (!codeComplete(code)) return;
      proof = { kind: 'code', code };
    } else {
      if (password === '') return;
      proof = { kind: 'password', password };
    }
    finish(await remove.run(deletionRequest(proof, choices)));
  };

  const requestCode = async () => {
    const result = await sendCode.run(undefined);
    if (result) {
      setCodeSent(true);
      toast.ok(t('account.data.codeSent'));
    }
  };

  const passwordError = fieldMessage(remove.error, 'password');
  const codeError = fieldMessage(remove.error, 'code');
  const forbidden = remove.error?.status === 403;
  const general =
    remove.error && !passwordError && !codeError && !forbidden
      ? (remove.error.problem.detail ?? t('ui.error.generic'))
      : null;
  const codeProblem = sendCode.error
    ? (sendCode.error.problem.detail ?? t('ui.error.generic'))
    : null;
  const ready = byPasskey || (passwordless ? codeComplete(code) : password !== '');

  return (
    <Dialog
      title={t('account.data.deleteDialog')}
      description={
        passwordless ? t('account.data.deleteDialogPasskeyless') : t('account.data.deleteDialogText')
      }
      role="alertdialog"
      size="sm"
      onOpenChange={(open) => {
        if (!open) {
          setPassword('');
          setCode('');
          setCodeSent(false);
          setImmediately(false);
          setErase(false);
          remove.reset();
          sendCode.reset();
          withPasskey.reset();
        }
      }}
      trigger={<Button variant="danger">{t('account.data.delete')}</Button>}
    >
      {(close) => (
        <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
          {forbidden ? <Banner tone="info">{t('account.data.deleteStaff')}</Banner> : null}
          {general ? <Banner tone="crit">{general}</Banner> : null}
          <PasskeyNote failure={withPasskey.failure} />
          {passwordless ? (
            <>
              {supported ? (
                <RadioGroup<ProofKind>
                  label={t('account.data.proof')}
                  orientation="horizontal"
                  value={kind}
                  onChange={setProofKind}
                  options={[
                    { id: 'passkey', label: t('account.data.proofPasskey') },
                    { id: 'code', label: t('account.data.proofCode') },
                  ]}
                />
              ) : null}
              {kind === 'code' ? (
                <>
                  {codeProblem ? <Banner tone="crit">{codeProblem}</Banner> : null}
                  <div className={styles.actions}>
                    <Button
                      variant="secondary"
                      loading={sendCode.isPending}
                      onPress={() => void requestCode()}
                    >
                      {codeSent ? t('account.data.sendCodeAgain') : t('account.data.sendCode')}
                    </Button>
                  </div>
                  {codeSent ? (
                    <Input
                      label={t('account.data.code')}
                      value={code}
                      onChange={setCode}
                      autoComplete="one-time-code"
                      maxLength={16}
                      isRequired
                      autoFocus
                      errorMessage={codeError}
                    />
                  ) : null}
                </>
              ) : null}
            </>
          ) : (
            <Input
              label={t('account.data.password')}
              type="password"
              autoComplete="current-password"
              value={password}
              onChange={setPassword}
              isRequired
              autoFocus
              errorMessage={passwordError}
            />
          )}
          <Checkbox isSelected={erase} onChange={setErase}>
            {t('account.data.erase')}
          </Checkbox>
          <Checkbox isSelected={immediately} onChange={setImmediately}>
            {t('account.data.immediately')}
          </Checkbox>
          <div className={styles.actionsEnd}>
            <Button variant="ghost" onPress={close}>
              {t('account.data.cancel')}
            </Button>
            <Button
              type="submit"
              variant="danger"
              loading={remove.isPending || withPasskey.pending}
              isDisabled={!ready}
              iconStart={byPasskey ? <KeyRound aria-hidden="true" /> : undefined}
            >
              {byPasskey
                ? t('account.data.deletePasskey')
                : immediately
                  ? t('account.data.deleteConfirm')
                  : t('account.data.deleteSchedule')}
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

/** The requests to delete the measurements of own nodes. Hidden while there are none. */
function Erasures() {
  const t = useT();
  const fmt = useFormatters();
  const list = useFreshQuery('me/erasures', (api, signal) => api.public.me.erasures({ signal }));
  const nodes = useFreshQuery('me/contributor/nodes', (api, signal) =>
    api.public.contributor.nodes.list({ signal }),
  );
  if (!list.data || list.data.length === 0) return null;
  const names = new Map(
    (nodes.data ?? []).map((node) => [node.id, node.display_name || node.name]),
  );
  return (
    <Section title={t('account.data.erasuresTitle')}>
      <p className={styles.text}>{t('account.data.erasuresText')}</p>
      <ul className={styles.list}>
        {list.data.map((entry) => (
          <ErasureRow
            key={entry.id}
            entry={entry}
            name={entry.node_id ? (names.get(entry.node_id) ?? entry.node_id.slice(0, 8)) : ''}
            requested={fmt.dateTime(entry.created_at)}
          />
        ))}
      </ul>
    </Section>
  );
}

function ErasureRow({
  entry,
  name,
  requested,
}: {
  entry: MeasurementErasure;
  name: string;
  requested: string;
}) {
  const t = useT();
  const { done, total } = erasureProgress(entry);
  return (
    <li>
      <span className={styles.listMain}>
        <span>{t('account.data.erasureNode', { name })}</span>
        <span className={styles.listDetail}>
          {t('account.data.erasureRequested', { date: requested })}
          {', '}
          {t(`account.erasure.origin.${entry.origin}`)}
          {', '}
          {t('account.node.eraseTables', { done, total })}
        </span>
      </span>
      <ErasureStatus entry={entry} />
    </li>
  );
}
