// The hub's problems with an automation file, put where the visual editor shows the thing they
// are about: a step, one of its fields, or the automation's name and id. The hub writes them for
// the file and the CLI (a line, a step id, a flag to run); the form says them in its own words.
// What cannot be placed is still shown, above the form: nothing is dropped. No React here: test/
// runs this under Node (web/test/automation-problems.test.mjs).

import type { AutomationModel, Section } from './model.ts';

export interface Problem {
  line: number;
  message: string;
}

/** A problem as the form shows it, and the field it is about, if one. */
export interface PlacedProblem {
  field?: string;
  message: string;
}

export interface Placement {
  /** About the automation itself (its id, its name), by key. */
  about: PlacedProblem[];
  /** About a step, by "section:index". */
  steps: Record<string, PlacedProblem[]>;
  /** About nothing the form shows on its own. */
  general: string[];
}

export const stepKey = (section: Section, index: number) => `${section}:${String(index)}`;

const sectionWord: Record<string, Section> = { trigger: 'triggers', condition: 'conditions', action: 'actions' };

/** The hub's words, for the form: no step id in front, no CLI flag, the next thing to do. */
export function friendly(message: string): string {
  let m = message.replace(/^(trigger|condition|action) [\w-]+: /, '');
  m = m.replace(/\s*\(see hearth [^)]*\)/g, '');
  const channel = /^no notification channel "([^"]*)" on this hub$/.exec(m);
  if (channel) {
    return `There is no channel called "${channel[1] ?? ''}" on this hub. Pick one, or add a new channel.`;
  }
  if (/^channel is required/.test(m)) {
    return 'Pick a channel.';
  }
  m = m.replace(/^([a-z])/, (c) => c.toUpperCase());
  return /[.!?]$/.test(m) ? m : `${m}.`;
}

/** The field a message is about, when it names one of the step's keys first ("message is required"). */
function fieldOfMessage(message: string, keys: string[]): string | undefined {
  const m = message.replace(/^(trigger|condition|action) [\w-]+: /, '');
  if (/^no notification channel |^channel is required/.test(m)) {
    return 'channel';
  }
  const first = /^([a-z_]+) (is|must|needs|has)\b/.exec(m)?.[1];
  return first !== undefined && keys.includes(first) ? first : undefined;
}

/** Places each problem on the step and field whose lines it points at. */
export function placeProblems(model: AutomationModel, problems: Problem[]): Placement {
  const out: Placement = { about: [], steps: {}, general: [] };
  const sections = Object.keys(model.blocks) as Section[];
  for (const p of problems) {
    // A list the hub calls empty, while the form shows its steps: the steps' own problems say why.
    const empty = /needs at least one (trigger|action)$/.exec(p.message);
    if (empty) {
      const section = sectionWord[empty[1] ?? ''];
      if (section && model.blocks[section].length > 0) {
        continue;
      }
    }
    const message = friendly(p.message);
    let placed = false;
    for (const section of sections) {
      for (const block of model.blocks[section]) {
        const lines = block.lines;
        if (!lines || p.line < lines.start || p.line > lines.end) {
          continue;
        }
        // The hub points at the field's line, or at the step's with the field named in the message.
        const field =
          (p.line !== lines.start ? Object.entries(lines.keys).find(([, line]) => line === p.line)?.[0] : undefined) ??
          fieldOfMessage(p.message, Object.keys(lines.keys));
        const key = stepKey(section, block.index);
        (out.steps[key] ??= []).push(field && field !== 'type' ? { field, message } : { message });
        placed = true;
      }
    }
    if (placed) {
      continue;
    }
    // A step the hub names but the lines missed (a problem on the list's own line).
    const named = /^(trigger|condition|action) ([\w-]+): /.exec(p.message);
    const section = named ? sectionWord[named[1] ?? ''] : undefined;
    const block = section
      ? model.blocks[section].find((b) => b.kind === 'step' && (b.id || `${b.type}-${String(b.index + 1)}`) === named?.[2])
      : undefined;
    if (section && block) {
      (out.steps[stepKey(section, block.index)] ??= []).push({ message });
      continue;
    }
    // The root's own line is also the first key's: only a message about the id goes to the id.
    const top = Object.entries(model.keyLines ?? {}).find(([k, line]) => line === p.line && (k === 'description' || k === 'mode'));
    if (/^id "|automation id "/.test(p.message)) {
      out.about.push({ field: 'id', message });
    } else if (top) {
      out.about.push({ field: top[0], message });
    } else {
      out.general.push(message);
    }
  }
  return out;
}
