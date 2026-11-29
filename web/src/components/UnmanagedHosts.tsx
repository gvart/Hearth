import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import type { NetworkHost, NetworkHostSource } from '../api/client.ts';
import { useAdoptNetworkHost, useDevices, useMarkNetworkHost, useNetworkHosts } from '../api/hooks.ts';
import { useESPHomeDevices } from '../api/esphome.ts';
import {
  adoptPrefill,
  hostActionLabels,
  hostActions,
  hostActionsLegend,
  hostName,
  maxAdoptName,
  validAdoptName,
} from '../adopt.ts';
import { adoptedDevice, isESPHomeHost } from '../esphome.ts';
import { relativeTime } from '../format.ts';
import { sameSources } from '../networkscan.ts';
import { hostKinds, hostKindTitle } from '../hostkinds.ts';
import { platformHash } from '../platforms.ts';
import { AddESPHomeDialog } from './AddESPHomeDialog.tsx';
import { Modal } from './Modal.tsx';
import { buttonClass } from './ui/classes.ts';
import { Button, FormField } from './ui/index.tsx';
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

function byIP(a: NetworkHost, b: NetworkHost) {
  const n = (ip: string) => ip.split('.').reduce((acc, o) => acc * 256 + Number(o), 0);
  return n(a.ip) - n(b.ip);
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

/**
 * A discovered host's actions: the one that fits it best as a button, the rest in a menu. Track
 * and Connect ESPHome open their own dialogs; Install agent calls onInstall.
 */
export function HostActions({ host, onInstall }: { host: NetworkHost; onInstall: (h: NetworkHost) => void }) {
  const mark = useMarkNetworkHost();
  const esp = useESPHomeDevices();
  const [dialog, setDialog] = useState<'track' | 'esphome' | null>(null);
  const esphome = isESPHomeHost(host);
  const espAdopted = esphome ? adoptedDevice(host, esp.data ?? [])?.id : undefined;
  const { primary, more } = hostActions(host, esphome);
  const name = hostName(host);

  const run = (a: (typeof more)[number]) => {
    switch (a) {
      case 'install':
        onInstall(host);
        break;
      case 'track':
        setDialog('track');
        break;
      case 'esphome':
        setDialog('esphome');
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
    }
  };

  return (
    <span className="host-actions">
      {primary === 'esphome' && espAdopted ? (
        <a
          className={buttonClass('secondary', true)}
          href={platformHash('esphome', espAdopted)}
          title="Its sensors and switches, live"
        >
          Open in ESPHome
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
        items={more.map((a) => ({
          label: hostActionLabels[a].label,
          hint: hostActionLabels[a].hint,
          disabled: (a === 'known' || a === 'ignore' || a === 'unmark') && mark.isPending,
          onSelect: () => {
            run(a);
          },
        }))}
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
      {dialog === 'esphome'
        ? createPortal(
            <AddESPHomeDialog
              initial={{ name: adoptPrefill(host), address: host.ip }}
              onClose={() => {
                setDialog(null);
              }}
              onAdded={(d) => {
                setDialog(null);
                window.location.hash = platformHash('esphome', d.id);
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
 * agent, Track or Connect ESPHome) and the rest in a menu. Tracked hosts are listed under Tracked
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
  return (
    <section className="unmanaged" aria-labelledby="unmanaged-title">
      <div className="section-head">
        <h2 id="unmanaged-title">On your network</h2>
        <p className="muted">
          {list.length === 1 ? '1 host' : `${String(list.length)} hosts`} without an agent,{' '}
          {how ? how.charAt(0).toLowerCase() + how.slice(1) : 'found by network discovery'}
          <span role="status">{note ? ` · ${note}` : ''}</span>
        </p>
      </div>
      <p className="muted small host-legend">{hostActionsLegend}</p>
      <div className="table-wrap">
        <table className="devices network">
          <thead>
            <tr>
              <th>Name</th>
              <th>Vendor</th>
              <th>IP</th>
              <th>Last seen</th>
              <th>MAC</th>
              {source ? <th>Source</th> : null}
              <th>
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {list.map((h) => (
              <tr
                key={h.mac}
                className={h.state === 'ignored' ? 'host-ignored' : undefined}
                aria-label={`${hostName(h)}, unmanaged${h.state ? `, ${h.state}` : ''}`}
              >
                <td>
                  <span className="name-cell">
                    <span className="dot dot-unmanaged" role="img" aria-label="Unmanaged" title="Unmanaged: no agent" />
                    <span className="name">{hostName(h)}</span>
                    {h.state === 'known' ? <span className="badge badge-quiet">Known</span> : null}
                    {h.state === 'ignored' ? <span className="badge badge-quiet">Ignored</span> : null}
                  </span>
                  <span className="host-kind muted" title={hostKindTitle(h)}>
                    <svg width="12" height="12" viewBox="0 0 16 16" aria-hidden="true">
                      <path d={hostKinds[h.kind].path} />
                    </svg>
                    {hostKinds[h.kind].label}
                    <span className="host-ip-inline mono"> · {h.ip}</span>
                  </span>
                </td>
                <td className="muted" title={vendorLabel(h)}>
                  {vendorLabel(h)}
                </td>
                <td className="mono">{h.ip}</td>
                <td className="muted">{relativeTime(h.last_seen, Math.max(now, Date.parse(h.last_seen)))}</td>
                <td className="mono muted">{h.mac}</td>
                {source ? (
                  <td>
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
                      <span
                        className="scanned-by muted"
                        title={`Found by the ARP sweep from ${scannerName(h.scanned_by)}'s agent`}
                      >
                        Scanned by {scannerName(h.scanned_by)}
                      </span>
                    ) : null}
                  </td>
                ) : null}
                <td className="row-end">
                  <HostActions host={h} onInstall={onAdd} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}
