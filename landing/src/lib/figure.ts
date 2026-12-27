export const WALLS = ["network", "kernel", "files", "keys"] as const;

export type Wall = (typeof WALLS)[number];
export type Verdicts = Record<Wall, "proved" | "broken">;

export const SIZE = 100;
export const RINGS = 6;

const CENTER = SIZE / 2;
const HALF = 31;
const THICK = 3;
const GAP = 9;
const REACH = CENTER - HALF;

export const BAYER = [
  [0, 32, 8, 40, 2, 34, 10, 42],
  [48, 16, 56, 24, 50, 18, 58, 26],
  [12, 44, 4, 36, 14, 46, 6, 38],
  [60, 28, 52, 20, 62, 30, 54, 22],
  [3, 35, 11, 43, 1, 33, 9, 41],
  [51, 19, 59, 27, 49, 17, 57, 25],
  [15, 47, 7, 39, 13, 45, 5, 37],
  [63, 31, 55, 23, 61, 29, 53, 21],
];

const AGENT = [
  "      ####      ",
  "      ####      ",
  "      ####      ",
  "      ####      ",
  "################",
  "################",
  "################",
  "################",
  "##....####....##",
  "##....####....##",
  "##....####....##",
  "##....####....##",
  "################",
  "################",
  "################",
  "################",
  "################",
  "################",
];

type Cell = [x: number, y: number];

function path(cells: Cell[]): string {
  let row = -1;
  let last = 0;
  return cells
    .map(([x, y]) => {
      const step = y === row ? `m${x - last} 0h0` : `M${x + 0.5} ${y + 0.5}h0`;
      row = y;
      last = x;
      return step;
    })
    .join("");
}

function facing(wall: number, x: number, y: number) {
  const dx = x + 0.5 - CENTER;
  const dy = y + 0.5 - CENTER;
  const [out, along] = [
    [-dy, dx],
    [dx, dy],
    [dy, -dx],
    [-dx, -dy],
  ][wall];
  return { out, along: Math.abs(along) };
}

export function draw(verdicts: Verdicts) {
  const agent: Cell[] = [];
  const walls: Cell[][] = WALLS.map(() => []);
  const field: Cell[][] = Array.from({ length: RINGS }, () => []);
  const leaks: Cell[][] = Array.from({ length: RINGS }, () => []);

  const left = CENTER - AGENT[0].length / 2;
  const top = Math.floor(CENTER - AGENT.length / 2);

  for (let y = 0; y < SIZE; y++) {
    for (let x = 0; x < SIZE; x++) {
      const glyph = AGENT[y - top]?.[x - left] ?? " ";
      if (glyph !== " ") {
        if (glyph === "#") agent.push([x, y]);
        continue;
      }

      const sides = WALLS.map((_, i) => facing(i, x, y));
      const side = sides.reduce((a, b, i) => (b.out > sides[a].out ? i : a), 0);
      const { out, along } = sides[side];
      const open = verdicts[WALLS[side]] === "broken";
      const threshold = (BAYER[y % 8][x % 8] + 0.5) / 64;

      if (out > HALF - THICK && out < HALF) {
        if (!open || along > GAP) walls[side].push([x, y]);
        else if (threshold < 0.8) field[RINGS - 1].push([x, y]);
        continue;
      }

      if (out < HALF) {
        const distance = Math.hypot(x + 0.5 - CENTER, y + 0.5 - CENTER);
        const glow = 0.66 - distance / 54;
        const stream = open ? 0.8 * (1 - (along / (GAP + 1)) ** 2) : 0;
        if (threshold < Math.max(glow, stream)) {
          const ring = Math.floor((distance / (HALF * 1.2)) * RINGS);
          field[Math.min(RINGS - 1, ring)].push([x, y]);
        }
        continue;
      }

      if (!open) continue;
      const beyond = (out - HALF) / REACH;
      const spread = GAP + (out - HALF) * 0.65;
      const density = 0.95 * (1 - beyond) * (1 - (along / spread) ** 2);
      if (along < spread && threshold < density) {
        leaks[Math.min(RINGS - 1, Math.floor(beyond * RINGS))].push([x, y]);
      }
    }
  }

  return {
    agent: path(agent),
    walls: walls.map(path),
    field: field.map(path),
    leaks: leaks.map(path),
  };
}

export const WAVE = 96;

export function wave(rows: number): string {
  const cells: Cell[] = [];
  for (let y = 0; y < rows; y++) {
    for (let x = 0; x < WAVE; x++) {
      const turn = (2 * Math.PI * x) / WAVE;
      const crest = 0.72 + 0.2 * Math.sin(turn) + 0.08 * Math.sin(2 * turn + 1);
      const density = Math.max(0, 1 - y / rows / crest) ** 1.3;
      if ((BAYER[y % 8][x % 8] + 0.5) / 64 < density) cells.push([x, y]);
    }
  }
  return path(cells);
}
