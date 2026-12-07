import { useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import type { NetworkHost, NetworkHostSource } from '../api/client.ts';
import { useAdoptNetworkHost, useDevices, useMarkNetworkHost, useNetworkHosts } from '../api/hooks.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { addToPluginHash, hostPlugins, type HostPlugin } from '../hostplugins.ts';
import { pluginLabel as pluginViewLabel, pluginPageHash } from '../pluginui.ts';
import { buttonClass } from './ui/classes.ts';
import {
  adoptPrefill,
  type HostAction,
  hostActionLabels,
  hostActions,
  hostActionsLegend,
  hostName,
  maxAdoptName,
  validAdoptName,
} from '../adopt.ts';
import { relativeTime } from '../format.ts';
import { sameSources } from '../networkscan.ts';
import { hostKinds, hostKindTitle } from '../hostkinds.ts';
import { Modal } from './Modal.tsx';
import { Button, FormField, Table, type TableColumn } from './ui/index.tsx';
import { Menu } from './ui/Menu.tsx';

/** A MAC whose locally administered bit is set: a randomized ("private") address. */
function isRandomized(mac: string) {
  return (parseInt(mac.slice(0, 2), 16) & 0x02) !== 0;
}

function vendorLabel(h: NetworkHost) {
  if (h.vendor) {
    return h.vendor;
  }
  return isRandomized(h.mac) ? 'Private address' : '—';
}

const sourceLabels: Record<NetworkHostSource, { label: string; title: string }> = {
  scan: { label: 'Scan', title: 'Found by the ARP sweep' },
  pihole: { label: 'Pi-hole', title: 'Known to Pi-hole' },
  dhcp: { label: 'DHCP', title: 'In a DHCP lease file' },
  netalertx: { label: 'NetAlertX', title: 'Known to NetAlertX' },
  openwrt: { label: 'OpenWrt', title: 'A client of an OpenWrt router' },
  opnsense: { label: 'OPNsense', title: 'A client of an OPNsense firewall' },
  unifi: { label: 'UniFi', title: 'A client of a UniFi site' },
};

function ipNumber(ip: string) {
  return ip.split('.').reduce((acc, o) => acc * 256 + Number(o), 0);
}

function byIP(a: NetworkHost, b: NetworkHost) {
  return ipNumber(a.ip) - ipNumber(b.ip);
}

/**
 * Asks for the name a host is tracked under (the API's adopt), prefilled with its name; with
 * rename, the new name of a host tracked already.
 */
export function TrackDialog({
  host,
  rename = false,
  onClose,
}: {
  host: NetworkHost;
  rename?: boolean;
  onClose: () => void;
}) {
  const adopt = useAdoptNetworkHost();
  const [name, setName] = useState(() => (rename && host.name ? host.name : adoptPrefill(host)));
  const shown = rename && host.name ? host.name : hostName(host);
  // The name takes the focus: the dialog itself would give it to Close.
  const field = useRef<HTMLInputElement>(null);
  useEffect(() => {
    field.current?.select();
  }, []);
  return (
    <Modal className="dialog" labelledBy="track-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="track-title">{rename ? `Rename ${shown}` : `Track ${shown}`}</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          adopt.mutate({ mac: host.mac, name: name.trim() }, { onSuccess: onClose });
        }}
      >
        {rename ? null : (
          <p className="muted">
            Hearth lists it with your devices and shows it online while network scans find it at{' '}
            <span className="mono">{host.ip}</span>. Nothing is installed on it, and Hearth cannot control it.
          </p>
        )}
        <FormField
          label="Name"
          hint="How it shows in your device list"
          error={adopt.isError ? adopt.error.message : undefined}
        >
          <input
            ref={field}
            value={name}
            maxLength={maxAdoptName}
            aria-invalid={adopt.isError || undefined}
            onChange={(e) => {
              setName(e.target.value);
            }}
          />
        </FormField>
        <div className="form-actions">
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" disabled={adopt.isPending || !validAdoptName(name)}>
            {adopt.isPending ? (rename ? 'Renaming…' : 'Tracking…') : rename ? 'Rename' : 'Track'}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

/** The installed plugins a host can be added to (Add to <plugin>), each by the label its ui gives it. */
function useHostPlugins(host: NetworkHost): HostPlugin[] {
  const views = usePluginViews();
  return useMemo(() => {
    const list = views.data?.plugins ?? [];
    return hostPlugins(
      host,
      list.map((v) => ({ ...v, label: pluginViewLabel(list, v.name) })),
    );
  }, [views.data, host]);
}

/** Add to <plugin>, or Open in <plugin> once an instance of it reaches the host. */
function pluginAction(p: HostPlugin, host: NetworkHost): { label: string; hint: string; hash: string } {
  return p.instance
    ? { label: `Open in ${p.label}`, hint: `Its connection ${p.instance} reaches ${host.ip}`, hash: pluginPageHash(p.name, p.instance) }
    : {
        label: `Add to ${p.label}`,
        hint: `Set it up as a connection of ${p.label}, its address filled in`,
        hash: addToPluginHash(p.name, host),
      };
}

/**
 * A discovered host's actions: the one that fits it best as a button, the rest in a menu. Track
 * opens its own dialog; Install agent calls onInstall; Add to <plugin> opens the plugin's form for a
 * new connection, the host's address filled in: the row's action when the plugin's manifest suggests
 * it for the host, in the menu for every other installed plugin that takes a host.
 */
export function HostActions({ host, onInstall }: { host: NetworkHost; onInstall: (h: NetworkHost) => void }) {
  const mark = useMarkNetworkHost();
  const [dialog, setDialog] = useState<'track' | null>(null);
  const plugins = useHostPlugins(host);
  const suggested = plugins.find((p) => p.suggested);
  const { primary, more } = hostActions(host, suggested !== undefined);
  const name = hostName(host);
  const primaryPlugin = suggested ? pluginAction(suggested, host) : undefined;
  const others = plugins.filter((p) => p !== suggested).map((p) => pluginAction(p, host));

  const run = (a: (typeof more)[number]) => {
    switch (a) {
      case 'install':
        onInstall(host);
        break;
      case 'track':
        setDialog('track');
        break;
      case 'known':
      case 'ignore':
        mark.mutate({
          mac: host.mac,
          state: a === 'known' ? 'known' : 'ignored',
        });
        break;
      case 'unmark':
        mark.mutate({ mac: host.mac, state: '' });
        break;
      case 'plugin':
        // A link of its own (primaryPlugin): never run here.
        break;
    }
  };
  const item = (a: HostAction) => ({
    label: hostActionLabels[a].label,
    hint: hostActionLabels[a].hint,
    disabled: (a === 'known' || a === 'ignore' || a === 'unmark') && mark.isPending,
    onSelect: () => {
      run(a);
    },
  });
  // Install agent and Track first, then the plugins it can be added to, then the alerts.
  const marks: HostAction[] = ['known', 'ignore', 'unmark'];

  return (
    <span className="host-actions">
      {primaryPlugin ? (
        <a className={buttonClass('secondary', true)} href={primaryPlugin.hash} title={primaryPlugin.hint} aria-label={`${primaryPlugin.label}: ${name}`}>
          {primaryPlugin.label}
        </a>
      ) : (
        <Button
          small
          title={hostActionLabels[primary].hint}
          aria-label={`${hostActionLabels[primary].label}: ${name}`}
          onClick={() => {
            run(primary);
          }}
        >
          {hostActionLabels[primary].label}
        </Button>
      )}
      <Menu
        label={`More actions for ${name}`}
        items={[
          ...more.filter((a) => !marks.includes(a)).map(item),
          ...others.map((o) => ({
            label: o.label,
            hint: o.hint,
            onSelect: () => {
              window.location.hash = o.hash;
            },
          })),
          ...more.filter((a) => marks.includes(a)).map(item),
        ]}
      />
      {/* In document.body: a row's nowrap and right alignment are not the dialog's. */}
      {dialog === 'track'
        ? createPortal(
            <TrackDialog
              host={host}
              onClose={() => {
                setDialog(null);
              }}
            />,
            document.body,
          )
        : null}
    </span>
  );
}

/**
 * Hosts network discovery found that have no agent, each with the action that fits it (Install
 * agent or Track) and the rest in a menu. Tracked hosts are listed under Tracked
 * devices on the Devices page instead. Renders nothing while discovery has found none. note is
 * how the scan started here is going, beside the count ("scanning…", "last scan: 3 new"). The
 * Source column shows only when hosts were found in different ways, or some by another device's
 * scan; when all were found the same way, the count says how, once.
 */
export function UnmanagedHosts({ now, onAdd, note }: { now: number; onAdd: (h: NetworkHost) => void; note?: string }) {
  const hosts = useNetworkHosts();
  const devices = useDevices();
  /** The name of the device a scan ran from: hosts on a subnet only that device is on. */
  const scannerName = (id: string) => devices.data?.find((d) => d.id === id)?.name ?? id;
  const list = (hosts.data ?? []).filter((h) => h.device_id === '' && h.state !== 'adopted').sort(byIP);
  if (list.length === 0) {
    return null;
  }
  const uniform = sameSources(list);
  const source = list.some((h) => h.scanned_by) || !uniform;
  const only = uniform && list[0]?.sources.length === 1 ? list[0].sources[0] : undefined;
  const how = only ? sourceLabels[only].title : '';
  const columns: TableColumn<NetworkHost>[] = [
    {
      id: 'name',
      header: 'Name',
      alwaysVisible: true,
      sortingField: (h) => hostName(h).toLowerCase(),
      cell: (h) => (
        <>
          <span className="name-cell">
            <span className="name">{hostName(h)}</span>
            {h.state === 'known' ? <span className="badge badge-quiet">Known</span> : null}
            {h.state === 'ignored' ? <span className="badge badge-quiet">Ignored</span> : null}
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
    { id: 'vendor', header: 'Vendor', sortingField: (h) => vendorLabel(h), cell: (h) => <span className="muted">{vendorLabel(h)}</span> },
    {
      id: 'ip',
      header: 'IP',
      sortingField: (h) => ipNumber(h.ip),
      cell: (h) => <span className="mono">{h.ip}</span>,
    },
    {
      id: 'last_seen',
      header: 'Last seen',
      sortingField: (h) => h.last_seen,
      cell: (h) => <span className="muted">{relativeTime(h.last_seen, Math.max(now, Date.parse(h.last_seen)))}</span>,
    },
    { id: 'mac', header: 'MAC', sortingField: (h) => h.mac, cell: (h) => <span className="mono muted">{h.mac}</span> },
    ...(source
      ? [
          {
            id: 'source',
            header: 'Source',
            cell: (h: NetworkHost) => (
              <>
                {uniform ? null : (
                  <span className="chips">
                    {h.sources.map((s) => (
                      <span className="pill pill-muted" key={s} title={sourceLabels[s].title}>
                        {sourceLabels[s].label}
                      </span>
                    ))}
                  </span>
                )}
                {h.scanned_by ? (
                  <span className="scanned-by muted" title={`Found by the ARP sweep from ${scannerName(h.scanned_by)}'s agent`}>
                    Scanned by {scannerName(h.scanned_by)}
                  </span>
                ) : null}
              </>
            ),
          },
        ]
      : []),
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      cell: (h) => <HostActions host={h} onInstall={onAdd} />,
    },
  ];
  return (
    <section className="unmanaged" aria-label="On your network">
      <p className="muted">
        {list.length === 1 ? '1 host' : `${String(list.length)} hosts`} without an agent,{' '}
        {how ? how.charAt(0).toLowerCase() + how.slice(1) : 'found by network discovery'}
        <span role="status">{note ? ` · ${note}` : ''}</span>
      </p>
      <p className="muted small host-legend">{hostActionsLegend}</p>
      <Table
        label="Hosts on your network"
        title="On your network"
        items={list}
        columns={columns}
        rowKey={(h) => h.mac}
        filterText={(h) => `${hostName(h)} ${h.vendor} ${h.ip} ${h.mac} ${hostKinds[h.kind].label}`}
        filterPlaceholder="Find a host by name, address or vendor"
        preferencesKey="network-hosts"
        pageSizes={[10, 20, 50]}
        defaultPageSize={20}
      />
    </section>
  );
}
