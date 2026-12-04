'use client';

import { KeyRound, Plus } from 'lucide-react';
import { useState, type FormEvent } from 'react';

import {
  createPasskey,
  getPasskey,
  type MFAStatus,
  type Passkey,
  type PasskeyOptions,
} from '@netpulse/api-client';
import { useMutation, type QueryResult } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  DefinitionList,
  Dialog,
  ErrorState,
  Input,
  Skeleton,
  Tag,
  TimeAgo,
  toast,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { browserName } from './browserName';
import { PasskeyNote, usePasskeyAction, usePasskeysSupported } from './passkeys';
import { fieldMessage } from './problems';

const NAME_MAX = 60;

/**
 * Which second factors the account has. Without an authenticator app, new recovery codes are
 * confirmed with a passkey instead of a code.
 */
export function FactorOverview({
  status,
  demo,
  onRecovery,
}: {
  status: MFAStatus;
  demo: boolean;
  onRecovery: (codes: string[]) => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const supported = usePasskeysSupported();
  const renew = usePasskeyAction(async (api, _: undefined) => {
    const begin = await api.public.auth.mfaPasskeyBegin();
    const credential = await getPasskey(begin.data.public_key);
    return api.public.auth.mfaRecoveryCodes({
      code: '',
      challenge_id: begin.data.challenge_id,
      credential,
    });
  }, demo);
  const hasFactor = status.totp || status.passkeys > 0;
  const renewWithPasskey = !status.totp && status.passkeys_here > 0 && supported;

  const run = async () => {
    const result = await renew.run(undefined);
    if (result) onRecovery(result.data.recovery_codes);
  };

  return (
    <div className={styles.block}>
      <DefinitionList
        variant="rows"
        dense
        aria-label={t('account.security.factorsLabel')}
        items={[
          {
            id: 'app',
            term: t('account.security.factorApp'),
            value: status.totp ? t('account.security.factorOn') : t('account.security.factorOff'),
          },
          {
            id: 'passkeys',
            term: t('account.security.factorPasskeys'),
            value: fmt.integer(status.passkeys),
            note:
              status.passkeys !== status.passkeys_here
                ? t('account.security.factorPasskeysHere', {
                    count: fmt.integer(status.passkeys_here),
                  })
                : undefined,
          },
          {
            id: 'codes',
            term: t('account.security.factorCodes'),
            value: fmt.integer(status.recovery_codes),
            note:
              hasFactor && status.recovery_codes === 0
                ? t('account.security.factorCodesEmpty')
                : undefined,
          },
        ]}
      />
      {status.required ? (
        <p className={styles.quiet}>{t('account.security.factorRequired')}</p>
      ) : !hasFactor ? (
        <p className={styles.quiet}>{t('account.security.factorNone')}</p>
      ) : null}
      {renewWithPasskey ? (
        <>
          <p className={styles.text}>{t('account.security.recoveryPasskeyText')}</p>
          <PasskeyNote failure={renew.failure} />
          <div className={styles.actions}>
            <Button
              variant="secondary"
              iconStart={<KeyRound aria-hidden="true" />}
              loading={renew.pending}
              onPress={() => void run()}
            >
              {t('account.security.recoveryRenew')}
            </Button>
          </div>
        </>
      ) : null}
    </div>
  );
}

/** The passkeys of the account: list, add, rename, delete. */
export function PasskeyList({
  keys,
  status,
  demo,
  onChange,
  onRecovery,
}: {
  keys: QueryResult<Passkey[]>;
  status: MFAStatus | undefined;
  demo: boolean;
  onChange: () => void;
  onRecovery: (codes: string[]) => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const supported = usePasskeysSupported();

  let add = null;
  if (status && status.passkey_site === '') {
    add = <p className={styles.quiet}>{t('account.passkeys.noSite')}</p>;
  } else if (status && !supported) {
    add = <p className={styles.quiet}>{t('account.passkeys.browserUnsupported')}</p>;
  } else if (status) {
    add = <AddPasskey demo={demo} onAdded={onChange} onRecovery={onRecovery} />;
  }

  if (!keys.data) {
    return keys.error ? (
      <ErrorState problem={keys.error.problem} onRetry={() => void keys.reload()} />
    ) : (
      <Skeleton height={120} />
    );
  }

  return (
    <div className={styles.block}>
      {keys.data.length === 0 ? (
        <p className={styles.quiet}>{t('account.passkeys.empty')}</p>
      ) : (
        <ul className={styles.list} aria-label={t('account.passkeys.listLabel')}>
          {keys.data.map((key) => (
            <li key={key.id}>
              <div className={styles.listMain}>
                <span className={styles.flags}>
                  <span>{key.name}</span>
                  <Tag size="sm">
                    {key.synced ? t('account.passkeys.synced') : t('account.passkeys.deviceBound')}
                  </Tag>
                  {key.usable_here ? null : (
                    <Tag size="sm">{t('account.passkeys.otherSiteTag')}</Tag>
                  )}
                  {key.clone_warning_at ? (
                    <Tag size="sm" tone="warn">
                      {t('account.passkeys.cloneTag')}
                    </Tag>
                  ) : null}
                </span>
                <span className={styles.listDetail}>
                  {t('account.passkeys.site')} <span className="np-mono">{key.site}</span>.{' '}
                  {t('account.passkeys.created', { date: fmt.date(key.created_at) })}.{' '}
                  {key.last_used_at ? (
                    <>
                      {t('account.passkeys.lastUsed')} <TimeAgo at={key.last_used_at} />.
                    </>
                  ) : (
                    `${t('account.passkeys.neverUsed')}.`
                  )}
                </span>
                {key.usable_here ? null : (
                  <span className={styles.listDetail}>
                    {t('account.passkeys.otherSite', { site: key.site })}
                  </span>
                )}
                {key.clone_warning_at ? (
                  <Banner tone="warn">
                    {t('account.passkeys.cloneWarning', { date: fmt.date(key.clone_warning_at) })}
                  </Banner>
                ) : null}
              </div>
              <div className={styles.actions}>
                <RenamePasskey passkey={key} onDone={onChange} />
                <RemovePasskey passkey={key} onDone={onChange} />
              </div>
            </li>
          ))}
        </ul>
      )}
      {add}
    </div>
  );
}

/**
 * Adding a passkey in two steps: the password opens the ceremony, then the name, then the
 * browser asks for the passkey. The press on "Create passkey" is the user gesture the browser
 * needs for navigator.credentials.create.
 */
function AddPasskey({
  demo,
  onAdded,
  onRecovery,
}: {
  demo: boolean;
  onAdded: () => void;
  onRecovery: (codes: string[]) => void;
}) {
  const t = useT();
  const [password, setPassword] = useState('');
  const [name, setName] = useState('');
  const [options, setOptions] = useState<PasskeyOptions | null>(null);
  const begin = usePasskeyAction(
    (api, value: string) => api.public.auth.passkeys.registerBegin(value),
    demo,
  );
  const finish = usePasskeyAction(async (api, input: { options: PasskeyOptions; name: string }) => {
    const credential = await createPasskey(input.options.public_key);
    return api.public.auth.passkeys.registerFinish({
      challenge_id: input.options.challenge_id,
      name: input.name,
      credential,
    });
  }, demo);

  const clear = () => {
    setPassword('');
    setName('');
    setOptions(null);
    begin.reset();
    finish.reset();
  };

  const submitPassword = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (begin.pending || password === '') return;
    const result = await begin.run(password);
    if (!result) return;
    setPassword('');
    setOptions(result.data);
    setName((current) =>
      current !== '' ? current : browserName(navigator.userAgent).slice(0, NAME_MAX),
    );
  };

  const submitName = async (event: FormEvent<HTMLFormElement>, close: () => void) => {
    event.preventDefault();
    if (finish.pending || !options || name.trim() === '') return;
    const result = await finish.run({ options, name: name.trim() });
    if (!result) return;
    close();
    toast.ok(t('account.passkeys.added'));
    if (result.data.recovery_codes.length > 0) onRecovery(result.data.recovery_codes);
    onAdded();
  };

  const beginError = begin.failure?.kind === 'api' ? begin.failure.error : undefined;
  const passwordError = beginError?.fieldErrors.password
    ? t('account.security.wrongPassword')
    : undefined;
  const finishError = finish.failure?.kind === 'api' ? finish.failure.error : undefined;
  const nameError = fieldMessage(finishError, 'name');

  return (
    <div className={styles.actions}>
      <Dialog
        title={t('account.passkeys.addTitle')}
        description={
          options ? t('account.passkeys.addNameText') : t('account.passkeys.addPasswordText')
        }
        size="sm"
        onOpenChange={(open) => {
          if (!open) clear();
        }}
        trigger={
          <Button variant="secondary" iconStart={<Plus aria-hidden="true" />}>
            {t('account.passkeys.add')}
          </Button>
        }
      >
        {(close) =>
          options ? (
            <form
              className={styles.form}
              onSubmit={(event) => void submitName(event, close)}
              noValidate
            >
              {nameError ? null : <PasskeyNote failure={finish.failure} />}
              <Input
                label={t('account.passkeys.name')}
                description={t('account.passkeys.nameHint')}
                value={name}
                onChange={setName}
                maxLength={NAME_MAX}
                isRequired
                autoFocus
                errorMessage={nameError}
              />
              <div className={styles.actionsEnd}>
                <Button variant="ghost" onPress={close}>
                  {t('account.security.mfaCancel')}
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  iconStart={<KeyRound aria-hidden="true" />}
                  loading={finish.pending}
                  isDisabled={name.trim() === ''}
                >
                  {t('account.passkeys.create')}
                </Button>
              </div>
            </form>
          ) : (
            <form
              className={styles.form}
              onSubmit={(event) => void submitPassword(event)}
              noValidate
            >
              {passwordError ? null : <PasskeyNote failure={begin.failure} />}
              <Input
                label={t('account.security.current')}
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={setPassword}
                isRequired
                autoFocus
                errorMessage={passwordError}
              />
              <div className={styles.actionsEnd}>
                <Button variant="ghost" onPress={close}>
                  {t('account.security.mfaCancel')}
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  loading={begin.pending}
                  isDisabled={password === ''}
                >
                  {t('account.passkeys.continue')}
                </Button>
              </div>
            </form>
          )
        }
      </Dialog>
    </div>
  );
}

function RenamePasskey({ passkey, onDone }: { passkey: Passkey; onDone: () => void }) {
  const t = useT();
  const [name, setName] = useState(passkey.name);
  const rename = useMutation((api, value: string) =>
    api.public.auth.passkeys.rename(passkey.id, value),
  );

  const submit = async (event: FormEvent<HTMLFormElement>, close: () => void) => {
    event.preventDefault();
    if (rename.isPending || name.trim() === '') return;
    const result = await rename.run(name.trim());
    if (!result) return;
    close();
    toast.ok(t('account.passkeys.renamed'));
    onDone();
  };

  const nameError = fieldMessage(rename.error, 'name');
  const general =
    rename.error && !nameError ? (rename.error.problem.detail ?? t('ui.error.generic')) : null;

  return (
    <Dialog
      title={t('account.passkeys.renameTitle', { name: passkey.name })}
      size="sm"
      onOpenChange={(open) => {
        if (!open) {
          setName(passkey.name);
          rename.reset();
        }
      }}
      trigger={
        <Button size="sm" variant="ghost">
          {t('account.passkeys.rename')}
        </Button>
      }
    >
      {(close) => (
        <form className={styles.form} onSubmit={(event) => void submit(event, close)} noValidate>
          {general ? <Banner tone="crit">{general}</Banner> : null}
          <Input
            label={t('account.passkeys.name')}
            description={t('account.passkeys.nameHint')}
            value={name}
            onChange={setName}
            maxLength={NAME_MAX}
            isRequired
            autoFocus
            errorMessage={nameError}
          />
          <div className={styles.actionsEnd}>
            <Button variant="ghost" onPress={close}>
              {t('account.security.mfaCancel')}
            </Button>
            <Button
              type="submit"
              variant="primary"
              loading={rename.isPending}
              isDisabled={name.trim() === ''}
            >
              {t('account.passkeys.save')}
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

function RemovePasskey({ passkey, onDone }: { passkey: Passkey; onDone: () => void }) {
  const t = useT();
  const [password, setPassword] = useState('');
  const remove = useMutation((api, value: string) =>
    api.public.auth.passkeys.remove(passkey.id, value),
  );

  const submit = async (event: FormEvent<HTMLFormElement>, close: () => void) => {
    event.preventDefault();
    if (remove.isPending || password === '') return;
    const result = await remove.run(password);
    if (!result) return;
    close();
    toast.ok(t('account.passkeys.removed'));
    onDone();
  };

  const passwordError = remove.error?.fieldErrors.password
    ? t('account.security.wrongPassword')
    : undefined;
  const lastFactor = remove.error?.status === 409;
  const general =
    remove.error && !passwordError && !lastFactor
      ? (remove.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <Dialog
      title={t('account.passkeys.removeTitle', { name: passkey.name })}
      description={t('account.passkeys.removeText')}
      role="alertdialog"
      size="sm"
      onOpenChange={(open) => {
        if (!open) {
          setPassword('');
          remove.reset();
        }
      }}
      trigger={
        <Button size="sm" variant="ghost">
          {t('account.passkeys.remove')}
        </Button>
      }
    >
      {(close) => (
        <form className={styles.form} onSubmit={(event) => void submit(event, close)} noValidate>
          {lastFactor ? <Banner tone="warn">{t('account.passkeys.lastFactor')}</Banner> : null}
          {general ? <Banner tone="crit">{general}</Banner> : null}
          <Input
            label={t('account.security.current')}
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={setPassword}
            isRequired
            autoFocus
            errorMessage={passwordError}
          />
          <div className={styles.actionsEnd}>
            <Button variant="ghost" onPress={close}>
              {t('account.security.mfaCancel')}
            </Button>
            <Button
              type="submit"
              variant="danger"
              loading={remove.isPending}
              isDisabled={password === ''}
            >
              {t('account.passkeys.removeConfirm')}
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
