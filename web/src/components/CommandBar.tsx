import { useEffect, useId, useRef, useState } from 'react';
import { useRunbookFiles } from '../api/admin.ts';
import { useAutomations } from '../api/automations.ts';
import { useDevices, useKubeClusters, useNetworkScan, useNotifyChannels, useRunbooks } from '../api/hooks.ts';
import { useESPHomeDevices } from '../api/esphome.ts';
import { useOpenWrtRouters } from '../api/openwrt.ts';
import { useOPNsenseFirewalls } from '../api/opnsense.ts';
import { useProxmoxServers } from '../api/proxmox.ts';
import { useUniFiControllers } from '../api/unifi.ts';
import { emptyCommands, findCommands, parseRecent, rememberRecent, type Command } from '../nav.ts';
import { kindLabel, platformCards } from '../platforms.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { pluginDeviceEntries, pluginNavItems } from '../pluginui.ts';
import { chooseTheme, useTheme } from '../theme.ts';
import { Icon } from './ui/Icon.tsx';

const recentKey = 'hearth.cmd.recent';

function storedRecent(): Command[] {
  try {
    return parseRecent(localStorage.getItem(recentKey));
  } catch {
    return [];
  }
}

/**
 * Finds a page, a device, a platform, a runbook, an automation or a notification channel by name
 * and opens it, and runs what the UI itself can do (add a device, scan the network, switch the
 * theme). Focused and empty, it offers the places opened from it last. "/" focuses it from
 * anywhere, the arrow keys move through the results, Enter takes one and Escape clears. It never
 * acts on a device: a runbook opens at its plan.
 */
export function CommandBar({
  cluster,
  className,
  autoFocus,
  onClose,
}: {
  cluster: boolean;
  className?: string;
  /** Focus the field on mount: the bar was opened on purpose (on a phone, from its button). */
  autoFocus?: boolean;
  /** Called once a result opened, or Escape left the bar. */
  onClose?: () => void;
}) {
  const devices = useDevices().data ?? [];
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const [focused, setFocused] = useState(false);
  const [recent, setRecent] = useState(storedRecent);
  const input = useRef<HTMLInputElement>(null);
  const listId = useId();
  const typed = query.trim() !== '';
  // Read only once something is typed: the bar is on every page, and these lists are not.
  const clusters = useKubeClusters(typed);
  const servers = useProxmoxServers(typed);
  const esp = useESPHomeDevices(typed);
  const owrt = useOpenWrtRouters(typed);
  const opn = useOPNsenseFirewalls(typed);
  const ufi = useUniFiControllers(typed);
  const runbooks = useRunbooks(typed);
  const files = useRunbookFiles(typed);
  const automations = useAutomations(typed);
  const channels = useNotifyChannels(typed);
  // Hub plugins' pages and devices: the views are read once per load (the navigation reads them too).
  const pluginViews = usePluginViews().data?.plugins ?? [];
  const pluginRuntime = usePlugins(typed).data?.plugins ?? [];
  const scan = useNetworkScan();
  const theme = useTheme();
  const results = typed
    ? findCommands(query, {
        devices,
        platforms: platformCards(
          clusters.data ?? [],
          servers.data ?? [],
          esp.data ?? [],
          owrt.data ?? [],
          opn.data ?? [],
          ufi.data ?? [],
        ).map((p) => ({
          name: p.name,
          kind: kindLabel[p.kind],
          hash: p.hash,
        })),
        runbooks: runbooks.data?.runbooks,
        automations: automations.data,
        channels: channels.data,
        pluginPages: pluginNavItems(pluginViews),
        pluginDevices: pluginDeviceEntries(pluginViews, pluginRuntime),
        cluster,
        theme,
        editable: files.isSuccess,
      })
    : focused
      ? emptyCommands(recent, { theme })
      : [];
  const current = Math.min(active, results.length - 1);
  const open = results.length > 0 || (typed && focused);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) {
        return;
      }
      const t = e.target;
      if (t instanceof HTMLElement && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName))) {
        return;
      }
      // Two bars exist, one for wide screens and one for phones: only the one in sight answers.
      const el = input.current;
      if (!el || el.offsetParent === null) {
        return;
      }
      e.preventDefault();
      el.focus();
    };
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('keydown', onKey);
    };
  }, []);

  const take = (cmd: Command) => {
    if (cmd.theme) {
      chooseTheme(cmd.theme);
    }
    if (cmd.run === 'scan' && !scan.state.running) {
      scan.start.mutate();
    }
    if (cmd.hash !== undefined) {
      window.location.hash = cmd.hash;
    }
    const next = rememberRecent(recent, cmd);
    if (next !== recent) {
      setRecent(next);
      try {
        localStorage.setItem(recentKey, JSON.stringify(next));
      } catch {
        // Private mode: remembered for this page only.
      }
    }
    setQuery('');
    setActive(0);
    input.current?.blur();
    onClose?.();
  };

  return (
    <div className={className ? `cmd ${className}` : 'cmd'}>
      <label className="cmdbar">
        <Icon name="search" size={16} />
        <input
          ref={input}
          type="text"
          role="combobox"
          aria-label="Find a page, a device or something to run"
          aria-expanded={results.length > 0}
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={results.length > 0 ? `${listId}-${String(current)}` : undefined}
          placeholder="Search devices, pages or actions"
          autoFocus={autoFocus}
          autoComplete="off"
          spellCheck={false}
          value={query}
          onFocus={() => {
            setFocused(true);
          }}
          onBlur={() => {
            setFocused(false);
            setActive(0);
          }}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
          }}
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown' && results.length > 0) {
              e.preventDefault();
              setActive((current + 1) % results.length);
            } else if (e.key === 'ArrowUp' && results.length > 0) {
              e.preventDefault();
              setActive((current + results.length - 1) % results.length);
            } else if (e.key === 'Enter' && results.length > 0) {
              e.preventDefault();
              const pick = results[current];
              if (pick) {
                take(pick);
              }
            } else if (e.key === 'Escape') {
              setQuery('');
              setActive(0);
              input.current?.blur();
              onClose?.();
            }
          }}
        />
        <kbd aria-hidden="true">/</kbd>
      </label>
      {results.length > 0 ? (
        <div className="cmd-results">
          {typed ? null : (
            <p className="cmd-group" aria-hidden="true">
              {recent.length > 0 ? 'Recent' : 'Try'}
            </p>
          )}
          <ul id={listId} role="listbox" aria-label={typed ? 'Results' : recent.length > 0 ? 'Recent' : 'Suggestions'}>
            {results.map((r, i) => (
              <li
                key={`${r.kind}:${r.label}`}
                id={`${listId}-${String(i)}`}
                role="option"
                aria-selected={i === current}
                className="cmd-result"
                // mousedown, not click: the input must not lose focus before the result opens.
                onMouseDown={(e) => {
                  e.preventDefault();
                  take(r);
                }}
                onMouseEnter={() => {
                  setActive(i);
                }}
              >
                <span className="cmd-kind">{r.kind}</span>
                <span className="cmd-label">{r.label}</span>
                <span className="cmd-hint">{r.hint}</span>
              </li>
            ))}
          </ul>
        </div>
      ) : open ? (
        <p id={listId} className="cmd-results cmd-none" role="status">
          No results for “{query.trim()}”. Try a device, a page, an automation or an action such as “scan”.
        </p>
      ) : null}
    </div>
  );
}
