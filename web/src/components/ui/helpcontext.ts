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

/** The id of the shell's help panel, for an Info link's aria-controls while it shows that link's tip. */
export const helpPanelId = 'help-panel';

/**
 * What an Info link's aria-controls names: the help panel while it shows this link's tip, the link's
 * own box while that is open, and nothing otherwise, as an id that is not on the page is invalid.
 */
export function tipControls(s: { panelShowsIt: boolean; boxOpen: boolean; boxId: string }): string | undefined {
  return s.panelShowsIt ? helpPanelId : s.boxOpen ? s.boxId : undefined;
}
