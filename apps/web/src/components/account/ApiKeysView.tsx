'use client';

import { KeyRound } from 'lucide-react';
import { useState, type FormEvent } from 'react';

import type { ApiKey, ApiKeyCreate, ApiKeyScope, CreatedAPIKey } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  Checkbox,
  CodeBlock,
  CopyButton,
  Dialog,
  EmptyState,
  ErrorState,
  Input,
  PageHeader,
  Section,
  Select,
  Skeleton,
  Tag,
  TimeAgo,
  toast,
  useConfirm,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { fieldMessage } from './problems';
import { useFreshQuery } from './useFreshQuery';

const KEYS_KEY = 'me/api-keys';
const EXPIRY_DAYS = { never: null, d30: 30, d90: 90, y1: 365 } as const;
type Expiry = keyof typeof EXPIRY_DAYS;
const DAY_MS = 86_400_000;

type KeyStatus = 'active' | 'revoked' | 'expired';

function statusOf(key: ApiKey, now: number): KeyStatus {
  if (key.revoked_at !== null) return 'revoked';
  if (key.expires_at !== null && Date.parse(key.expires_at) <= now) return 'expired';
  return 'active';
}

/** The own API keys: list, create (the key is shown once), replace, revoke. */
export function ApiKeysView() {
  const t = useT();
  const keys = useFreshQuery(KEYS_KEY, (api, signal) => api.public.me.apiKeys.list({ signal }));
  const [created, setCreated] = useState<CreatedAPIKey | null>(null);
  const onCreated = (key: CreatedAPIKey) => {
    setCreated(key);
    void keys.reload();
  };

  return (
    <>
      <PageHeader
        title={t('apiKeys.title')}
        description={t('apiKeys.description')}
        demo={keys.meta?.demo}
      />
      <div className={styles.columns}>
        <Section title={t('apiKeys.listTitle')}>
          {keys.data ? (
            <KeyList
              keys={keys.data}
              asOf={Date.parse(keys.meta?.generated_at ?? '')}
              onChange={() => void keys.reload()}
              onCreated={onCreated}
            />
          ) : keys.error ? (
            <ErrorState problem={keys.error.problem} onRetry={() => void keys.reload()} />
          ) : (
            <Skeleton height={160} />
          )}
        </Section>
        <div className="np-stack">
          <Section title={t('apiKeys.createTitle')}>
            <CreateForm onCreated={onCreated} />
          </Section>
          <div className={styles.block}>
            <p className={styles.text}>{t('apiKeys.intro')}</p>
            <p className={styles.text}>{t('apiKeys.usage')}</p>
            <CodeBlock code="Authorization: Bearer np_<prefix>_<secret>" copy={false} />
          </div>
        </div>
      </div>
      <Dialog
        title={t('apiKeys.createdTitle')}
        description={t('apiKeys.createdText')}
        isOpen={created !== null}
        onOpenChange={(open) => {
          if (!open) setCreated(null);
        }}
        isDismissable={false}
        hideCloseButton
        size="md"
        footer={(close) => (
          <Button variant="primary" onPress={close}>
            {t('apiKeys.done')}
          </Button>
        )}
      >
        {created ? (
          <div className={styles.key} aria-label={t('apiKeys.createdLabel')}>
            <span className={styles.secret}>{created.key}</span>
            <CopyButton value={created.key} label={t('apiKeys.createdLabel')} />
          </div>
        ) : null}
      </Dialog>
    </>
  );
}

function CreateForm({ onCreated }: { onCreated: (key: CreatedAPIKey) => void }) {
  const t = useT();
  const [name, setName] = useState('');
  const [explore, setExplore] = useState(false);
  const [expiry, setExpiry] = useState<Expiry>('never');
  const create = useMutation((api, body: ApiKeyCreate) => api.public.me.apiKeys.create(body));

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (create.isPending || name.trim() === '') return;
    const days = EXPIRY_DAYS[expiry];
    const scopes: ApiKeyScope[] = explore ? ['read', 'explore'] : ['read'];
    const result = await create.run({
      name: name.trim(),
      scopes,
      expires_at: days === null ? null : new Date(Date.now() + days * DAY_MS).toISOString(),
    });
    if (result) {
      setName('');
      setExplore(false);
      setExpiry('never');
      onCreated(result.data);
    }
  };

  const nameError = fieldMessage(create.error, 'name');
  const expiryError = fieldMessage(create.error, 'expires_at');
  const general =
    create.error && !nameError && !expiryError
      ? (create.error.problem.detail ?? t('ui.error.generic'))
      : null;

  return (
    <form className={styles.formWide} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <Input
        label={t('apiKeys.name')}
        description={t('apiKeys.nameHint')}
        value={name}
        onChange={setName}
        maxLength={80}
        isRequired
        errorMessage={nameError}
      />
      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('apiKeys.scopes')}</legend>
        <Checkbox isSelected isDisabled>
          {t('apiKeys.scopeRead')}
        </Checkbox>
        <Checkbox isSelected={explore} onChange={setExplore}>
          {t('apiKeys.scopeExplore')}
        </Checkbox>
      </fieldset>
      <Select<Expiry>
        label={t('apiKeys.expires')}
        selectedKey={expiry}
        onSelectionChange={setExpiry}
        errorMessage={expiryError}
        items={(Object.keys(EXPIRY_DAYS) as Expiry[]).map((id) => ({
          id,
          label: t(`apiKeys.expiry.${id}`),
        }))}
      />
      <p className={styles.quiet}>{t('apiKeys.limit')}</p>
      <div className={styles.actions}>
        <Button
          type="submit"
          variant="primary"
          iconStart={<KeyRound aria-hidden="true" />}
          loading={create.isPending}
          isDisabled={name.trim() === ''}
        >
          {t('apiKeys.create')}
        </Button>
      </div>
    </form>
  );
}

