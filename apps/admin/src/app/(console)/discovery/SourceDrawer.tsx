'use client';

import { KeyRound, Power, Save, Trash2 } from 'lucide-react';
import { useState } from 'react';

import { toApiError, type DiscoverySource, type SourceCredential } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  DefinitionList,
  Drawer,
  Input,
  Link,
  Tag,
  TimeAgo,
  useToast,
  Value,
  type TagTone,
} from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { useOnChange } from '@/components/ops/useOnChange';
import { useT } from '@/i18n/client';

import styles from './discovery.module.css';
import { switchable } from './switchable';

const ORIGIN_TONE: Record<string, TagTone> = {
  stored: 'accent',
  environment: 'info',
  unset: 'neutral',
};

/** Prefix of last_error while a source waits for a required credential (discovery runner). */
const NOT_CONFIGURED = 'not configured: ';

type T = ReturnType<typeof useT>;

/** Bounds of the server for a secret value (backend/internal/sourcecreds). */
const SECRET_MIN = 8;
const SECRET_MAX = 1024;

/**
 * The checks of the server, so the usual mistakes get a message in the language of the page.
 * The server checks again; its message is shown for anything this lets through.
 */
function checkValue(t: T, credential: SourceCredential, value: string): string | null {
  const trimmed = value.trim();
  if (trimmed === '') return t('sourceCredentials.invalid.empty');
  if (!credential.secret) return null;
  const length = [...trimmed].length;
  if (length < SECRET_MIN || length > SECRET_MAX) {
    return t('sourceCredentials.invalid.length', { min: SECRET_MIN, max: SECRET_MAX });
  }
  // eslint-disable-next-line no-control-regex
  if (/[\s\u0000-\u001f\u007f-\u009f]/u.test(trimmed)) return t('sourceCredentials.invalid.space');
  return null;
}

/** Label of a slot from the dictionary, with the English label of the server as fallback. */
export function credentialLabel(t: T, credential: SourceCredential): string {
  return t.dynamic(
    `sourceCredentials.slots.${credential.source_id}.${credential.key}.label`,
    undefined,
    credential.label,
  );
}

export interface SourceDrawerProps {
  source: DiscoverySource | null;
  credentials: SourceCredential[];
  canWrite: boolean;
  /** Opens the confirmation to switch the source on or off; left out without settings.write. */
  onSwitch?: (source: DiscoverySource) => void;
  onClose: () => void;
  /** After a credential was saved or removed: reload credentials, sources and runs. */
  onChanged: () => void;
}

/** Details of one external source and, where it has some, its credentials. */
export function SourceDrawer({
  source,
  credentials,
  canWrite,
  onSwitch,
  onClose,
  onChanged,
}: SourceDrawerProps) {
  const t = useT();
  const slots = source ? credentials.filter((entry) => entry.source_id === source.id) : [];
  return (
    <Drawer
      isOpen={source !== null}
      onOpenChange={(open) => (open ? undefined : onClose())}
      title={source?.name ?? ''}
      size="md"
    >
      {source ? (
        <div className={styles.drawer}>
          <DefinitionList
            variant="columns"
            items={[
              {
                id: 'health',
                term: t('opsTargets.discovery.columns.health'),
                value: t.dynamic(
                  `opsTargets.discovery.health.${source.health}`,
                  undefined,
                  source.health,
                ),
              },
              {
                id: 'last_sync',
                term: t('opsTargets.discovery.columns.lastSync'),
                value: <TimeAgo at={source.last_sync_at} />,
              },
              {
                id: 'interval',
                term: t('opsTargets.discovery.columns.interval'),
                value: <Value value={source.sync_interval_sec} unit="duration" />,
              },
              {
                id: 'license',
                term: t('opsTargets.discovery.columns.license'),
                value: source.license_url ? (
                  <Link href={source.license_url}>{source.license}</Link>
                ) : (
                  source.license || <Value value={null} />
                ),
              },
            ]}
          />
          {onSwitch && switchable(source) ? (
            <div className={styles.actions}>
              <Button
                size="sm"
                variant="secondary"
                iconStart={<Power />}
                onPress={() => onSwitch(source)}
              >
                {source.enabled
                  ? t('opsTargets.discovery.disable')
                  : t('opsTargets.discovery.enable')}
              </Button>
            </div>
          ) : null}
          {/* "not configured: ..." of the runner is what the credentials below explain. */}
          {source.last_error &&
          !(slots.length > 0 && source.last_error.startsWith(NOT_CONFIGURED)) ? (
            <p className={styles.error}>
              <span className={styles.term}>{t('opsTargets.discovery.columns.lastError')}</span>{' '}
              {source.last_error}
            </p>
          ) : null}
          <section className={styles.credentials} aria-labelledby="source-credentials-title">
            <h3 id="source-credentials-title" className={styles.title}>
              <KeyRound aria-hidden="true" className={styles.titleIcon} />
              {t('sourceCredentials.title')}
            </h3>
            {slots.length === 0 ? (
              <p className={styles.note}>{t('sourceCredentials.none')}</p>
            ) : (
              <>
                <p className={styles.note}>{t('sourceCredentials.intro')}</p>
                {!canWrite ? (
                  <p className={styles.note}>{t('sourceCredentials.readOnly')}</p>
                ) : null}
                {slots.map((credential) => (
                  <CredentialSlot
                    key={`${credential.source_id}/${credential.key}`}
                    credential={credential}
                    canWrite={canWrite}
                    onChanged={onChanged}
                  />
                ))}
              </>
            )}
          </section>
        </div>
      ) : null}
    </Drawer>
  );
}

