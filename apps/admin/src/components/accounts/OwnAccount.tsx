'use client';

import { useState, type FormEvent, type ReactNode } from 'react';

import {
  createPasskey,
  isDemoMode,
  PasskeyError,
  toApiError,
  type ApiError,
  type PasskeyRegistered,
  type Problem,
  type SessionInfo,
  type TOTPSetup,
} from '@netpulse/api-client';
import { useApiClient, useMutation } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  Dialog,
  Input,
  RecoveryCodeList,
  TotpSecret,
  useToast,
} from '@netpulse/ui';

import { FormDialog, fieldErrors } from '@/components/work/FormDialog';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './ownAccount.module.css';

/** Password, authenticator app, passkey and recovery codes of the own account. */

const PASSWORD_MAX = 128;
const PASSKEY_NAME_MAX = 60;

type Translate = ReturnType<typeof useT>;

/**
 * The API words its field messages in English and names a weak new password as the field
 * "password". Known rules get the words of the dictionary, anything else the words of the API.
 */
function passwordErrors(t: Translate, error: ApiError | undefined) {
  const current = error?.fieldErrors.current_password;
  const next = error?.fieldErrors.new_password ?? error?.fieldErrors.password;
  const nextText = (message: string) => {
    if (/at least/i.test(message)) return t('security.change.tooShort');
    if (/at most/i.test(message)) return t('security.change.tooLong');
    if (/email/i.test(message)) return t('security.change.sameAsEmail');
    if (/different/i.test(message)) return t('security.change.sameAsBefore');
    return message;
  };
  const fields = {
    current: current ? t('security.change.wrongCurrent') : undefined,
    next: next ? nextText(next) : undefined,
  };
  const general =
    error && !fields.current && !fields.next
      ? error.problem.detail || error.problem.title
      : null;
  return { ...fields, general };
}

export interface PasswordFormProps {
  /** The first sign-in: the current password is the one-time password of the installation. */
  firstSignIn?: boolean;
  onChanged: (session: SessionInfo) => void;
}

/** Current password, new password twice. A change ends the other sessions of the account. */
export function PasswordForm({ firstSignIn = false, onChanged }: PasswordFormProps) {
  const t = useT();
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [repeat, setRepeat] = useState('');
  const [mismatch, setMismatch] = useState(false);
  const change = useMutation((client, body: { current_password: string; new_password: string }) =>
    client.admin.auth.passwordChange(body),
  );

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (change.isPending || current === '' || next === '' || repeat === '') return;
    if (next !== repeat) {
      setMismatch(true);
      return;
    }
    setMismatch(false);
    const result = await change.run({ current_password: current, new_password: next });
    if (!result) return;
    setCurrent('');
    setNext('');
    setRepeat('');
    onChanged(result.data);
  };

  const errors = passwordErrors(t, change.error);

  return (
    <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
      {errors.general ? (
        <Banner tone="crit" title={t('work.failed')}>
          {errors.general}
        </Banner>
      ) : null}
      <Input
        name="current_password"
        label={firstSignIn ? t('security.change.currentFirst') : t('security.change.current')}
        description={firstSignIn ? t('security.change.currentFirstHint') : undefined}
        type="password"
        autoComplete="current-password"
        value={current}
        onChange={setCurrent}
        isRequired
        isDisabled={change.isPending}
        errorMessage={errors.current}
      />
      <Input
        name="new_password"
        label={t('security.change.next')}
        description={t('security.change.nextHint')}
        type="password"
        autoComplete="new-password"
        value={next}
        onChange={setNext}
        maxLength={PASSWORD_MAX}
        isRequired
        isDisabled={change.isPending}
        errorMessage={errors.next}
      />
      <Input
        name="repeat_password"
        label={t('security.change.repeat')}
        type="password"
        autoComplete="new-password"
        value={repeat}
        onChange={(value) => {
          setRepeat(value);
          if (mismatch) setMismatch(false);
        }}
        maxLength={PASSWORD_MAX}
        isRequired
        isDisabled={change.isPending}
        errorMessage={mismatch ? t('security.change.mismatch') : undefined}
      />
      <div className={styles.actions}>
        <Button
          type="submit"
          variant={firstSignIn ? 'primary' : 'secondary'}
          loading={change.isPending}
          isDisabled={current === '' || next === '' || repeat === ''}
        >
          {t('security.change.submit')}
        </Button>
      </div>
    </form>
  );
}

export interface AppSetupProps {
  /** Turned on. The recovery codes come with it, shown once. */
  onEnabled: (codes: string[]) => void;
  /** Shown next to the start button, e.g. why the account needs a factor. */
  intro?: ReactNode;
}

