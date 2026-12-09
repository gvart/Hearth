// The web terminal's ANSI colours, one set per theme. xterm's default palette suits neither page:
// on the light one its green and cyan prompts fall to about 3:1, on the dark one its blue and
// magenta. Every colour here reads at 4.5:1 or more on its theme's --bg (web/test/terminaltheme.test.mjs),
// but the ones programs also paint backgrounds with: "white" on the light theme, "black" on the dark
// one, kept as such so htop's black-on-cyan or a white-on-red badge still reads. Text in any colour
// on any background is then lifted to minimumContrast by xterm itself.

/** The contrast xterm keeps between each character and the background under it (WCAG AA). */
export const minimumContrast = 4.5;

/** The colours that are backgrounds as much as text: not held to the page's contrast on their own. */
export const backgroundColours: Record<'light' | 'dark', readonly string[]> = {
  light: ['white', 'brightWhite'],
  dark: ['black'],
};

export const lightAnsi = {
  black: '#1b1b1f',
  red: '#b3261e',
  green: '#17692e',
  yellow: '#7a5600',
  blue: '#0b57c2',
  magenta: '#8a2f99',
  cyan: '#0b6577',
  white: '#d3d4d8',
  brightBlack: '#55585f',
  brightRed: '#a1251b',
  brightGreen: '#146029',
  brightYellow: '#6d4c00',
  brightBlue: '#0a4fae',
  brightMagenta: '#7c2a8a',
  brightCyan: '#0a5a6a',
  brightWhite: '#ececf1',
} as const;

export const darkAnsi = {
  black: '#2e3036',
  red: '#ff7b72',
  green: '#56d364',
  yellow: '#e3b341',
  blue: '#79c0ff',
  magenta: '#d2a8ff',
  cyan: '#56d4dd',
  white: '#c9cbd1',
  brightBlack: '#9a9ca3',
  brightRed: '#ffa198',
  brightGreen: '#7ee787',
  brightYellow: '#f2cc60',
  brightBlue: '#a5d6ff',
  brightMagenta: '#e2c5ff',
  brightCyan: '#b3f0ff',
  brightWhite: '#f0f0f3',
} as const;

/** The WCAG contrast ratio of two #rrggbb colours. */
export function contrast(a: string, b: string): number {
  const channel = (hex: string, i: number) => {
    const v = parseInt(hex.slice(i, i + 2), 16) / 255;
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  };
  const lum = (hex: string) => 0.2126 * channel(hex, 1) + 0.7152 * channel(hex, 3) + 0.0722 * channel(hex, 5);
  const x = lum(a);
  const y = lum(b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}
