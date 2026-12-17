// A few drawn icons in one stroke weight. Decorative: the text beside each
// one carries the meaning, so screen readers skip them.

const paths = {
  plus: "M12 5v14M5 12h14",
  check: "m5 12.5 4.5 4.5L19 7.5",
  close: "M6.5 6.5l11 11m0-11-11 11",
  right: "m9.5 6 6 6-6 6",
  down: "m6 9.5 6 6 6-6",
  up: "M12 19V5.5M6 11l6-6 6 6",
  back: "M14.5 5.5 8 12l6.5 6.5",
  term: "M5 7l5 5-5 5M12.5 17H19",
  split: "M4 5.5h16v13H4zM9.5 5.5v13M15 5.5v13",
  focus: "M4 9V5h4M16 5h4v4M20 15v4h-4M8 19H4v-4",
  search: "M10.5 5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11Zm4 9.5L19 19",
  cross: "M12 7v6M12 16.5h.01",
  local: "M4 6h16v10H4zM9 19.5h6M12 16v3.5",
} as const;

export type IconName = keyof typeof paths;

export function Icon({ name, className }: { name: IconName; className?: string }) {
  return (
    <svg className={className ? `ic ${className}` : "ic"} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <path d={paths[name]} />
    </svg>
  );
}

/** The Togo mark. Its dot lights only while something needs a person. */
export function Mark({ lit }: { lit: boolean }) {
  return (
    <svg className={lit ? "mark" : "mark calm"} viewBox="0 0 44 20" aria-hidden="true" focusable="false">
      <path className="chev" d="m4 4 7 6-7 6" />
      <path className="dots" d="M17 13.5h.01M22 12h.01M27 10h.01" />
      <circle cx="36" cy="7.5" r="3.6" />
    </svg>
  );
}
