// How an Info link reaches the shell's help panel, apart from the components (HelpPanel.tsx, Tip.tsx).

import { createContext, useContext } from 'react';
import type { TipId } from '../../tips.ts';

export interface HelpApi {
  /** Opens the help panel on a tip; opener gets the focus back when it closes. */
  open: (id: TipId, opener: HTMLElement | null) => void;
  close: () => void;
  /** The tip shown, if any. */
  current?: TipId;
}

export const HelpContext = createContext<HelpApi | null>(null);

/** The help panel, or null outside the shell (the old popover is used then). */
export function useHelp(): HelpApi | null {
  return useContext(HelpContext);
}
