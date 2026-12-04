'use client';

import {
  Activity,
  Ellipsis,
  LayoutDashboard,
  Pause,
  Pencil,
  RefreshCw,
  Search,
  Server,
  SlidersHorizontal,
  Trash2,
  TriangleAlert,
} from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useState } from 'react';

import {
  Button,
  Checkbox,
  CommandPalette,
  ConfirmDialog,
  cx,
  DefinitionList,
  Dialog,
  Drawer,
  IconButton,
  Input,
  Kbd,
  Menu,
  NodeStatusText,
  Popover,
  toast,
  Tooltip,
  useCommandPaletteShortcut,
  useConfirm,
  Value,
  type CommandSection,
  type DefinitionItem,
  type MenuEntry,
} from '@netpulse/ui';

import { SIZES } from '../fixtures';
import { Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

const PLACEMENTS = ['top', 'bottom', 'left', 'right'] as const;

function TooltipExample() {
  return (
    <>
      <Variant label="placement">
        {PLACEMENTS.map((placement) => (
          <Tooltip key={placement} content={`placement="${placement}"`} placement={placement}>
            <Button size="sm">{placement}</Button>
          </Tooltip>
        ))}
      </Variant>
      <Variant label="delay={0}">
        <Tooltip content="Refresh plan" delay={0}>
          <IconButton label="Refresh plan" variant="secondary">
            <RefreshCw />
          </IconButton>
        </Tooltip>
      </Variant>
      <Variant label="plain element">
        <Tooltip content="Example Transit, data center network">
          <a href="#c-tooltip" className="np-mono">
            AS64496
          </a>
        </Tooltip>
      </Variant>
      <Variant label="isDisabled">
        <Tooltip content="Never shown" isDisabled>
          <Button size="sm">No tooltip</Button>
        </Tooltip>
      </Variant>
    </>
  );
}

const COLUMN_NAMES = ['Status', 'Country', 'Network', 'Version'];

function PopoverExample() {
  return (
    <>
      <Variant label="trigger, children(close)">
        <Popover trigger={<Button iconStart={<SlidersHorizontal />}>Thresholds</Button>} aria-label="Thresholds">
          {(close) => (
            <div className={styles.stack}>
              <Input label="Degraded above" defaultValue="80" suffix="ms" inputMode="numeric" />
              <Input label="Outage above" defaultValue="400" suffix="ms" inputMode="numeric" />
              <Button variant="primary" size="sm" onPress={close}>
                Apply
              </Button>
            </div>
          )}
        </Popover>
      </Variant>
      <Variant label="width, placement">
        <Popover
          trigger={<Button variant="ghost">Columns</Button>}
          aria-label="Visible columns"
          width={220}
          placement="bottom end"
        >
          <div className={styles.stack}>
            {COLUMN_NAMES.map((name, index) => (
              <Checkbox key={name} size="sm" defaultSelected={index < 3}>
                {name}
              </Checkbox>
            ))}
          </div>
        </Popover>
      </Variant>
      <Variant label="padded={false}">
        <Popover trigger={<Button variant="ghost">Node</Button>} aria-label="Node details" padded={false} width={280}>
          <div className={styles.popoverList}>
            <DefinitionList items={POPOVER_FACTS} dense />
          </div>
        </Popover>
      </Variant>
    </>
  );
}

const POPOVER_FACTS: DefinitionItem[] = [
  { id: 'status', term: 'Status', value: <NodeStatusText status="online" /> },
  { id: 'latency', term: 'Median latency', value: <Value value={18.4} unit="ms" /> },
  { id: 'loss', term: 'Packet loss', value: <Value value={null} unit="percent" /> },
];

const NODE_ACTIONS: MenuEntry[] = [
  { id: 'edit', label: 'Edit', icon: <Pencil />, kbd: 'E' },
  { id: 'refresh', label: 'Refresh plan', icon: <RefreshCw />, description: 'Asks the node to fetch a new plan.' },
  { id: 'pause', label: 'Pause', icon: <Pause />, disabled: true },
  { type: 'separator', id: 'separator' },
  {
    type: 'section',
    id: 'navigate',
    title: 'Go to',
    items: [
      { id: 'results', label: 'Results', icon: <Activity />, href: '#c-datatable' },
      { id: 'network', label: 'Network', icon: <Server />, href: '#c-asnlabel' },
    ],
  },
  { type: 'separator', id: 'separator-2' },
  { id: 'revoke', label: 'Revoke', icon: <Trash2 />, danger: true, kbd: 'Ctrl Del' },
];

const DENSITY_ITEMS: MenuEntry[] = [
  { id: 'comfortable', label: 'Comfortable' },
  { id: 'dense', label: 'Dense' },
];

const LAYER_ITEMS: MenuEntry[] = [
  { id: 'nodes', label: 'Nodes' },
  { id: 'anchors', label: 'Anchors' },
  { id: 'incidents', label: 'Incidents' },
  { id: 'links', label: 'Measured paths' },
];

function MenuExample() {
  const [last, setLast] = useState('none');
  const [density, setDensity] = useState(['comfortable']);
  const [layers, setLayers] = useState(['nodes', 'incidents']);
  return (
    <>
      <Variant label="items, onAction" layout="row">
        <Menu
          aria-label="Node actions"
          trigger={
            <IconButton label="Node actions" variant="secondary">
              <Ellipsis />
            </IconButton>
          }
          items={NODE_ACTIONS}
          onAction={setLast}
        />
        <code className={cx('np-mono', styles.readout)}>onAction: {last}</code>
      </Variant>
      <Variant label='selectionMode="single"'>
        <Menu
          aria-label="Density"
          trigger={<Button variant="ghost">Density: {density[0]}</Button>}
          items={DENSITY_ITEMS}
          selectionMode="single"
          selectedKeys={density}
          onSelectionChange={(keys) => {
            if (keys.length > 0) setDensity(keys);
          }}
        />
      </Variant>
      <Variant label='selectionMode="multiple"'>
        <Menu
          aria-label="Layers"
          trigger={<Button variant="ghost">Layers: {layers.length}</Button>}
          items={LAYER_ITEMS}
          selectionMode="multiple"
          selectedKeys={layers}
          onSelectionChange={setLayers}
          placement="bottom end"
        />
      </Variant>
    </>
  );
}

function DialogExample() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Variant label="trigger, size">
        {SIZES.map((size) => (
          <Dialog
            key={size}
            trigger={<Button>Size {size}</Button>}
            title="Save view"
            description="Stores search, filters, sorting and visible columns."
            size={size}
            footer={(close) => (
              <>
                <Button variant="ghost" onPress={close}>
                  Cancel
                </Button>
                <Button variant="primary" onPress={close}>
                  Save
                </Button>
              </>
            )}
          >
            <div className={styles.block}>
              <Input label="Name" defaultValue="EU anchors" />
              <Checkbox>Visible to all operators</Checkbox>
            </div>
          </Dialog>
        ))}
      </Variant>
      <Variant label="isOpen, isDismissable={false}">
        <Button onPress={() => setOpen(true)}>Controlled dialog</Button>
        <Dialog
          isOpen={open}
          onOpenChange={setOpen}
          title="Import targets"
          description="A click outside does not close this dialog."
          isDismissable={false}
          hideCloseButton
          footer={
            <>
              <Button variant="ghost" onPress={() => setOpen(false)}>
                Cancel
              </Button>
              <Button variant="primary" onPress={() => setOpen(false)}>
                Import
              </Button>
            </>
          }
        >
          <Input label="Source" defaultValue="https://registry.example/targets.json" mono />
        </Dialog>
      </Variant>
    </>
  );
}

