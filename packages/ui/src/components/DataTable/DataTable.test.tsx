import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { hydrateRoot, type Root } from 'react-dom/client';
import { renderToString } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';

import { DataTable } from './DataTable';
import type { DataTableColumn, DataTableProps } from './types';

interface Resolver {
  id: string;
  name: string;
  latency: number | null;
  asn: number;
}

const columns: DataTableColumn<Resolver>[] = [
  { id: 'name', header: 'Name', accessor: (row) => row.name, sortable: true },
  { id: 'latency', header: 'Latency', accessor: (row) => row.latency, sortable: true, align: 'end' },
  { id: 'asn', header: 'ASN', accessor: (row) => row.asn, mono: true },
];

const rows: Resolver[] = [
  { id: 'r1', name: 'Charlie', latency: 30, asn: 64500 },
  { id: 'r2', name: 'alpha', latency: null, asn: 64501 },
  { id: 'r3', name: 'Bravo', latency: 4, asn: 64502 },
];

function manyRows(count: number): Resolver[] {
  return Array.from({ length: count }, (_, index) => ({
    id: `r${index}`,
    name: `Resolver ${index}`,
    latency: index % 7,
    asn: 64000 + index,
  }));
}

function renderTable(props: Partial<DataTableProps<Resolver>> = {}) {
  return render(
    <DataTable<Resolver>
      aria-label="Resolvers"
      columns={columns}
      rows={rows}
      getRowId={(row) => row.id}
      {...props}
    />,
  );
}

/** The body rows, without the head row. */
function bodyRows(): HTMLElement[] {
  return screen.getAllByRole('row').slice(1);
}

function column(index: number): (string | null)[] {
  return bodyRows().map((row) => within(row).getAllByRole('gridcell')[index]?.textContent ?? null);
}

describe('DataTable sorting', () => {
  it('sorts on the client: ascending, descending, then not at all', async () => {
    const user = userEvent.setup();
    renderTable();
    const head = screen.getByRole('columnheader', { name: 'Name' });
    expect(head).toHaveAttribute('aria-sort', 'none');
    expect(column(0)).toEqual(['Charlie', 'alpha', 'Bravo']);

    await user.click(within(head).getByRole('button', { name: 'Name' }));
    expect(column(0)).toEqual(['alpha', 'Bravo', 'Charlie']);
    expect(head).toHaveAttribute('aria-sort', 'ascending');

    await user.click(within(head).getByRole('button', { name: 'Name' }));
    expect(column(0)).toEqual(['Charlie', 'Bravo', 'alpha']);
    expect(head).toHaveAttribute('aria-sort', 'descending');

    await user.click(within(head).getByRole('button', { name: 'Name' }));
    expect(column(0)).toEqual(['Charlie', 'alpha', 'Bravo']);
    expect(head).toHaveAttribute('aria-sort', 'none');
  });

  it('sorts from the keyboard and keeps missing values last in both directions', async () => {
    const user = userEvent.setup();
    renderTable();
    const button = within(screen.getByRole('columnheader', { name: 'Latency' })).getByRole('button');
    button.focus();

    await user.keyboard('{Enter}');
    expect(column(1)).toEqual(['4', '30', 'no data']);

    await user.keyboard(' ');
    expect(column(1)).toEqual(['30', '4', 'no data']);
  });

  it('only reports the change when the server sorts', async () => {
    const user = userEvent.setup();
    const onSortChange = vi.fn();
    const serverColumns: DataTableColumn<Resolver>[] = [
      { id: 'name', header: 'Name', accessor: (row) => row.name, sortable: true, sortKey: 'display_name' },
    ];
    renderTable({ columns: serverColumns, manualSorting: true, onSortChange });

    await user.click(screen.getByRole('button', { name: 'Name' }));
    expect(onSortChange).toHaveBeenCalledWith({ id: 'display_name', desc: false });
    expect(column(0)).toEqual(['Charlie', 'alpha', 'Bravo']);
    expect(screen.getByRole('columnheader', { name: 'Name' })).toHaveAttribute('aria-sort', 'ascending');

    await user.click(screen.getByRole('button', { name: 'Name' }));
    expect(onSortChange).toHaveBeenLastCalledWith({ id: 'display_name', desc: true });
  });

  it('shows a controlled sort and does not change it on its own', async () => {
    const user = userEvent.setup();
    const onSortChange = vi.fn();
    renderTable({ sort: { id: 'name', desc: true }, onSortChange });
    expect(column(0)).toEqual(['Charlie', 'Bravo', 'alpha']);

    await user.click(screen.getByRole('button', { name: 'Name' }));
    expect(onSortChange).toHaveBeenCalledWith(null);
    expect(column(0)).toEqual(['Charlie', 'Bravo', 'alpha']);
  });

  it('does not offer sorting for columns that are not sortable', () => {
    renderTable();
    const head = screen.getByRole('columnheader', { name: 'ASN' });
    expect(head).not.toHaveAttribute('aria-sort');
    expect(within(head).queryByRole('button')).not.toBeInTheDocument();
  });
});

