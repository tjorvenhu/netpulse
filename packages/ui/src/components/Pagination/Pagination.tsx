'use client';

import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import { ChevronLeft, ChevronRight } from 'lucide-react';

import { cx } from '../../utils/cx';
import { IconButton } from '../IconButton/IconButton';
import { Select } from '../Select/Select';
import styles from './Pagination.module.css';

export interface PaginationProps {
  /** 1-based. */
  page: number;
  pageSize: number;
  /** Rows over all pages. `null` for cursor lists: then `hasNext` decides about the next page. */
  total: number | null;
  onPageChange: (page: number) => void;
  /** Shows the page size select together with `onPageSizeChange`. */
  pageSizeOptions?: number[];
  /** The parent also decides what happens to the page, usually back to 1. */
  onPageSizeChange?: (size: number) => void;
  /** For lists without a total: whether a next page exists. */
  hasNext?: boolean;
  /** Defaults to "Pagination". Name the list when a view has more than one. */
  'aria-label'?: string;
  className?: string;
}

/** The compact pager under a table: "1 to 50 of 1,240", previous, next, optional page size. */
export function Pagination({
  page,
  pageSize,
  total,
  onPageChange,
  pageSizeOptions,
  onPageSizeChange,
  hasNext = false,
  'aria-label': ariaLabel,
  className,
}: PaginationProps) {
  const t = useSharedT();
  const fmt = useFormatters();

  const pageCount = total === null ? null : Math.max(1, Math.ceil(total / pageSize));
  const canPrevious = page > 1;
  const canNext = pageCount === null ? hasNext : page < pageCount;

  let range: string;
  if (total === null) {
    // Without a total the size of the current page is unknown: say only where we are.
    range = t('table.pagination.page', { page: fmt.integer(page) });
  } else if (total === 0) {
    range = t('table.empty');
  } else {
    const from = Math.min((page - 1) * pageSize + 1, total);
    const to = Math.min(page * pageSize, total);
    range = t('table.pagination.range', {
      from: fmt.integer(from),
      to: fmt.integer(to),
      total: fmt.integer(total),
    });
  }

  const sizes =
    pageSizeOptions && pageSizeOptions.length > 0 && onPageSizeChange
      ? [...new Set([...pageSizeOptions, pageSize])].sort((a, b) => a - b)
      : null;

  return (
    <nav aria-label={ariaLabel ?? t('table.pagination.label')} className={cx(styles.pagination, className)}>
      {sizes ? (
        <div className={styles.size}>
          <span className={styles.sizeLabel} aria-hidden="true">
            {t('table.pagination.perPage')}
          </span>
          <Select
            aria-label={t('table.pagination.perPage')}
            size="sm"
            items={sizes.map((size) => ({ id: String(size), label: fmt.integer(size) }))}
            selectedKey={String(pageSize)}
            onSelectionChange={(key) => onPageSizeChange?.(Number(key))}
          />
        </div>
      ) : null}
      <span className={styles.range} role="status">
        {range}
      </span>
      <div className={styles.buttons}>
        <IconButton
          label={t('table.pagination.previous')}
          size="sm"
          isDisabled={!canPrevious}
          onPress={() => onPageChange(page - 1)}
        >
          <ChevronLeft />
        </IconButton>
        <IconButton
          label={t('table.pagination.next')}
          size="sm"
          isDisabled={!canNext}
          onPress={() => onPageChange(page + 1)}
        >
          <ChevronRight />
        </IconButton>
      </div>
    </nav>
  );
}
