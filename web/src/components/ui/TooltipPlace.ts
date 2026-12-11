/** A box on screen, as getBoundingClientRect gives it. */
export interface Box {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

/**
 * Where a tooltip goes, in viewport pixels: above its anchor, its right edge on the anchor's,
 * moved left or right to stay margin pixels inside the viewport, and below the anchor when there
 * is no room above.
 */
export function placeTooltip(
  anchor: Box,
  tip: { width: number; height: number },
  viewport: { width: number; height: number },
  gap = 8,
  margin = 8,
): { left: number; top: number } {
  const maxLeft = viewport.width - margin - tip.width;
  const left = Math.max(margin, Math.min(anchor.right - tip.width, maxLeft));
  const above = anchor.top - gap - tip.height;
  const top = above >= margin ? above : Math.min(anchor.bottom + gap, Math.max(margin, viewport.height - margin - tip.height));
  return { left, top };
}
