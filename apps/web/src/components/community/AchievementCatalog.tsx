'use client';

import type { AchievementCategory, AchievementDefinition } from '@netpulse/api-client';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import {
  DefinitionList,
  Distinction,
  EmptyState,
  Section,
  Tag,
  useAchievementName,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './community.module.css';

/** Order of the sections: the categories in the order of backend/internal/community/achievements.go. */
const CATEGORIES: AchievementCategory[] = [
  'founding',
  'coverage',
  'network',
  'longevity',
  'reliability',
  'quality',
];

/** Every distinction of the installation with its exact criteria, grouped by category. */
export function AchievementCatalog({ definitions }: { definitions: AchievementDefinition[] }) {
  const t = useT();
  const shared = useSharedT();
  const fmt = useFormatters();
  const achievementName = useAchievementName();

  if (definitions.length === 0) {
    return (
      <EmptyState
        title={t('community.achievements.emptyTitle')}
        description={t('community.achievements.emptyText')}
      />
    );
  }

  // A category a newer server sends still gets a section, after the known ones.
  const sections: string[] = [
    ...CATEGORIES,
    ...new Set(definitions.map((definition) => definition.category).filter((category) => !CATEGORIES.includes(category))),
  ];

  return (
    <>
      {sections.map((category) => {
        const items = definitions.filter((definition) => definition.category === category);
        if (items.length === 0) return null;
        return (
          <Section key={category} title={t.dynamic(`state.achievementCategory.${category}`, undefined, category)}>
            <ul className={styles.catalog}>
              {items.map((definition) => (
                <li key={definition.key} className={styles.catalogItem}>
                  <Distinction
                    name={achievementName(definition.key, definition.name)}
                    category={definition.category}
                    grade={definition.grades > 1 ? definition.grades : 0}
                    limited={definition.limited}
                    size="md"
                  />
                  <div className={styles.catalogText}>
                    <p>
                      {shared.dynamic(
                        `contrib.achievement.${definition.key}.description`,
                        undefined,
                        definition.description,
                      )}
                    </p>
                    <DefinitionList
                      variant="rows"
                      dense
                      items={[
                        {
                          id: 'criteria',
                          term: t('community.achievements.criteria'),
                          value: definition.criteria,
                        },
                        {
                          id: 'grades',
                          term: t('community.achievements.gradesTerm'),
                          value: (
                            <span className={styles.catalogFlags}>
                              <span>
                                {t('community.achievements.grades', { count: definition.grades })}
                              </span>
                              {definition.limited ? (
                                <Tag size="sm">{t('community.achievements.limited')}</Tag>
                              ) : null}
                            </span>
                          ),
                        },
                        {
                          id: 'held',
                          term: t('community.achievements.heldByTerm'),
                          value:
                            definition.held_by_share === null
                              ? t('community.achievements.heldByUnknown')
                              : t('community.achievements.heldBy', {
                                  share: fmt.number(definition.held_by_share, {
                                    style: 'percent',
                                    maximumFractionDigits: 0,
                                  }),
                                }),
                        },
                      ]}
                    />
                  </div>
                </li>
              ))}
            </ul>
          </Section>
        );
      })}
    </>
  );
}
