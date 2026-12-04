'use client';

import { Download } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useState, type FormEvent } from 'react';

import type { ApiClient, Envelope } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  Dialog,
  downloadText,
  Input,
  PageHeader,
  Section,
  toast,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { fieldMessage } from './problems';

/** Exports of the stored data, and the deletion of the account. */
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
          <DeleteAccount staff={staff} />
        </Section>
      </div>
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

function DeleteAccount({ staff }: { staff: boolean }) {
  const t = useT();
  const router = useRouter();
  const [password, setPassword] = useState('');
  const remove = useMutation((api, value: string) => api.public.me.deleteAccount(value));

  if (staff) {
    return (
      <div className={styles.block}>
        <p className={styles.text}>{t('account.data.deleteText')}</p>
        <Banner tone="info">{t('account.data.deleteStaff')}</Banner>
      </div>
    );
  }

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (remove.isPending || password === '') return;
    const result = await remove.run(password);
    if (result) {
      toast.ok(t('account.data.deleted'));
      router.push('/');
      router.refresh();
    }
  };

  const passwordError = fieldMessage(remove.error, 'password');
  const forbidden = remove.error?.status === 403;
  const general =
    remove.error && !passwordError && !forbidden
      ? (remove.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <div className={styles.danger}>
      <p className={styles.text}>{t('account.data.deleteText')}</p>
      <div className={styles.actions}>
        <Dialog
          title={t('account.data.deleteDialog')}
          description={t('account.data.deleteDialogText')}
          role="alertdialog"
          size="sm"
          onOpenChange={(open) => {
            if (!open) {
              setPassword('');
              remove.reset();
            }
          }}
          trigger={<Button variant="danger">{t('account.data.delete')}</Button>}
        >
          {(close) => (
            <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
              {forbidden ? <Banner tone="info">{t('account.data.deleteStaff')}</Banner> : null}
              {general ? <Banner tone="crit">{general}</Banner> : null}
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
                  {t('account.data.deleteConfirm')}
                </Button>
              </div>
            </form>
          )}
        </Dialog>
      </div>
    </div>
  );
}
