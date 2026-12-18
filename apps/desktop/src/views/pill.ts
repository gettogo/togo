// A rounded box drawn from plain pieces that only ever move and scale, so
// its size can change every frame without reflowing anything and its
// corners stay round: a core, a strip down each rounded side and a corner
// cap at each rounded corner. Pieces overlap by a pixel so no seam shows.
// Every piece is sized once to the largest box it will draw and only ever
// scaled down, so edges stay sharp.

const SIDES = ["core", "l", "r", "tl", "bl", "tr", "br"] as const;
type Part = (typeof SIDES)[number];

export interface Box { x: number; y: number; w: number; h: number }

export class Pill {
  private readonly parts: Record<Part, HTMLElement>;
  private bw = 1;
  private bh = 1;

  /** `left` and `right` are the corner radii of each side; 0 draws that side square. */
  constructor(readonly el: HTMLElement, private readonly left: number, private readonly right: number) {
    const made = {} as Record<Part, HTMLElement>;
    for (const p of SIDES) {
      let n = el.querySelector<HTMLElement>(`:scope > .${p}`);
      if (!n) { n = document.createElement("i"); n.className = p; el.append(n); }
      made[p] = n;
    }
    this.parts = made;
    const caps: [Part, number][] = [["tl", left], ["bl", left], ["tr", right], ["br", right]];
    for (const [p, r] of caps) {
      const s = made[p].style;
      s.width = s.height = `${r + 1}px`;
      if (!r) s.display = "none";
    }
    const round: [Part, "borderTopLeftRadius" | "borderBottomLeftRadius" | "borderTopRightRadius" | "borderBottomRightRadius", number][] = [
      ["tl", "borderTopLeftRadius", left], ["bl", "borderBottomLeftRadius", left], ["tr", "borderTopRightRadius", right], ["br", "borderBottomRightRadius", right],
    ];
    for (const [part, corner, r] of round) made[part].style[corner] = `${r}px`;
    if (!left) made.l.style.display = "none";
    if (!right) made.r.style.display = "none";
  }

  /** The largest box it will draw; pieces are cut to it once. */
  size(w: number, h: number): void {
    this.bw = Math.max(1, Math.ceil(w));
    this.bh = Math.max(1, Math.ceil(h));
    const p = this.parts;
    p.core.style.width = `${this.bw}px`;
    p.core.style.height = p.l.style.height = p.r.style.height = `${this.bh}px`;
    p.l.style.width = `${this.left + 1}px`;
    p.r.style.width = `${this.right + 1}px`;
  }

  draw({ x, y, w, h }: Box): void {
    const p = this.parts;
    const fit = (r: number) => (r ? Math.max(0, Math.min(r, (w * r) / (this.left + this.right), h / 2)) : 0);
    const rl = fit(this.left);
    const rr = fit(this.right);
    const t = (el: HTMLElement, tx: number, ty: number, sx: number, sy: number) => {
      el.style.transform = `translate(${tx.toFixed(2)}px, ${ty.toFixed(2)}px) scale(${Math.max(0, sx).toFixed(4)}, ${Math.max(0, sy).toFixed(4)})`;
    };
    t(p.core, x + rl, y, (w - rl - rr) / this.bw, h / this.bh);
    if (this.left) {
      const k = rl / this.left;
      t(p.l, x, y + rl, k, (h - 2 * rl) / this.bh);
      t(p.tl, x, y, k, k);
      t(p.bl, x, y + h - k * (this.left + 1), k, k);
    }
    if (this.right) {
      const k = rr / this.right;
      t(p.r, x + w - rr - k, y + rr, k, (h - 2 * rr) / this.bh);
      t(p.tr, x + w - k * (this.right + 1), y, k, k);
      t(p.br, x + w - k * (this.right + 1), y + h - k * (this.right + 1), k, k);
    }
  }
}