type ConfirmCase = 'default' | 'danger' | 'failing';

function ConfirmDialogExample() {
  const [open, setOpen] = useState<ConfirmCase | null>(null);
  const [error, setError] = useState<string | null>(null);
  const close = (isOpen: boolean) => {
    if (!isOpen) setOpen(null);
  };
  return (
    <>
      <Variant label="onConfirm: Promise">
        <Button onPress={() => setOpen('default')}>Refresh plan</Button>
        <ConfirmDialog
          isOpen={open === 'default'}
          onOpenChange={close}
          title="Refresh the plan of 3 nodes?"
          confirmLabel="Refresh plan"
          onConfirm={async () => {
            await wait(900);
            toast.ok('Plan refresh requested', '3 nodes were asked to fetch a new plan.');
          }}
        >
          The nodes fetch a new plan with their next heartbeat.
        </ConfirmDialog>
      </Variant>
      <Variant label='tone="danger"'>
        <Button variant="danger" onPress={() => setOpen('danger')}>
          Revoke node
        </Button>
        <ConfirmDialog
          isOpen={open === 'danger'}
          onOpenChange={close}
          title="Revoke node fra-02.probe.example?"
          description="The node loses its credentials and stops measuring. This cannot be undone."
          confirmLabel="Revoke"
          cancelLabel="Keep node"
          tone="danger"
          onConfirm={() => {
            toast.ok('Node revoked');
          }}
        />
      </Variant>
      <Variant label="errorMessage">
        <Button
          onPress={() => {
            setError(null);
            setOpen('failing');
          }}
        >
          Failing action
        </Button>
        <ConfirmDialog
          isOpen={open === 'failing'}
          onOpenChange={close}
          title="Quarantine node sin-02.probe.example?"
          description="Results of the node are stored and left out of every aggregate."
          confirmLabel="Quarantine"
          errorMessage={error}
          onConfirm={async () => {
            setError(null);
            await wait(900);
            setError('The API answered with status 503. The node was not changed.');
            throw new Error('rejected');
          }}
        />
      </Variant>
    </>
  );
}

