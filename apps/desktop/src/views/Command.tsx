// A command shown whole. Lines break only between words; a single word is
// broken only when it is longer than the line. The text is not changed, so
// selecting and copying it gives exactly the command.

export function Command({ text, className = "cmd mono", label }: { text: string; className?: string; label?: string }) {
  const parts = text.split(/(\s+)/);
  return (
    <pre className={className} tabIndex={0} aria-label={label}>
      {parts.map((p, i) => (p === "" || /^\s+$/.test(p) ? p : <span key={i} className="w">{p}</span>))}
    </pre>
  );
}
