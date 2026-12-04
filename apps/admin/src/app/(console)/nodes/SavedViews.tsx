'use client';

import { Bookmark, RotateCcw, Save, Trash2 } from 'lucide-react';
import { useState } from 'react';

import { toApiError, type SavedView, type SavedViewState } from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import {
  Button,
  Checkbox,
  Dialog,
  IconButton,
  Input,
  Popover,
  Tag,
  useConfirm,
  useToast,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './nodes.module.css';
import { readSavedViewState, SAVED_VIEW_SCOPE } from './view-state';

const VIEWS_KEY = `admin/saved-views?scope=${SAVED_VIEW_SCOPE}`;

export interface SavedViewsProps {
  /** The state of the table right now, for "Save current view". */
  currentState: () => SavedViewState;
  /** Applies a saved view, or the defaults with `null`. */
  onApply: (state: SavedViewState | null) => void;
}

/** The "Views" control of the node list: apply, save and delete saved views of the API. */
export function SavedViews({ currentState, onApply }: SavedViewsProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const confirm = useConfirm();
  const views = useQuery(
    VIEWS_KEY,
    (client, signal) => client.admin.savedViews.list(SAVED_VIEW_SCOPE, { signal }),
    {
      revalidateOnFocus: false,
    },
  );

  const [saveOpen, setSaveOpen] = useState(false);

  const remove = async (view: SavedView) => {
    const ok = await confirm({
      title: t('nodes.views.deleteTitle', { name: view.name }),
      description: t('nodes.views.deleteText'),
      confirmLabel: t('nodes.views.delete'),
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await api.admin.savedViews.remove(view.id);
      toast.ok(t('nodes.views.deletedToast'));
    } catch (error) {
      toast.error(t('nodes.views.deleteFailed'), toApiError(error).problem.detail);
    } finally {
      void views.reload();
    }
  };

  const list = views.data;

  return (
    <>
      <Popover
        aria-label={t('nodes.views.saved')}
        placement="bottom end"
        width={320}
        trigger={<Button iconStart={<Bookmark />}>{t('nodes.views.button')}</Button>}
      >
        {(close) => (
          <div className={styles.views}>
            <p className={`np-label ${styles.viewsTitle}`}>{t('nodes.views.saved')}</p>
            {views.error && !list ? (
              <p className={styles.viewsNote} role="alert">
                {t('nodes.views.failed')}
              </p>
            ) : list === undefined ? (
              <p className={styles.viewsNote}>{t('common.loading')}</p>
            ) : list.length === 0 ? (
              <p className={styles.viewsNote}>{t('nodes.views.none')}</p>
            ) : (
              <ul className={styles.viewList}>
                {list.map((view) => (
                  <li key={view.id} className={styles.viewRow}>
                    <Button
                      variant="ghost"
                      size="sm"
                      className={styles.viewApply}
                      onPress={() => {
                        onApply(readSavedViewState(view.query));
                        close();
                      }}
                    >
                      {view.name}
                    </Button>
                    {!view.own ? (
                      <Tag
                        size="sm"
                        title={t('nodes.views.byOwnerHint', { name: view.owner_name })}
                      >
                        {t('nodes.views.byOwner', { name: view.owner_name })}
                      </Tag>
                    ) : view.shared ? (
                      <Tag size="sm" title={t('nodes.views.shared')}>
                        {t('nodes.views.sharedTag')}
                      </Tag>
                    ) : null}
                    {view.own ? (
                      <IconButton
                        size="sm"
                        label={`${t('nodes.views.delete')}: ${view.name}`}
                        onPress={() => {
                          close();
                          void remove(view);
                        }}
                      >
                        <Trash2 />
                      </IconButton>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}
            <div className={styles.viewsFooter}>
              <Button
                variant="ghost"
                size="sm"
                iconStart={<Save />}
                onPress={() => {
                  close();
                  setSaveOpen(true);
                }}
              >
                {t('nodes.views.save')}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                iconStart={<RotateCcw />}
                onPress={() => {
                  onApply(null);
                  close();
                }}
              >
                {t('nodes.views.reset')}
              </Button>
            </div>
          </div>
        )}
      </Popover>
      {saveOpen ? (
        <SaveViewDialog
          onClose={() => setSaveOpen(false)}
          onSave={async (name, shared) => {
            await api.admin.savedViews.create({
              scope: SAVED_VIEW_SCOPE,
              name,
              shared,
              query: { ...currentState() },
            });
            toast.ok(t('nodes.views.savedToast'));
            void views.reload();
          }}
        />
      ) : null}
    </>
  );
}

interface SaveViewDialogProps {
  onClose: () => void;
  /** Rejects with the error of the API. */
  onSave: (name: string, shared: boolean) => Promise<void>;
}

function SaveViewDialog({ onClose, onSave }: SaveViewDialogProps) {
  const t = useT();
  const [name, setName] = useState('');
  const [shared, setShared] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async () => {
    if (name.trim() === '') {
      setError(t('nodes.views.nameRequired'));
      return;
    }
    setSaving(true);
    setError(null);
    try {
      await onSave(name.trim(), shared);
      onClose();
    } catch (cause) {
      const problem = toApiError(cause).problem;
      const field = problem.errors?.find((entry) => entry.field === 'name');
      setError(field?.message ?? problem.detail ?? t('ui.error.generic'));
      setSaving(false);
    }
  };

  return (
    <Dialog
      isOpen
      onOpenChange={(open) => {
        if (!open && !saving) onClose();
      }}
      title={t('nodes.views.saveTitle')}
      description={t('nodes.views.saveText')}
      size="sm"
      isDismissable={!saving}
      isKeyboardDismissDisabled={saving}
      hideCloseButton
      footer={
        <>
          <Button variant="ghost" isDisabled={saving} onPress={onClose}>
            {t('common.cancel')}
          </Button>
          <Button variant="primary" type="submit" form="np-save-view" loading={saving}>
            {t('common.save')}
          </Button>
        </>
      }
    >
      <form
        id="np-save-view"
        className={styles.saveForm}
        onSubmit={(event) => {
          event.preventDefault();
          void submit();
        }}
      >
        <Input
          label={t('nodes.views.name')}
          value={name}
          onChange={(value) => {
            setName(value);
            setError(null);
          }}
          errorMessage={error ?? undefined}
          isRequired
          autoFocus
        />
        <Checkbox isSelected={shared} onChange={setShared}>
          {t('nodes.views.shared')}
        </Checkbox>
      </form>
    </Dialog>
  );
}