function UseConfirmExample() {
  const confirm = useConfirm();
  const ask = async (tone: 'default' | 'danger') => {
    const confirmed = await confirm({
      title: 'Delete the view "EU anchors"?',
      description: 'The view is removed for everyone who can see it.',
      confirmLabel: 'Delete view',
      tone,
    });
    if (confirmed) toast.ok('View deleted');
    else toast.show({ title: 'Nothing was deleted' });
  };
  return (
    <Variant label="confirm(options)">
      <Button onPress={() => void ask('default')}>Ask</Button>
      <Button variant="danger" onPress={() => void ask('danger')}>
        Ask, danger
      </Button>
    </Variant>
  );
}

const DRAWER_FACTS: DefinitionItem[] = [
  { id: 'status', term: 'Status', value: <NodeStatusText status="degraded" /> },
  { id: 'address', term: 'IPv6', value: <span className="np-mono">2001:db8:9::1</span> },
  { id: 'latency', term: 'Median latency', value: <Value value={41.2} unit="ms" /> },
  { id: 'success', term: 'Success rate', value: <Value value={0.9812} unit="ratio" /> },
];

type DrawerCase = { size: 'sm' | 'md' | 'lg'; side: 'right' | 'left' };

function DrawerExample() {
  const [open, setOpen] = useState<DrawerCase | null>(null);
  const [shown, setShown] = useState<DrawerCase>({ size: 'md', side: 'right' });
  const show = (next: DrawerCase) => {
    setShown(next);
    setOpen(next);
  };
  return (
    <>
      <Variant label="size">
        {SIZES.map((size) => (
          <Button key={size} onPress={() => show({ size, side: 'right' })}>
            Size {size}
          </Button>
        ))}
      </Variant>
      <Variant label='side="left"'>
        <Button onPress={() => show({ size: 'sm', side: 'left' })}>From the left</Button>
      </Variant>
      <Drawer
        isOpen={open !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setOpen(null);
        }}
        title="sin-02.probe.example"
        description="Node in AS64503, Singapore."
        size={shown.size}
        side={shown.side}
        footer={(close) => (
          <>
            <Button variant="ghost" onPress={close}>
              Close
            </Button>
            <Button variant="primary" onPress={close}>
              Open node
            </Button>
          </>
        )}
      >
        <DefinitionList items={DRAWER_FACTS} />
      </Drawer>
    </>
  );
}

const PALETTE_SECTIONS: CommandSection[] = [
  {
    id: 'sections',
    title: 'Sections of this page',
    items: [
      { id: 'status', label: 'Status', detail: 'StatusMark, SeverityTag', icon: <Activity />, href: '#status' },
      { id: 'forms', label: 'Forms', detail: 'Input, Select, Combobox', icon: <Pencil />, href: '#forms' },
      {
        id: 'table',
        label: 'Table',
        detail: 'DataTable',
        icon: <LayoutDashboard />,
        href: '#table',
        keywords: ['grid', 'rows', 'columns'],
      },
      { id: 'charts', label: 'Charts', detail: 'TimeSeriesChart', icon: <TriangleAlert />, href: '#charts' },
    ],
  },
  {
    id: 'actions',
    title: 'Actions',
    items: [
      {
        id: 'toast',
        label: 'Show a toast',
        icon: <RefreshCw />,
        onSelect: () => toast.ok('Chosen in the command palette'),
      },
    ],
  },
];

const PALETTE_NODES = ['fra-01', 'fra-02', 'ams-01', 'nyc-03', 'sin-02', 'syd-01'];

/** Stands in for the platform search of the API. */
async function searchPlatform(query: string, signal: AbortSignal): Promise<CommandSection[]> {
  await wait(400);
  if (signal.aborted) return [];
  const text = query.toLowerCase();
  const items = PALETTE_NODES.filter((name) => name.includes(text)).map((name) => ({
    id: name,
    label: `${name}.probe.example`,
    detail: 'Node',
    icon: <Server />,
    onSelect: () => toast.show({ title: `${name}.probe.example`, description: 'A page would open the node.' }),
  }));
  return [{ id: 'nodes', title: 'Nodes', items }];
}

function CommandPaletteExample() {
  const router = useRouter();
  const [open, setOpen] = useState(false);
  useCommandPaletteShortcut(() => setOpen(true));
  return (
    <Variant label="sections, search">
      <Button iconStart={<Search />} iconEnd={<Kbd keys={['Ctrl', 'K']} />} onPress={() => setOpen(true)}>
        Search or jump to
      </Button>
      <CommandPalette
        isOpen={open}
        onOpenChange={setOpen}
        sections={PALETTE_SECTIONS}
        search={searchPlatform}
        onNavigate={(href) => router.push(href)}
      />
    </Variant>
  );
}

export const overlays: SectionDef = {
  id: 'overlays',
  title: 'Overlays',
  examples: [
    { name: 'Tooltip', Component: TooltipExample },
    { name: 'Popover', Component: PopoverExample },
    { name: 'Menu', Component: MenuExample },
    { name: 'Dialog', Component: DialogExample },
    { name: 'ConfirmDialog', Component: ConfirmDialogExample },
    { name: 'useConfirm', Component: UseConfirmExample },
    { name: 'Drawer', Component: DrawerExample },
    { name: 'CommandPalette', Component: CommandPaletteExample },
  ],
};
