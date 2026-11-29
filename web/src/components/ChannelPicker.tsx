import { useState } from 'react';
import { createPortal } from 'react-dom';
import { useNotifyChannels } from '../api/hooks.ts';
import { ChannelDialog } from './ChannelDialog.tsx';

/** The option that opens the new-channel dialog: never a value of the file. */
const addNew = '\u0000new';

/**
 * Picks one of the hub's notification channels, or adds one in place: "+ New channel" opens the
 * channel dialog, and the channel saved there is picked. A value the hub has no channel for is
 * kept, and said.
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
  const unknown = value !== '' && !names.includes(value) && channels.isSuccess;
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
        <option value="">{channels.isPending ? 'Loading channels…' : names.length === 0 ? 'No channels yet' : 'Choose a channel…'}</option>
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
