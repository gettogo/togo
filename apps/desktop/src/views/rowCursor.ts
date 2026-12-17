// Which index row holds the keyboard focus. Kept by row ID, so rows that
// arrive or leave never move it to another job.

/** The row that takes Tab: the one the reader moved to, else the open job, else the first. */
export function activeRow(order: readonly string[], cursor: string | null, openId: string | null): string | null {
  if (cursor && order.includes(cursor)) return cursor;
  if (openId && order.includes(openId)) return openId;
  return order[0] ?? null;
}

/** Where a key moves the cursor; "find" means back up into the Find field. */
export function moveRow(order: readonly string[], active: string | null, key: string): string | "find" | null {
  const i = active ? order.indexOf(active) : -1;
  switch (key) {
    case "ArrowDown":
      return order[Math.min(order.length - 1, i + 1)] ?? null;
    case "ArrowUp":
      return i <= 0 ? "find" : order[i - 1]!;
    case "Home":
      return order[0] ?? null;
    case "End":
      return order[order.length - 1] ?? null;
    default:
      return null;
  }
}
