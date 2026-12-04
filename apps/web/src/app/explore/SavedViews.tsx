'use client';

import { Pencil, Save, Trash2 } from 'lucide-react';
import { useMemo, useState, type FormEvent } from 'react';

import type { UserSavedView } from '@netpulse/api-client';
import { useMutation, useQuery } from '@netpulse/api-client/react';
import { Banner, Button, Dialog, IconButton, Input, Link, Select, toast, useConfirm } from '@netpulse/ui';

import { fieldMessage } from '@/components/account/problems';
import { useT } from '@/i18n/client';

import styles from './explore.module.css';
import { fromViewQuery, toViewQuery, type ExploreState } from './exploreState';

/** The server keeps at most this many views per account (account.MaxSavedViews). */
const MAX_VIEWS = 50;
const VIEWS_KEY = 'me/saved-views?scope=explore';

type NameDialog = { mode: 'create' } | { mode: 'rename'; view: UserSavedView } | null;

interface SavedViewsProps {
  signedIn: boolean;
  state: ExploreState;
  onLoad: (state: ExploreState) => void;
}

/** Save, open, rename and delete Explore views of the signed-in account. */
export function SavedViews({ signedIn, state, onLoad }: SavedViewsProps) {
  const t = useT();
  if (!signedIn) {
    return (
      <p className={styles.quiet}>
        {t('explore.views.signInHint')} <Link href="/login?next=/explore">{t('explore.views.signIn')}</Link>
      </p>
    );
  }
  return <SavedViewsBar state={state} onLoad={onLoad} />;
}