describe('DataTable selection', () => {
  it('selects rows, shows the bulk bar with the count and clears', async () => {
    const user = userEvent.setup();
    const onSelectionChange = vi.fn();
    renderTable({
      selectable: true,
      onSelectionChange,
      bulkActions: (ids) => <button type="button">Disable {ids.length}</button>,
    });
    expect(screen.queryByText(/selected/)).not.toBeInTheDocument();

    const boxes = screen.getAllByRole('checkbox', { name: 'Select row' });
    await user.click(boxes[1]!);
    expect(onSelectionChange).toHaveBeenLastCalledWith(['r2']);
    expect(screen.getByText('1 row selected')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Disable 1' })).toBeInTheDocument();
    expect(bodyRows()[1]).toHaveAttribute('aria-selected', 'true');
    expect(bodyRows()[0]).toHaveAttribute('aria-selected', 'false');
    expect(screen.getByRole('checkbox', { name: 'Select all rows' })).toBePartiallyChecked();

    await user.click(screen.getByRole('checkbox', { name: 'Select all rows' }));
    expect(screen.getByText('3 rows selected')).toBeInTheDocument();
    // The ids keep the order in which they were selected.
    expect(onSelectionChange).toHaveBeenLastCalledWith(['r2', 'r1', 'r3']);
    expect(screen.getByRole('checkbox', { name: 'Select all rows' })).toBeChecked();

    await user.click(screen.getByRole('button', { name: 'Clear selection' }));
    expect(onSelectionChange).toHaveBeenLastCalledWith([]);
    expect(screen.queryByText(/selected/)).not.toBeInTheDocument();
    expect(bodyRows()[1]).toHaveAttribute('aria-selected', 'false');
  });

  it('selects a range with Shift and click', async () => {
    const user = userEvent.setup();
    const onSelectionChange = vi.fn();
    renderTable({ rows: manyRows(8), selectable: true, onSelectionChange });

    const boxes = screen.getAllByRole('checkbox', { name: 'Select row' });
    await user.click(boxes[1]!);
    await user.keyboard('{Shift>}');
    await user.click(boxes[4]!);
    await user.keyboard('{/Shift}');

    expect(onSelectionChange).toHaveBeenLastCalledWith(['r1', 'r2', 'r3', 'r4']);
    expect(screen.getByText('4 rows selected')).toBeInTheDocument();
  });

  it('follows a controlled selection', () => {
    renderTable({ selectable: true, selectedIds: ['r3'] });
    expect(bodyRows()[2]).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByText('1 row selected')).toBeInTheDocument();
  });
});

describe('DataTable virtualization', () => {
  it('keeps only a window of 10,000 rows in the DOM and reports the full count', () => {
    renderTable({ rows: manyRows(10_000) });
    const all = screen.getAllByRole('row');
    expect(all.length).toBeGreaterThan(10);
    expect(all.length).toBeLessThan(200);
    expect(screen.getByRole('grid', { name: 'Resolvers' })).toHaveAttribute('aria-rowcount', '10001');
    expect(all[1]).toHaveAttribute('aria-rowindex', '2');
    expect(screen.getByText('10,000 rows')).toBeInTheDocument();
  });

  it('renders the rows that fit the measured height of the scroll container', () => {
    renderTable({
      rows: manyRows(10_000),
      virtualizerOptions: {
        overscan: 2,
        observeElementRect: (_instance, callback) => callback({ width: 900, height: 32 + 10 * 36 }),
      },
    });
    // 10 rows fit below the head, the window may add one partly visible row and 2 of overscan.
    const count = bodyRows().length;
    expect(count).toBeGreaterThanOrEqual(12);
    expect(count).toBeLessThanOrEqual(14);
  });

  it('uses the total of the server for aria-rowcount and the count line', () => {
    renderTable({ totalRows: 1240 });
    expect(screen.getByRole('grid')).toHaveAttribute('aria-rowcount', '1241');
    expect(screen.getByText('3 of 1,240 rows')).toBeInTheDocument();
  });

  it('asks for more rows when the end is near', () => {
    const onLoadMore = vi.fn();
    const { rerender } = renderTable({ rows: manyRows(30), hasMore: true, onLoadMore });
    expect(onLoadMore).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('grid')).toHaveAttribute('aria-rowcount', '-1');

    rerender(
      <DataTable<Resolver>
        aria-label="Resolvers"
        columns={columns}
        rows={manyRows(30)}
        getRowId={(row) => row.id}
        hasMore
        loadingMore
        onLoadMore={onLoadMore}
      />,
    );
    expect(onLoadMore).toHaveBeenCalledTimes(1);
    expect(screen.getByText('Loading more rows')).toBeInTheDocument();
  });
});