/** Setting up an authenticator app: key and setup link, then the first code turns it on. */
export function AppSetup({ onEnabled, intro }: AppSetupProps) {
  const t = useT();
  const [setup, setSetup] = useState<TOTPSetup | null>(null);
  const [code, setCode] = useState('');
  const start = useMutation((client) => client.admin.auth.mfaSetup());
  const enable = useMutation((client, value: string) => client.admin.auth.mfaEnable(value));
  const value = code.replace(/\s+/g, '');

  if (!setup) {
    return (
      <div className={styles.block}>
        {intro}
        {start.error ? (
          <Banner tone="crit" title={t('work.failed')}>
            {start.error.problem.detail || start.error.problem.title}
          </Banner>
        ) : null}
        <div className={styles.actions}>
          <Button
            variant="primary"
            loading={start.isPending}
            onPress={() => {
              void start.run(undefined).then((result) => {
                if (result) setSetup(result.data);
              });
            }}
          >
            {t('security.app.start')}
          </Button>
        </div>
      </div>
    );
  }

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (enable.isPending || value.length !== 6) return;
    const result = await enable.run(value);
    if (result) onEnabled(result.data.recovery_codes);
  };

  const failed = enable.error
    ? enable.error.fieldErrors.code
      ? t('security.app.failed')
      : enable.error.problem.detail || enable.error.problem.title
    : undefined;

  return (
    <form className={styles.block} onSubmit={(event) => void submit(event)} noValidate>
      <ol className={styles.steps}>
        <li>
          <span>{t('security.app.step1')}</span>
          <TotpSecret secret={setup.secret} uri={setup.provisioning_uri} />
        </li>
        <li>
          <span>{t('security.app.step2')}</span>
          <div className={styles.narrow}>
            <Input
              name="code"
              label={t('security.app.code')}
              value={code}
              onChange={setCode}
              inputMode="numeric"
              autoComplete="one-time-code"
              mono
              maxLength={7}
              isRequired
              isDisabled={enable.isPending}
              errorMessage={failed}
            />
          </div>
        </li>
      </ol>
      <div className={styles.actions}>
        <Button
          type="submit"
          variant="primary"
          loading={enable.isPending}
          isDisabled={value.length !== 6}
        >
          {t('security.app.enable')}
        </Button>
        <Button
          variant="ghost"
          isDisabled={enable.isPending}
          onPress={() => {
            setSetup(null);
            setCode('');
            enable.reset();
          }}
        >
          {t('security.app.cancel')}
        </Button>
      </div>
    </form>
  );
}

export interface RecoveryCodesProps {
  codes: string[];
  brandName: string;
  /** What the codes are for and where to keep them. Default: the words of the security page. */
  instruction?: string;
  /** The button that confirms the codes are stored. */
  doneLabel: string;
  onDone: () => void;
}

/** Recovery codes that were just created, with what to do with them. */
export function RecoveryCodes({
  codes,
  brandName,
  instruction,
  doneLabel,
  onDone,
}: RecoveryCodesProps) {
  const t = useT();
  const fmt = useFormatters();
  return (
    <div className={styles.block}>
      <Banner tone="warn">{instruction ?? t('security.codes.text')}</Banner>
      <RecoveryCodeList
        codes={codes}
        fileHeading={t('security.codes.file', { brand: brandName, date: fmt.date(new Date()) })}
        actions={
          <Button variant="primary" onPress={onDone}>
            {doneLabel}
          </Button>
        }
      />
    </div>
  );
}

/** New recovery codes after a code of the app. The old ones stop working. */
export function RenewCodesDialog({
  isOpen,
  onOpenChange,
  onRenewed,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onRenewed: (codes: string[]) => void;
}) {
  const t = useT();
  const api = useApiClient();
  const [code, setCode] = useState('');
  const value = code.replace(/\s+/g, '');

  const submit = async () => {
    const result = await api.admin.auth.mfaRecoveryCodes(value);
    setCode('');
    onRenewed(result.data.recovery_codes);
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={(open) => {
        if (!open) setCode('');
        onOpenChange(open);
      }}
      title={t('security.app.renewTitle')}
      description={t('security.app.renewText')}
      submitLabel={t('security.app.renewSubmit')}
      onSubmit={submit}
      canSubmit={value.length === 6}
    >
      {(errors) => (
        <Input
          label={t('security.app.code')}
          value={code}
          onChange={setCode}
          inputMode="numeric"
          autoComplete="one-time-code"
          mono
          maxLength={7}
          isRequired
          errorMessage={errors.code ? t('security.app.failed') : undefined}
        />
      )}
    </FormDialog>
  );
}

export function RecoveryCodesDialog({
  codes,
  brandName,
  onClose,
}: {
  codes: string[] | null;
  brandName: string;
  onClose: () => void;
}) {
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
      hideCloseButton
    >
      {codes ? (
        <RecoveryCodes
          codes={codes}
          brandName={brandName}
          doneLabel={t('security.codes.done')}
          onDone={onClose}
        />
      ) : null}
    </Dialog>
  );
}

export interface AddPasskeyDialogProps {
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
export function AddPasskeyDialog({
  isOpen,
  onOpenChange,
  onUnavailable,
  onAdded,
}: AddPasskeyDialogProps) {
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
          maxLength={PASSKEY_NAME_MAX}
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