function SavedViewsBar({ state, onLoad }: Omit<SavedViewsProps, 'signedIn'>) {
  const t = useT();
  const confirm = useConfirm();
  const views = useQuery(VIEWS_KEY, (api, signal) =>
    api.public.me.savedViews.list({ scope: 'explore', limit: MAX_VIEWS }, { signal }),
  );
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [dialog, setDialog] = useState<NameDialog>(null);
  const update = useMutation((api, view: UserSavedView) =>
    api.public.me.savedViews.update(view.id, { query: toViewQuery(state) }),
  );
  const remove = useMutation((api, id: string) => api.public.me.savedViews.remove(id));

  const list = views.data;
  const selected = list?.find((view) => view.id === selectedId) ?? null;
  const full = (list?.length ?? 0) >= MAX_VIEWS;
  const items = useMemo(() => (list ?? []).map((view) => ({ id: view.id, label: view.name })), [list]);

  const open = (id: string) => {
    const view = list?.find((entry) => entry.id === id);
    if (!view) return;
    setSelectedId(id);
    onLoad(fromViewQuery(view.query, state));
    toast.ok(t('explore.views.loaded', { name: view.name }));
  };

  const saveChanges = async (view: UserSavedView) => {
    const result = await update.run(view);
    if (!result) {
      toast.error(update.error?.problem.detail ?? t('ui.error.generic'));
      return;
    }
    toast.ok(t('explore.views.updated'));
    void views.reload();
  };

  const drop = async (view: UserSavedView) => {
    const confirmed = await confirm({
      title: t('explore.views.removeConfirm', { name: view.name }),
      description: t('explore.views.removeText'),
      confirmLabel: t('explore.views.remove'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await remove.run(view.id);
    if (!result) {
      toast.error(remove.error?.problem.detail ?? t('ui.error.generic'));
      return;
    }
    setSelectedId(null);
    toast.ok(t('explore.views.removed'));
    void views.reload();
  };

  const busy = update.isPending || remove.isPending;
  return (
    <div className={styles.views} role="group" aria-label={t('explore.views.toolbar')}>
      {views.error && !list ? (
        <Banner tone="warn">{t('explore.views.loadError')}</Banner>
      ) : (
        <Select
          label={t('explore.views.label')}
          placeholder={t('explore.views.placeholder')}
          items={items}
          selectedKey={selected?.id ?? null}
          onSelectionChange={open}
          isDisabled={!list || list.length === 0}
          size="sm"
        />
      )}
      <div className={styles.viewActions}>
        <Button size="sm" variant="secondary" iconStart={<Save aria-hidden="true" />} onPress={() => setDialog({ mode: 'create' })} isDisabled={full}>
          {t('explore.views.save')}
        </Button>
        {selected ? (
          <>
            <Button size="sm" variant="secondary" onPress={() => void saveChanges(selected)} loading={update.isPending} isDisabled={busy}>
              {t('explore.views.update')}
            </Button>
            <IconButton size="sm" label={t('explore.views.rename')} onPress={() => setDialog({ mode: 'rename', view: selected })} isDisabled={busy}>
              <Pencil aria-hidden="true" />
            </IconButton>
            <IconButton size="sm" label={t('explore.views.remove')} onPress={() => void drop(selected)} isDisabled={busy}>
              <Trash2 aria-hidden="true" />
            </IconButton>
          </>
        ) : null}
      </div>
      {full ? <p className={styles.quiet}>{t('explore.views.full', { count: list?.length ?? 0, max: MAX_VIEWS })}</p> : null}
      {dialog ? (
        <NameDialogView
          key={dialog.mode === 'rename' ? dialog.view.id : 'create'}
          dialog={dialog}
          state={state}
          onClose={() => setDialog(null)}
          onDone={(view) => {
            setSelectedId(view.id);
            setDialog(null);
            void views.reload();
          }}
        />
      ) : null}
    </div>
  );
}

function NameDialogView({
  dialog,
  state,
  onClose,
  onDone,
}: {
  dialog: NonNullable<NameDialog>;
  state: ExploreState;
  onClose: () => void;
  onDone: (view: UserSavedView) => void;
}) {
  const t = useT();
  const [name, setName] = useState(dialog.mode === 'rename' ? dialog.view.name : '');
  const save = useMutation((api, value: string) =>
    dialog.mode === 'rename'
      ? api.public.me.savedViews.update(dialog.view.id, { name: value })
      : api.public.me.savedViews.create({ scope: 'explore', name: value, query: toViewQuery(state) }),
  );

  const submit = async (event?: FormEvent<HTMLFormElement>) => {
    event?.preventDefault();
    if (save.isPending || name.trim() === '') return;
    const result = await save.run(name.trim());
    if (!result) return;
    toast.ok(t(dialog.mode === 'rename' ? 'explore.views.renamed' : 'explore.views.saved'));
    onDone(result.data);
  };

  const taken = save.error?.status === 409 && save.error.fieldErrors.name !== undefined;
  const nameError = taken ? t('explore.views.nameTaken') : fieldMessage(save.error, 'name');
  const general = save.error && !nameError ? (save.error.problem.detail ?? t('ui.error.generic')) : null;

  return (
    <Dialog
      title={t(dialog.mode === 'rename' ? 'explore.views.renameTitle' : 'explore.views.saveTitle')}
      description={dialog.mode === 'create' ? t('explore.views.saveText') : undefined}
      isOpen
      onOpenChange={(isOpen) => {
        if (!isOpen) onClose();
      }}
      isKeyboardDismissDisabled={save.isPending}
      size="sm"
      footer={(close) => (
        <>
          <Button variant="secondary" onPress={close} isDisabled={save.isPending}>
            {t('explore.views.cancel')}
          </Button>
          <Button variant="primary" onPress={() => void submit()} loading={save.isPending} isDisabled={name.trim() === ''}>
            {t(dialog.mode === 'rename' ? 'explore.views.rename' : 'explore.views.save')}
          </Button>
        </>
      )}
    >
      <form className={styles.dialogForm} onSubmit={(event) => void submit(event)} noValidate>
        {general ? <Banner tone="crit">{general}</Banner> : null}
        <Input label={t('explore.views.name')} value={name} onChange={setName} maxLength={80} isRequired autoFocus errorMessage={nameError} />
      </form>
    </Dialog>
  );
}