describe('DataTable columns', () => {
  it('hides a column from the picker and persists the choice', async () => {
    const user = userEvent.setup();
    renderTable({ storageKey: 'test-picker' });
    expect(screen.getByRole('columnheader', { name: 'ASN' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Columns' }));
    await user.click(await screen.findByRole('checkbox', { name: 'ASN' }));
    // The open popover hides the rest of the page from assistive technology: close it first.
    await user.keyboard('{Escape}');

    expect(screen.getByRole('columnheader', { name: 'Name' })).toBeInTheDocument();
    expect(screen.queryByRole('columnheader', { name: 'ASN' })).not.toBeInTheDocument();
    expect(screen.getByRole('grid')).toHaveAttribute('aria-colcount', '2');
    expect(column(0)).toEqual(['Charlie', 'alpha', 'Bravo']);
    expect(bodyRows()[0]?.querySelectorAll('[role="gridcell"]')).toHaveLength(2);
    expect(JSON.parse(localStorage.getItem('np.table.test-picker') ?? '{}')).toMatchObject({
      visibility: { asn: false },
    });

    await user.click(screen.getByRole('button', { name: 'Columns' }));
    await user.click(await screen.findByRole('button', { name: 'Reset columns' }));
    await user.keyboard('{Escape}');
    expect(screen.getByRole('columnheader', { name: 'ASN' })).toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem('np.table.test-picker') ?? '{}')).not.toHaveProperty('visibility');
  });

  it('reads the stored state after mount', async () => {
    localStorage.setItem(
      'np.table.test-restore',
      JSON.stringify({ visibility: { latency: false }, sizing: { name: 240 }, dense: true }),
    );
    const { container } = renderTable({ storageKey: 'test-restore' });
    await waitFor(() =>
      expect(screen.queryByRole('columnheader', { name: 'Latency' })).not.toBeInTheDocument(),
    );
    expect(container.firstElementChild).toHaveAttribute('data-dense');
    expect(screen.getByRole('separator', { name: 'Resize column Name' })).toHaveAttribute(
      'aria-valuenow',
      '240',
    );
  });

  it('starts with defaultHidden columns hidden and never hides a column that is not hideable', async () => {
    const user = userEvent.setup();
    const custom: DataTableColumn<Resolver>[] = [
      { id: 'name', header: 'Name', accessor: (row) => row.name, hideable: false },
      { id: 'asn', header: 'ASN', accessor: (row) => row.asn, defaultHidden: true },
    ];
    renderTable({ columns: custom });
    expect(screen.queryByRole('columnheader', { name: 'ASN' })).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Columns' }));
    const box = await screen.findByRole('checkbox', { name: 'ASN' });
    expect(box).not.toBeChecked();
    expect(screen.queryByRole('checkbox', { name: 'Name' })).not.toBeInTheDocument();

    await user.click(box);
    await user.keyboard('{Escape}');
    expect(screen.getByRole('columnheader', { name: 'ASN' })).toBeInTheDocument();
  });

  it('reports visibility to a controlling parent', async () => {
    const user = userEvent.setup();
    const onColumnVisibilityChange = vi.fn();
    renderTable({ columnVisibility: { asn: false }, onColumnVisibilityChange });
    expect(screen.queryByRole('columnheader', { name: 'ASN' })).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Columns' }));
    await user.click(await screen.findByRole('checkbox', { name: 'ASN' }));
    expect(onColumnVisibilityChange).toHaveBeenCalledWith({ name: true, latency: true, asn: true });
  });

  it('resizes a column from the keyboard and keeps the width inside its limits', async () => {
    const user = userEvent.setup();
    renderTable({ storageKey: 'test-resize' });
    const handle = screen.getByRole('separator', { name: 'Resize column Name' });
    expect(handle).toHaveAttribute('aria-valuenow', '160');

    handle.focus();
    await user.keyboard('{ArrowRight}');
    expect(handle).toHaveAttribute('aria-valuenow', '168');
    await user.keyboard('{Shift>}{ArrowLeft}{/Shift}');
    expect(handle).toHaveAttribute('aria-valuenow', '136');
    await user.keyboard('{Home}');
    expect(handle).toHaveAttribute('aria-valuenow', '64');
    expect(JSON.parse(localStorage.getItem('np.table.test-resize') ?? '{}')).toMatchObject({
      sizing: { name: 64 },
    });
  });

  it('toggles the density', async () => {
    const user = userEvent.setup();
    const onDenseChange = vi.fn();
    const { container } = renderTable({ onDenseChange });
    const toggle = screen.getByRole('button', { name: 'Dense rows' });
    expect(toggle).toHaveAttribute('aria-pressed', 'false');

    await user.click(toggle);
    expect(onDenseChange).toHaveBeenCalledWith(true);
    expect(toggle).toHaveAttribute('aria-pressed', 'true');
    expect(container.firstElementChild).toHaveAttribute('data-dense');
  });
});

describe('DataTable states', () => {
  it('shows the empty state inside the frame', () => {
    renderTable({ rows: [], emptyTitle: 'No resolvers', emptyDescription: 'Add one to start.' });
    expect(screen.getByText('No resolvers')).toBeInTheDocument();
    expect(screen.getByText('Add one to start.')).toBeInTheDocument();
    expect(screen.getAllByRole('row')).toHaveLength(1);
  });

  it('falls back to the default empty title', () => {
    renderTable({ rows: [] });
    expect(screen.getByText('No rows')).toBeInTheDocument();
  });

  it('shows the error state with the words of the server and retries', async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    renderTable({
      rows: [],
      onRetry,
      error: {
        type: 'about:blank',
        title: 'Unavailable',
        status: 503,
        code: 'unavailable',
        detail: 'ClickHouse does not answer.',
      },
    });
    expect(screen.getByRole('alert')).toHaveTextContent('ClickHouse does not answer.');
    expect(screen.queryByText('No rows')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('shows skeleton rows on the first load', () => {
    const { container } = renderTable({ rows: [], loading: true });
    expect(screen.getByRole('grid')).toHaveAttribute('aria-busy', 'true');
    expect(screen.getAllByRole('row')).toHaveLength(1);
    expect(container.querySelectorAll('[data-skeleton-row]')).toHaveLength(10);
    expect(screen.queryByText('No rows')).not.toBeInTheDocument();
  });

  it('marks demo data', () => {
    const { container } = renderTable({ demo: true });
    expect(container.querySelector('[data-demo="true"]')).toBeInTheDocument();
  });

  it('renders custom cells and the row link in the first cell', () => {
    const custom: DataTableColumn<Resolver>[] = [
      { id: 'name', header: 'Name', accessor: (row) => row.name },
      { id: 'asn', header: 'ASN', cell: (row) => <b>AS{row.asn}</b> },
    ];
    renderTable({ columns: custom, rowHref: (row) => `/resolvers/${row.id}` });
    expect(screen.getByRole('link', { name: 'Charlie' })).toHaveAttribute('href', '/resolvers/r1');
    expect(screen.getByText('AS64500').tagName).toBe('B');
  });
});

describe('DataTable keyboard', () => {
  it('moves the row focus with the arrow keys, Home and End', async () => {
    const user = userEvent.setup();
    renderTable({ rows: manyRows(200) });
    const first = bodyRows()[0]!;
    expect(first).toHaveAttribute('tabindex', '0');
    expect(bodyRows()[1]).toHaveAttribute('tabindex', '-1');

    first.focus();
    await user.keyboard('{ArrowDown}');
    expect(document.activeElement).toHaveAttribute('data-index', '1');
    expect(document.activeElement).toHaveAttribute('tabindex', '0');

    await user.keyboard('{ArrowDown}{ArrowDown}{ArrowUp}');
    expect(document.activeElement).toHaveAttribute('data-index', '2');

    await user.keyboard('{End}');
    expect(document.activeElement).toHaveAttribute('data-index', '199');
    expect(document.activeElement).toHaveAttribute('aria-rowindex', '201');

    await user.keyboard('{Home}');
    expect(document.activeElement).toHaveAttribute('data-index', '0');

    await user.keyboard('{PageDown}');
    expect(Number(document.activeElement?.getAttribute('data-index'))).toBeGreaterThan(5);
  });

  it('selects with Space and runs the row action with Enter and double click', async () => {
    const user = userEvent.setup();
    const onRowAction = vi.fn();
    const onSelectionChange = vi.fn();
    renderTable({ selectable: true, onRowAction, onSelectionChange });

    bodyRows()[1]!.focus();
    await user.keyboard(' ');
    expect(onSelectionChange).toHaveBeenLastCalledWith(['r2']);

    await user.keyboard('{Enter}');
    expect(onRowAction).toHaveBeenLastCalledWith(rows[1]);

    await user.dblClick(within(bodyRows()[2]!).getByText('Bravo'));
    expect(onRowAction).toHaveBeenLastCalledWith(rows[2]);
  });

  it('returns to the current row when Tab comes back from below the table', async () => {
    const user = userEvent.setup();
    render(
      <>
        <DataTable<Resolver>
          aria-label="Resolvers"
          columns={columns}
          rows={manyRows(20)}
          getRowId={(row) => row.id}
          rowHref={(row) => `/resolvers/${row.id}`}
        />
        <button type="button">After</button>
      </>,
    );
    // A script (or a screen reader) may focus any row.
    bodyRows()[3]!.focus();
    expect(document.activeElement).toHaveAttribute('data-index', '3');

    screen.getByRole('button', { name: 'After' }).focus();
    await user.tab({ shift: true });
    expect(document.activeElement).toHaveAttribute('role', 'row');
    expect(document.activeElement).toHaveAttribute('data-index', '3');
  });

  it('follows the row link on Enter when there is no row action', async () => {
    const user = userEvent.setup();
    const followed = vi.fn((event: Event) => event.preventDefault());
    renderTable({ rowHref: (row) => `/resolvers/${row.id}` });
    screen.getByRole('link', { name: 'alpha' }).addEventListener('click', followed);

    bodyRows()[1]!.focus();
    await user.keyboard('{Enter}');
    expect(followed).toHaveBeenCalledTimes(1);
  });
});

describe('DataTable on the server', () => {
  it('renders a first window of rows without any measurement', () => {
    const html = renderToString(
      <DataTable<Resolver>
        aria-label="Resolvers"
        columns={columns}
        rows={manyRows(5000)}
        getRowId={(row) => row.id}
      />,
    );
    const rowCount = html.match(/role="row"/g)?.length ?? 0;
    // The head, the 30 rows of the first paint and the overscan.
    expect(rowCount).toBeGreaterThanOrEqual(31);
    expect(rowCount).toBeLessThan(60);
    expect(html).toContain('aria-rowcount="5001"');
  });

  it('hydrates without a mismatch and applies the stored state afterwards', async () => {
    localStorage.setItem(
      'np.table.test-hydrate',
      JSON.stringify({ dense: true, visibility: { asn: false } }),
    );
    const element = (
      <DataTable<Resolver>
        aria-label="Resolvers"
        columns={columns}
        rows={rows}
        getRowId={(row) => row.id}
        storageKey="test-hydrate"
      />
    );
    const container = document.createElement('div');
    document.body.append(container);
    container.innerHTML = renderToString(element);
    // The server knows nothing of what the browser has stored.
    expect(container.querySelector('[data-dense]')).toBeNull();
    expect(container.querySelector('[data-column-id="asn"]')).not.toBeNull();

    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
    const onRecoverableError = vi.fn();
    let root: Root | undefined;
    await act(async () => {
      root = hydrateRoot(container, element, { onRecoverableError });
    });

    expect(onRecoverableError).not.toHaveBeenCalled();
    expect(consoleError).not.toHaveBeenCalled();
    expect(container.querySelector('[data-dense]')).not.toBeNull();
    expect(container.querySelector('[data-column-id="asn"]')).toBeNull();

    act(() => root?.unmount());
    container.remove();
    consoleError.mockRestore();
  });
});
