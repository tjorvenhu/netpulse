'use client';

import { Download } from 'lucide-react';
import { useMemo, useState } from 'react';

import {
  AsnLabel,
  Button,
  CodeBlock,
  CountryLabel,
  cx,
  DataTable,
  downloadText,
  FilterBar,
  NodeStatusMark,
  NodeStatusText,
  Pagination,
  SegmentedControl,
  Tag,
  TimeAgo,
  toast,
  toCsv,
  useConfirm,
  Value,
  type CsvColumn,
  type DataTableColumn,
  type DataTableSort,
  type FilterDefinition,
} from '@netpulse/ui';
import { Sparkline } from '@netpulse/ui/charts';

import {
  iso,
  NO_NODES,
  NODE_STATUSES,
  PROBLEM_UNAVAILABLE,
  SAMPLE_NODES,
  type SampleNode,
} from '../fixtures';
import { useLoadedAt, Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

function Heartbeat({ minutesAgo }: { minutesAgo: number | null }) {
  const loadedAt = useLoadedAt();
  // Before hydration there is no "now" to count back from.
  if (loadedAt === null) return null;
  return <TimeAgo at={minutesAgo === null ? null : iso(loadedAt - minutesAgo * 60_000)} emptyLabel="never" />;
}

const COLUMNS: DataTableColumn<SampleNode>[] = [
  { id: 'name', header: 'Node', accessor: (row) => row.name, mono: true, sortable: true, hideable: false, width: 220 },
  {
    id: 'status',
    header: 'Status',
    accessor: (row) => row.status,
    cell: (row) => <NodeStatusText status={row.status} />,
    sortable: true,
    width: 140,
  },
  {
    id: 'latency',
    header: 'Median latency',
    accessor: (row) => row.latency_ms,
    cell: (row) => <Value value={row.latency_ms} unit="ms" />,
    align: 'end',
    sortable: true,
    sortKey: 'latency_ms',
    width: 140,
  },
  {
    id: 'country',
    header: 'Country',
    accessor: (row) => row.country,
    cell: (row) => <CountryLabel code={row.country} />,
    sortable: true,
    width: 170,
  },
  {
    id: 'network',
    header: 'Network',
    accessor: (row) => row.asn,
    cell: (row) => <AsnLabel asn={row.asn} name={row.as_name} />,
    sortable: true,
    sortKey: 'asn',
    width: 240,
  },
  {
    id: 'type',
    header: 'Type',
    accessor: (row) => row.network_type,
    cell: (row) => <Tag mono>{row.network_type}</Tag>,
    width: 80,
  },
  { id: 'ipv4', header: 'IPv4', accessor: (row) => row.ipv4, mono: true, width: 130, defaultHidden: true },
  { id: 'ipv6', header: 'IPv6', accessor: (row) => row.ipv6, mono: true, width: 160 },
  { id: 'version', header: 'Version', accessor: (row) => row.version, mono: true, width: 90, defaultHidden: true },
  {
    id: 'success',
    header: 'Success rate',
    accessor: (row) => row.success_rate,
    cell: (row) => <Value value={row.success_rate} unit="ratio" />,
    align: 'end',
    sortable: true,
    width: 130,
  },
  {
    id: 'trend',
    header: 'Latency, 4 h',
    cell: (row) => <Sparkline points={row.trend} width={88} height={20} />,
    width: 120,
    resizable: false,
  },
  {
    id: 'heartbeat',
    header: 'Heartbeat',
    accessor: (row) => (row.heartbeat_min_ago === null ? null : -row.heartbeat_min_ago),
    cell: (row) => <Heartbeat minutesAgo={row.heartbeat_min_ago} />,
    sortable: true,
    width: 170,
  },
];

const STATE_COLUMNS = COLUMNS.slice(0, 4);

const CSV_COLUMNS: CsvColumn<SampleNode>[] = [
  { id: 'name', header: 'Node', value: (row) => row.name },
  { id: 'status', header: 'Status', value: (row) => row.status },
  { id: 'country', header: 'Country', value: (row) => row.country },
  { id: 'asn', header: 'ASN', value: (row) => row.asn },
  { id: 'network', header: 'Network', value: (row) => row.as_name },
  { id: 'latency_ms', header: 'Median latency (ms)', value: (row) => row.latency_ms },
];

const FILTERS: FilterDefinition[] = [
  {
    id: 'status',
    label: 'Status',
    options: NODE_STATUSES.map((status) => ({
      id: status,
      label: status,
      icon: <NodeStatusMark status={status} size="sm" />,
    })),
  },
  {
    id: 'type',
    label: 'Network type',
    multiple: false,
    options: [
      { id: 'DC', label: 'Data center' },
      { id: 'RES', label: 'Residential' },
      { id: 'MOB', label: 'Mobile' },
      { id: 'EDU', label: 'Education' },
    ],
  },
];

const getNodeId = (row: SampleNode) => row.id;

function filterNodes(search: string, filters: Record<string, string[]>): SampleNode[] {
  const text = search.trim().toLowerCase();
  const statuses = filters.status ?? [];
  const types = filters.type ?? [];
  return SAMPLE_NODES.filter(
    (node) =>
      (text === '' || node.name.includes(text) || (node.as_name ?? '').toLowerCase().includes(text)) &&
      (statuses.length === 0 || statuses.includes(node.status)) &&
      (types.length === 0 || types.includes(node.network_type)),
  );
}

function DataTableExample() {
  const confirm = useConfirm();
  const [search, setSearch] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const [sort, setSort] = useState<DataTableSort | null>({ id: 'latency_ms', desc: true });
  const rows = useMemo(() => filterNodes(search, filters), [search, filters]);

  const revoke = async (ids: string[], clear: () => void) => {
    const confirmed = await confirm({
      title: `Revoke ${ids.length} nodes?`,
      description: 'The nodes lose their credentials. This cannot be undone.',
      confirmLabel: 'Revoke',
      tone: 'danger',
    });
    if (!confirmed) return;
    toast.ok(`${ids.length} nodes revoked`, 'Nothing was changed: these rows are fixtures.');
    clear();
  };

  return (
    <>
      <Variant label="sort, selectable, toolbar" layout="block">
        <DataTable
          aria-label="Sample nodes"
          columns={COLUMNS}
          rows={rows}
          getRowId={getNodeId}
          sort={sort}
          onSortChange={setSort}
          selectable
          bulkActions={(ids, clear) => (
            <>
              <Button
                size="sm"
                onPress={() => {
                  toast.ok(`${ids.length} nodes paused`, 'Nothing was changed: these rows are fixtures.');
                  clear();
                }}
              >
                Pause
              </Button>
              <Button size="sm" variant="danger" onPress={() => void revoke(ids, clear)}>
                Revoke
              </Button>
            </>
          )}
          toolbar={
            <FilterBar
              filters={FILTERS}
              value={filters}
              onChange={setFilters}
              search={search}
              onSearchChange={setSearch}
              searchPlaceholder="Search name or network"
            />
          }
          toolbarEnd={
            <Button
              variant="ghost"
              size="sm"
              iconStart={<Download />}
              onPress={() => downloadText('sample-nodes.csv', toCsv(CSV_COLUMNS, rows))}
            >
              Export CSV
            </Button>
          }
          totalRows={SAMPLE_NODES.length}
          onRowAction={(row) => toast.show({ title: row.name, description: 'A page would open the node.' })}
          emptyTitle="No nodes"
          emptyDescription="No node matches the search and filters."
          emptyAction={
            <Button
              size="sm"
              onPress={() => {
                setSearch('');
                setFilters({});
              }}
            >
              Clear filters
            </Button>
          }
          demo
        />
        <code className={cx('np-mono', styles.readout)}>
          sort: {sort ? `${sort.id} ${sort.desc ? 'desc' : 'asc'}` : 'null'}
        </code>
      </Variant>
      <Variant label="loading" layout="block">
        <DataTable
          aria-label="Sample nodes, loading"
          columns={STATE_COLUMNS}
          rows={NO_NODES}
          getRowId={getNodeId}
          loading
          hideToolbar
        />
      </Variant>
      <Variant label="rows={[]}" layout="block">
        <DataTable
          aria-label="Sample nodes, empty"
          columns={STATE_COLUMNS}
          rows={NO_NODES}
          getRowId={getNodeId}
          emptyTitle="No nodes"
          emptyDescription="No node is registered yet."
          emptyAction={
            <Button size="sm" href="#c-datatable">
              Register a node
            </Button>
          }
          hideToolbar
        />
      </Variant>
      <Variant label="error, onRetry" layout="block">
        <DataTable
          aria-label="Sample nodes, failed request"
          columns={STATE_COLUMNS}
          rows={NO_NODES}
          getRowId={getNodeId}
          error={PROBLEM_UNAVAILABLE}
          onRetry={() => toast.show({ title: 'Retry requested' })}
          hideToolbar
        />
      </Variant>
      <LoadMoreTable />
    </>
  );
}

const PAGE = 5;
const LOAD_DELAY_MS = 900;

function LoadMoreTable() {
  const [count, setCount] = useState(PAGE);
  const [loadingMore, setLoadingMore] = useState(false);
  const rows = useMemo(() => SAMPLE_NODES.slice(0, count), [count]);

  const loadMore = () => {
    setLoadingMore(true);
    setTimeout(() => {
      setCount((current) => Math.min(SAMPLE_NODES.length, current + PAGE));
      setLoadingMore(false);
    }, LOAD_DELAY_MS);
  };

  return (
    <Variant label="hasMore, onLoadMore, dense" layout="block">
      <DataTable
        aria-label="Sample nodes, loaded in pages"
        columns={STATE_COLUMNS}
        rows={rows}
        getRowId={getNodeId}
        dense
        height={236}
        hasMore={count < SAMPLE_NODES.length}
        loadingMore={loadingMore}
        onLoadMore={loadMore}
        totalRows={SAMPLE_NODES.length}
        toolbarEnd={
          <Button variant="ghost" size="sm" onPress={() => setCount(PAGE)}>
            Start over
          </Button>
        }
      />
    </Variant>
  );
}

const TOTAL = 1240;

function PaginationExample() {
  const [page, setPage] = useState(3);
  const [pageSize, setPageSize] = useState(50);
  const [cursorPage, setCursorPage] = useState(1);
  return (
    <>
      <Variant label="total, pageSizeOptions" layout="block">
        <Pagination
          aria-label="Pages of the sample list"
          page={page}
          pageSize={pageSize}
          total={TOTAL}
          onPageChange={setPage}
          pageSizeOptions={[25, 50, 100]}
          onPageSizeChange={(size) => {
            setPageSize(size);
            setPage(1);
          }}
        />
      </Variant>
      <Variant label="total={null}, hasNext" layout="block">
        <Pagination
          aria-label="Pages of the cursor list"
          page={cursorPage}
          pageSize={50}
          total={null}
          hasNext={cursorPage < 4}
          onPageChange={setCursorPage}
        />
      </Variant>
      <Variant label="total={0}" layout="block">
        <Pagination aria-label="Pages of the empty list" page={1} pageSize={50} total={0} onPageChange={setPage} />
      </Variant>
    </>
  );
}

type Span = '1h' | '24h';

function FilterBarExample() {
  const [value, setValue] = useState<Record<string, string[]>>({ status: ['online', 'degraded', 'updating'] });
  const [search, setSearch] = useState('');
  const [range, setRange] = useState<Span>('24h');
  const [only, setOnly] = useState<Record<string, string[]>>({});
  return (
    <>
      <Variant label="filters, search, children" layout="block">
        <FilterBar filters={FILTERS} value={value} onChange={setValue} search={search} onSearchChange={setSearch}>
          <SegmentedControl
            aria-label="Window of the filter bar example"
            size="sm"
            value={range}
            onChange={setRange}
            options={[
              { id: '1h', label: '1 h' },
              { id: '24h', label: '24 h' },
            ]}
          />
        </FilterBar>
        <code className={cx('np-mono', styles.readout)}>
          value: {JSON.stringify(value)} search: {JSON.stringify(search)}
        </code>
      </Variant>
      <Variant label="filters only" layout="block">
        <FilterBar filters={FILTERS.slice(1)} value={only} onChange={setOnly} />
      </Variant>
    </>
  );
}


function CsvExample() {
  const csv = toCsv(CSV_COLUMNS, SAMPLE_NODES.slice(0, 4));
  return (
    <>
      <Variant label="toCsv(columns, rows)" layout="block">
        <CodeBlock code={csv.trimEnd()} title="sample-nodes.csv" language="csv" />
      </Variant>
      <Variant label="downloadText(name, text)">
        <Button iconStart={<Download />} onPress={() => downloadText('sample-nodes.csv', csv)}>
          Download
        </Button>
      </Variant>
    </>
  );
}

export const table: SectionDef = {
  id: 'table',
  title: 'Table',
  examples: [
    { name: 'DataTable', Component: DataTableExample },
    { name: 'Pagination', Component: PaginationExample },
    { name: 'FilterBar', Component: FilterBarExample },
    { name: 'toCsv', Component: CsvExample },
  ],
};