const STATUS_TONE: Record<KeyStatus, 'accent' | 'neutral' | 'warn'> = {
  active: 'accent',
  revoked: 'neutral',
  expired: 'warn',
};

function KeyList({
  keys,
  asOf,
  onChange,
  onCreated,
}: {
  keys: ApiKey[];
  /** Time of the answer (meta.generated_at): a key is expired relative to it. */
  asOf: number;
  onChange: () => void;
  onCreated: (key: CreatedAPIKey) => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const confirm = useConfirm();
  const revoke = useMutation((api, id: string) => api.public.me.apiKeys.revoke(id));
  const rotate = useMutation((api, id: string) => api.public.me.apiKeys.rotate(id));

  if (keys.length === 0) {
    return (
      <EmptyState title={t('apiKeys.emptyTitle')} description={t('apiKeys.emptyText')} compact />
    );
  }

  const end = async (key: ApiKey) => {
    const confirmed = await confirm({
      title: t('apiKeys.revokeConfirm', { name: key.name }),
      description: t('apiKeys.revokeText'),
      confirmLabel: t('apiKeys.revoke'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await revoke.run(key.id);
    if (!result) {
      toast.error(revoke.error?.problem.detail ?? t('ui.error.generic'));
      return;
    }
    toast.ok(t('apiKeys.revoked'));
    onChange();
  };

  const replace = async (key: ApiKey) => {
    const confirmed = await confirm({
      title: t('apiKeys.rotateConfirm', { name: key.name }),
      description: t('apiKeys.rotateText'),
      confirmLabel: t('apiKeys.rotate'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await rotate.run(key.id);
    if (!result) {
      toast.error(rotate.error?.problem.detail ?? t('ui.error.generic'));
      onChange();
      return;
    }
    onCreated(result.data);
  };

  const busy = revoke.isPending || rotate.isPending;
  return (
    <ul className={styles.list} aria-label={t('apiKeys.listLabel')}>
      {keys.map((key) => {
        const status = statusOf(key, asOf);
        return (
          <li key={key.id}>
            <div className={styles.listMain}>
              <span className={styles.flags}>
                <span>{key.name}</span>
                <Tag size="sm" tone={STATUS_TONE[status]}>
                  {t(`apiKeys.status.${status}`)}
                </Tag>
                {key.scopes.map((scope) => (
                  <Tag key={scope} size="sm" mono>
                    {scope}
                  </Tag>
                ))}
              </span>
              <span className={styles.listDetail}>
                {t('apiKeys.prefix')} <span className="np-mono">np_{key.prefix}_</span>,{' '}
                {t('apiKeys.rate', { rate: key.rate_limit_per_min })}
              </span>
              <span className={styles.listDetail}>
                {key.last_used_at ? (
                  <>
                    {t('apiKeys.lastUsed')} <TimeAgo at={key.last_used_at} />.
                  </>
                ) : (
                  `${t('apiKeys.neverUsed')}.`
                )}{' '}
                {key.expires_at
                  ? t('apiKeys.expiresAt', { date: fmt.date(key.expires_at) })
                  : t('apiKeys.noExpiry')}
                . {t('apiKeys.created', { date: fmt.date(key.created_at) })}.
              </span>
            </div>
            {status === 'active' ? (
              <div className={styles.actions}>
                <Button
                  size="sm"
                  variant="ghost"
                  onPress={() => void replace(key)}
                  isDisabled={busy}
                >
                  {t('apiKeys.rotate')}
                </Button>
                <Button size="sm" variant="ghost" onPress={() => void end(key)} isDisabled={busy}>
                  {t('apiKeys.revoke')}
                </Button>
              </div>
            ) : (
              <span />
            )}
          </li>
        );
      })}
    </ul>
  );
}