function CredentialSlot({
  credential,
  canWrite,
  onChanged,
}: {
  credential: SourceCredential;
  canWrite: boolean;
  onChanged: () => void;
}) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const label = credentialLabel(t, credential);
  const initial = credential.secret ? '' : (credential.value ?? '');
  const [value, setValue] = useState(initial);
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [removing, setRemoving] = useState(false);

  // A saved or removed value comes back with the next list: the field starts over from it.
  useOnChange(
    `${credential.origin}|${credential.updated_at ?? ''}|${credential.value ?? ''}`,
    () => {
      setValue(credential.secret ? '' : (credential.value ?? ''));
      setError(null);
    },
  );

  const save = async () => {
    const problem = checkValue(t, credential, value);
    setError(problem);
    if (problem) return;
    setSaving(true);
    try {
      const result = await api.admin.discovery.credentials.set(
        credential.source_id,
        credential.key,
        {
          value,
        },
      );
      toast.ok(
        result.data.sync_started
          ? t('sourceCredentials.savedSync', { label })
          : t('sourceCredentials.saved', { label }),
      );
      if (credential.secret) setValue('');
      onChanged();
    } catch (cause) {
      const apiError = toApiError(cause);
      setError(apiError.fieldErrors.value ?? apiError.problem.detail ?? t('ops.kit.failed'));
    } finally {
      setSaving(false);
    }
  };

  const origin = credential.origin;
  const help = t.dynamic(
    `sourceCredentials.slots.${credential.source_id}.${credential.key}.help`,
    undefined,
    '',
  );

  return (
    <div className={styles.slot}>
      <div className={styles.slotHead}>
        <span className={styles.slotLabel}>{label}</span>
        <Tag
          size="sm"
          tone={
            origin === 'unset' && credential.required ? 'warn' : (ORIGIN_TONE[origin] ?? 'neutral')
          }
        >
          {t.dynamic(`sourceCredentials.origin.${origin}`, undefined, origin)}
        </Tag>
      </div>
      <p className={styles.state}>
        {t.dynamic(`sourceCredentials.state.${origin}`, { env: credential.env }, origin)}
        {credential.hint ? (
          <> {t('sourceCredentials.state.endsWith', { hint: credential.hint })}</>
        ) : null}{' '}
        {credential.required
          ? t('sourceCredentials.state.required')
          : t('sourceCredentials.state.optional')}
      </p>
      {credential.unreadable ? (
        <Banner tone="warn">{t('sourceCredentials.state.unreadable')}</Banner>
      ) : null}
      {credential.updated_at ? (
        <p className={styles.meta}>
          {t('sourceCredentials.state.updated')} <TimeAgo at={credential.updated_at} />
          {credential.updated_by?.name ? (
            <> {t('sourceCredentials.state.updatedBy', { name: credential.updated_by.name })}</>
          ) : null}
        </p>
      ) : null}
      {canWrite ? (
        <form
          className={styles.form}
          onSubmit={(event) => {
            event.preventDefault();
            if (!saving) void save();
          }}
        >
          <Input
            label={
              credential.secret
                ? t('sourceCredentials.secretLabel')
                : t('sourceCredentials.listLabel')
            }
            type={credential.secret ? 'password' : 'text'}
            value={value}
            onChange={(next) => {
              setValue(next);
              setError(null);
            }}
            placeholder={
              credential.secret ? t('sourceCredentials.secretPlaceholder') : 'route-views2'
            }
            autoComplete={credential.secret ? 'new-password' : 'off'}
            maxLength={credential.secret ? 1024 : 2048}
            mono
            errorMessage={error ?? undefined}
          />
          <div className={styles.actions}>
            <Button
              type="submit"
              size="sm"
              variant="primary"
              iconStart={<Save />}
              loading={saving}
              aria-label={t('sourceCredentials.saveFor', { label })}
            >
              {t('sourceCredentials.save')}
            </Button>
            {origin === 'stored' ? (
              <Button
                size="sm"
                variant="secondary"
                iconStart={<Trash2 />}
                onPress={() => setRemoving(true)}
              >
                {t('sourceCredentials.remove')}
              </Button>
            ) : null}
          </div>
        </form>
      ) : null}
      <p className={styles.help}>
        {help ? <>{help} </> : null}
        <Link href={credential.help_url}>{t('sourceCredentials.help')}</Link>
      </p>
      <p className={styles.meta}>
        {t.dynamic(`sourceCredentials.applies.${credential.applies}`, undefined, '')}
      </p>
      <ActionDialog
        isOpen={removing}
        onOpenChange={setRemoving}
        title={t('sourceCredentials.removeTitle')}
        description={
          <>
            {credential.env_set
              ? t('sourceCredentials.removeToEnv', { env: credential.env })
              : t('sourceCredentials.removeToNone', { env: credential.env })}
            {credential.required && !credential.env_set ? (
              <> {t('sourceCredentials.removeRequired')}</>
            ) : null}
          </>
        }
        confirmLabel={t('sourceCredentials.remove')}
        tone="danger"
        onConfirm={async () => {
          await api.admin.discovery.credentials.clear(credential.source_id, credential.key);
          onChanged();
        }}
        successMessage={t('sourceCredentials.removed', { label })}
      />
    </div>
  );
}
