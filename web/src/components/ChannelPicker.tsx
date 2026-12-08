import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useNotifyChannels } from '../api/hooks.ts';
import { channelFromHash, setUpChannelHref } from '../automations/channelreturn.ts';
import { channelReturnStep } from '../createflow.ts';
import { ChannelDialog } from './ChannelDialog.tsx';
import './ChannelPicker.css';

/** The option that opens the new-channel dialog: never a value of the file. */
const addNew = '\u0000new';

/**
 * Picks one of the hub's notification channels. With none yet, it links to the wizard that sets one
 * up (an unsaved editor keeps its draft); with some, "+ New channel" opens the channel dialog in
 * place, and the channel saved there is picked. A value the hub has no channel for is kept, and said.
 */
export function ChannelPicker({
  id,
  value,
  onChange,
  required = false,
  describedBy,
  invalid = false,
}: {
  id?: string;
  value: string;
  onChange: (name: string) => void;
  required?: boolean;
  describedBy?: string;
  invalid?: boolean;
}) {
  const channels = useNotifyChannels();
  // A channel saved here is listed before every hub has it and the list is fetched again.
  const [added, setAdded] = useState<string[]>([]);
  const [adding, setAdding] = useState(false);
  const names = [...new Set([...(channels.data ?? []).map((c) => c.name), ...added])].sort();
  // Back from the wizard with the channel it made: pick it once the hub lists it. Hubs apply a new
  // channel within seconds, so a list fetched before then is fetched again, a few times, not read
  // as "no such channel".
  const [back, setBack] = useState(() => channelFromHash(window.location.hash));
  const tries = useRef(0);
  // The latest onChange, so a parent's new function each render does not restart the wait.
  const pick = useRef(onChange);
  useEffect(() => {
    pick.current = onChange;
  }, [onChange]);
  const { isSuccess, isFetching, data, refetch } = channels;
  useEffect(() => {
    if (back === '' || !isSuccess) {
      return;
    }
    const step = value !== '' ? 'drop' : channelReturnStep(back, data.map((c) => c.name), isFetching, tries.current);
    if (step === 'pick') {
      pick.current(back);
    }
    if (step === 'pick' || step === 'drop') {
      setBack('');
      return;
    }
    if (step === 'refetch') {
      const t = setTimeout(() => {
        tries.current += 1;
        void refetch();
      }, 1500);
      return () => {
        clearTimeout(t);
      };
    }
  }, [back, isSuccess, isFetching, data, value, refetch]);
  const waiting = back !== '' && value === '';
  const unknown = value !== '' && !names.includes(value) && channels.isSuccess;
  // Nothing to pick from and nothing picked: the way to get a channel is the one control.
  if (channels.isSuccess && names.length === 0 && value === '' && !waiting) {
    return (
      <span className="channel-none" aria-describedby={describedBy}>
        <span className="muted small">No channel yet.</span>
        <a id={id} className="btn btn-small" href={setUpChannelHref(window.location.hash)}>
          Set up notifications
        </a>
      </span>
    );
  }
  return (
    <>
      <select
        id={id}
        value={value}
        required={required}
        aria-invalid={invalid || unknown}
        aria-describedby={describedBy}
        onChange={(e) => {
          if (e.target.value === addNew) {
            setAdding(true);
            return;
          }
          onChange(e.target.value);
        }}
      >
        <option value="">{channels.isPending ? 'Loading channels…' : waiting ? `Waiting for ${back}…` : names.length === 0 ? 'No channels yet' : 'Choose a channel…'}</option>
        {unknown ? <option value={value}>{value} (not on this hub)</option> : null}
        {names.map((n) => (
          <option key={n} value={n}>
            {n}
          </option>
        ))}
        <option value={addNew}>+ New channel…</option>
      </select>
      {/* Apart from the page: the editor around the picker may be a form of its own. */}
      {adding
        ? createPortal(
            <ChannelDialog
              onClose={() => {
                setAdding(false);
              }}
              onSaved={(name) => {
                setAdded((a) => [...a, name]);
                setAdding(false);
                onChange(name);
              }}
            />,
            document.body,
          )
        : null}
    </>
  );
}
