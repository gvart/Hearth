import { useState } from 'react';
import type { NetworkHost } from '../api/client.ts';
import { useAdoptNetworkHost, useNetworkHosts } from '../api/hooks.ts';
import { adoptedHosts } from '../adopt.ts';
import { relativeTime } from '../format.ts';
import { hostKinds, hostKindTitle } from '../hostkinds.ts';
import { Menu } from './ui/Menu.tsx';
import { StatusIndicator, Table, type TableColumn } from './ui/index.tsx';
import { TrackDialog } from './UnmanagedHosts.tsx';

/**
 * Hosts without an agent the operator tracks as devices (the API's adopted
 * hosts: a printer, a TV, a router): online while scans find them, with no
 * control actions. Renders nothing while none is tracked.
 */
export function NetworkDevices({ now }: { now: number }) {
  const hosts = useNetworkHosts();
  const adopt = useAdoptNetworkHost();
  const [renaming, setRenaming] = useState<NetworkHost | null>(null);
  const list = adoptedHosts(hosts.data ?? []);
  if (list.length === 0) {
    return null;
  }
  const columns: TableColumn<NetworkHost>[] = [
    {
      id: 'name',
      header: 'Name',
      alwaysVisible: true,
      sortingField: (h) => h.name.toLowerCase(),
      cell: (h) => (
        <>
          <span className="name-cell">
            <span className="name">{h.name}</span>
          </span>
          <span className="host-kind muted" title={hostKindTitle(h)}>
            <svg width="12" height="12" viewBox="0 0 16 16" aria-hidden="true">
              <path d={hostKinds[h.kind].path} />
            </svg>
            {hostKinds[h.kind].label}
          </span>
        </>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      sortingField: (h) => (h.online ? 0 : 1),
      cell: (h) => (
        <span title={h.online ? 'Online: a recent scan found it' : 'Offline: no recent scan found it'}>
          <StatusIndicator type={h.online ? 'success' : 'stopped'}>{h.online ? 'Online' : 'Offline'}</StatusIndicator>
        </span>
      ),
    },
    { id: 'vendor', header: 'Vendor', sortingField: (h) => h.vendor, cell: (h) => <span className="muted">{h.vendor || '—'}</span> },
    { id: 'ip', header: 'IP', sortingField: (h) => h.ip, cell: (h) => <span className="mono">{h.ip}</span> },
    {
      id: 'last_seen',
      header: 'Last seen',
      sortingField: (h) => h.last_seen,
      cell: (h) => <span className="muted">{relativeTime(h.last_seen, now)}</span>,
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      cell: (h) => (
        <Menu
          label={`More actions for ${h.name}`}
          items={[
            {
              label: 'Rename',
              hint: 'How it shows in your device list',
              onSelect: () => {
                setRenaming(h);
              },
            },
            {
              label: 'Stop tracking',
              hint: 'Back to the hosts on your network, without its name',
              disabled: adopt.isPending,
              onSelect: () => {
                adopt.mutate({ mac: h.mac, name: null });
              },
            },
          ]}
        />
      ),
    },
  ];
  return (
    <section className="network-devices" aria-label="Tracked devices">
      <Table
        label="Tracked devices"
        items={list}
        columns={columns}
        rowKey={(h) => h.mac}
        filterText={(h) => `${h.name} ${h.vendor} ${h.ip} ${hostKinds[h.kind].label}`}
        filterPlaceholder="Find a tracked device"
        preferencesKey="network-tracked"
        pageSizes={[10, 20, 50]}
        defaultPageSize={20}
        actions={<span className="muted small">Without an agent, online while network scans find them</span>}
      />
      {renaming ? (
        <TrackDialog
          host={renaming}
          rename
          onClose={() => {
            setRenaming(null);
          }}
        />
      ) : null}
    </section>
  );
}
