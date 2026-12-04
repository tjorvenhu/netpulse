'use client';

import { X } from 'lucide-react';
import { useEffect, useState } from 'react';

import { toApiError, type NodeGroup } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Banner, Combobox, IconButton, Input, SegmentedControl, Skeleton, Textarea, type SelectItem } from '@netpulse/ui';

import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import styles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import local from './groups.module.css';
import { initialRuleState, resolveRules, RuleEditor, type RuleState } from './RuleEditor';

type Kind = 'static' | 'dynamic';

const SLUG = /^[a-z0-9][a-z0-9-]{1,62}$/;
const MEMBER_PAGE = 200;
const MAX_MEMBERS = 5000;

export interface GroupFormProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  /** The group to edit. Null creates a new one. */
  group: NodeGroup | null;
  onSaved: (group: NodeGroup) => void;
}

/** Create or edit a node group. Mounted per open, so its state starts from the group. */
export function GroupForm({ isOpen, onOpenChange, group, onSaved }: GroupFormProps) {
  const t = useT();
  const api = useApiClient();
  const [name, setName] = useState(group?.name ?? '');
  const [slug, setSlug] = useState(group?.slug ?? '');
  const [description, setDescription] = useState(group?.description ?? '');
  const [kind, setKind] = useState<Kind>(group?.kind === 'static' ? 'static' : 'dynamic');
  const [rules, setRules] = useState<RuleState>(() => initialRuleState(group?.kind === 'dynamic' ? group.rules : null));
  const [nodes, setNodes] = useState<SelectItem[] | null>(group?.kind === 'static' ? null : []);
  const [errors, setErrors] = useState<FieldErrors>({});
  const [pick, setPick] = useState<string | null>(null);

  // A static group sends its whole member list, so editing starts from all current members.
  const [loadError, setLoadError] = useState<string | null>(null);
  useEffect(() => {
    if (group?.kind !== 'static') return;
    let cancelled = false;
    void (async () => {
      try {
        const all: SelectItem[] = [];
        let cursor: string | undefined;
        do {
          const page = await api.admin.groups.members(group.id, { limit: MEMBER_PAGE, cursor });
          all.push(...page.data.map((node) => ({ id: node.id, label: node.name })));
          cursor = page.page?.next_cursor ?? undefined;
        } while (cursor && all.length < MAX_MEMBERS);
        if (!cancelled) setNodes(all);
      } catch (error) {
        if (!cancelled) setLoadError(toApiError(error).problem.detail ?? t('ops.kit.failed'));
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [api, group, t]);

  const loadNodes = async (query: string, signal: AbortSignal): Promise<SelectItem[]> => {
    const page = await api.admin.nodes.list({ q: query || undefined, limit: 20, sort: 'name' }, { signal });
    return page.data.map((node) => ({ id: node.id, label: node.name }));
  };

  const addNode = (id: string | null, items: SelectItem[]) => {
    setPick(null);
    if (!id || !nodes || nodes.some((node) => node.id === id)) return;
    const found = items.find((item) => item.id === id);
    setNodes([...nodes, found ?? { id, label: id }]);
  };
  const [lastItems, setLastItems] = useState<SelectItem[]>([]);

  const submit = async () => {
    const check: FieldErrors = {};
    if (name.trim() === '') check.name = t('opsNodes.groups.nameRequired');
    if (!group && !SLUG.test(slug.trim().toLowerCase())) check.slug = t('opsNodes.groups.slugInvalid');
    const resolved = kind === 'dynamic' ? resolveRules(rules) : null;
    if (resolved?.error) check.rules = t(`opsNodes.rules.${resolved.error}`);
    if (Object.keys(check).length > 0) throw new FormCheck(check);

    const nodeIds = kind === 'static' ? (nodes ?? []).map((node) => node.id) : undefined;
    const saved = group
      ? await api.admin.groups.update(group.id, {
          name: name.trim(),
          description: description.trim(),
          ...(kind === 'dynamic' ? { rules: resolved?.rules } : { node_ids: nodeIds ?? [] }),
        })
      : await api.admin.groups.create({
          slug: slug.trim().toLowerCase(),
          name: name.trim(),
          description: description.trim(),
          kind,
          ...(kind === 'dynamic' ? { rules: resolved?.rules } : { node_ids: nodeIds ?? [] }),
        });
    onSaved(saved.data);
  };

  const rulesError = Object.entries(errors).find(([key]) => key === 'rules' || key.startsWith('rules.'));

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={group ? t('opsNodes.groups.editTitle', { name: group.name }) : t('opsNodes.groups.createTitle')}
      submitLabel={group ? t('common.save') : t('common.create')}
      size="lg"
      onSubmit={submit}
      onFieldErrors={setErrors}
      successMessage={group ? t('opsNodes.groups.saved') : t('opsNodes.groups.created')}
      isSubmitDisabled={kind === 'static' && nodes === null}
    >
      <div className={styles.grid}>
        <Input
          label={t('opsNodes.groups.nameLabel')}
          value={name}
          onChange={setName}
          maxLength={100}
          isRequired
          autoFocus
          errorMessage={errors.name}
        />
        {group ? (
          <Input label={t('opsNodes.groups.slugLabel')} value={group.slug} mono isReadOnly />
        ) : (
          <Input
            label={t('opsNodes.groups.slugLabel')}
            description={t('opsNodes.groups.slugHint')}
            value={slug}
            onChange={setSlug}
            maxLength={63}
            mono
            isRequired
            errorMessage={errors.slug}
          />
        )}
        <Textarea
          className={styles.full}
          label={t('opsNodes.groups.descriptionLabel')}
          value={description}
          onChange={setDescription}
          rows={2}
          maxLength={500}
          errorMessage={errors.description}
        />
      </div>
      {group ? null : (
        <div className={styles.form}>
          <SegmentedControl<Kind>
            aria-label={t('opsNodes.groups.kindLabel')}
            value={kind}
            onChange={setKind}
            options={[
              { id: 'dynamic', label: t('opsNodes.groups.kinds.dynamic') },
              { id: 'static', label: t('opsNodes.groups.kinds.static') },
            ]}
          />
          <p className={styles.hint}>{t(`opsNodes.groups.kindHints.${kind}`)}</p>
        </div>
      )}
      {kind === 'dynamic' ? (
        <RuleEditor value={rules} onChange={setRules} errorMessage={rulesError ? `${rulesError[0]}: ${rulesError[1]}` : undefined} />
      ) : loadError ? (
        <Banner tone="crit">{loadError}</Banner>
      ) : nodes === null ? (
        <Skeleton variant="block" height={64} />
      ) : (
        <div className={styles.form}>
          <Combobox
            label={t('opsNodes.groups.nodeSearch')}
            placeholder={t('opsNodes.groups.nodeSearchPlaceholder')}
            loadItems={async (query, signal) => {
              const items = await loadNodes(query, signal);
              setLastItems(items);
              return items;
            }}
            selectedKey={pick}
            onSelectionChange={(id) => addNode(id, lastItems)}
            errorMessage={errors.node_ids}
            fullWidth
          />
          <p className={styles.hint}>
            {nodes.length === 0 ? t('opsNodes.groups.noNodesChosen') : t('opsNodes.groups.nodesChosen', { count: nodes.length })}
          </p>
          {nodes.length > 0 ? (
            <ul className={local.chosen}>
              {nodes.map((node) => (
                <li key={node.id} className={local.chip}>
                  {node.label}
                  <IconButton
                    size="sm"
                    label={t('opsNodes.groups.removeNode', { name: node.label })}
                    onPress={() => setNodes(nodes.filter((entry) => entry.id !== node.id))}
                  >
                    <X />
                  </IconButton>
                </li>
              ))}
            </ul>
          ) : null}
        </div>
      )}
    </FormDialog>
  );
}
