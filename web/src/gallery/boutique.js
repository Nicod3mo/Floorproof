// Builds a boutique from a placement manifest as real Gaussian splats.
//
// Each scene is a set of PackedSplats filled procedurally (see splatkit.js):
// the floor plus every fixture in one part, and each wall in its own part so
// the gallery can hide a wall when the camera moves behind it. Geometry is
// seeded by fixture ID, so a fixture looks identical in the planned and the
// observed scene and only its placement differs.
import { PackedSplats } from '@sparkjsdev/spark';
import { footprint } from '../geometry.js';
import {
  FACE,
  SIDES,
  SplatWriter,
  box,
  disk,
  ellipsoid,
  hashString,
  hexToRgb,
  luminance,
  mixRgb,
  orientDisc,
  polyline,
  rect,
  rod,
  scaleRgb,
  setRgb,
  tube,
} from './splatkit.js';
import * as THREE from 'three';

/** Nominal sample densities in splats per square metre at standard quality. */
const DENSITY = { floor: 105, wall: 55, trim: 260, panel: 170, frame: 380, detail: 620 };

/**
 * Per-scene splat budgets. "low" is the default on software WebGL (for example
 * SwiftShader in CI), where frame time grows with the number of splats drawn.
 */
export const SPLAT_CAP = Object.freeze({ low: 30_000, standard: 78_000, high: 320_000 });
const QUALITY_DENSITY = Object.freeze({ low: 0.4, standard: 1, high: 2.25 });

const PARTS = ['main', 'back', 'left', 'right'];

const rgb = hexToRgb;
const FLOOR_OAK = rgb('#d6c4a6');
const BACK_WALL = rgb('#5b6e63');
const SIDE_WALL = rgb('#e6dfd3');
const SKIRTING = rgb('#2f2b28');
const WALL_CAP = rgb('#20262d');
const MARBLE = rgb('#efebe4');
const STONE = rgb('#e8e4dd');
const DARK = rgb('#1c1f24');
const METAL = rgb('#2b2d31');
const CASTER = rgb('#24262a');
const BENCH = rgb('#b9946b');
const KRAFT = rgb('#c49a6c');
const GOLD = rgb('#d4af37');
const HANDLE = rgb('#7a4e33');
const BOX_COLORS = ['#c8a27a', '#f2eee6', '#2d2d30', '#a9b4a4'].map(rgb);
const TEXTILES = [
  '#1f3a5f', '#e9dfcf', '#b5523b', '#6b7b4b', '#3c3c43', '#d9a5a0',
  '#4f7cac', '#c9a227', '#8c6f5a', '#f4f1ea', '#7a3b52', '#2f6f6a',
].map(rgb);

const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v));
const pick = (w, list) => list[Math.floor(w.rand() * list.length) % list.length];

function pickPalette(w, size) {
  const pool = TEXTILES.slice();
  const palette = [];
  while (palette.length < size && pool.length) palette.push(pool.splice(Math.floor(w.rand() * pool.length), 1)[0]);
  return palette;
}

// --- Fixture types ------------------------------------------------------------

const TYPE_ALIASES = {
  shelving: ['shelving', 'shelf', 'shelves', 'shelf-unit', 'gondola', 'wall-bay', 'bookcase'],
  rack: ['rack', 'clothing-rack', 'garment-rack', 'clothes-rack', 'rail', 'clothing-rail'],
  table: ['table', 'display-table', 'nesting-table'],
  pedestal: ['pedestal', 'promo-pedestal', 'plinth', 'podium', 'riser'],
  mannequin: ['mannequin', 'manikin', 'mannikin', 'dress-form'],
  'fitting-room': ['fitting-room', 'fitting-booth', 'changing-room', 'dressing-room'],
  register: ['register', 'cash-register', 'cash-wrap', 'cashwrap', 'checkout', 'pos', 'till', 'counter'],
};
const TYPE_LOOKUP = new Map(Object.entries(TYPE_ALIASES).flatMap(([kind, names]) => names.map((name) => [name, kind])));

/** Map a manifest type onto a fixture builder; anything unknown is a box. */
export function fixtureKind(type) {
  const key = String(type ?? '').trim().toLowerCase().replace(/[\s_]+/g, '-');
  return TYPE_LOOKUP.get(key) ?? 'box';
}

/** Smallest local size (length, depth, height) a dedicated builder can draw. */
const MIN_SIZE = {
  shelving: [0.3, 0.15, 0.4],
  rack: [0.4, 0.12, 0.6],
  table: [0.2, 0.2, 0.2],
  pedestal: [0.1, 0.1, 0.1],
  mannequin: [0.15, 0.15, 0.5],
  'fitting-room': [0.5, 0.5, 1],
  register: [0.5, 0.3, 0.4],
};

/**
 * Fixtures have no rotation field, so infer which way one faces: elongated
 * fixtures face across their short axis, away from the nearer wall; square
 * ones turn their back to the nearest wall. Display pieces face the open
 * storefront (+z). Returns quarter turns mapping the local front (+z) into the
 * world, plus the local length (x) and depth (z).
 */
function orient(item, room, kind) {
  const { width, depth } = item.dimensions;
  if (kind === 'pedestal' || kind === 'mannequin') return { turns: 0, length: width, depth };
  const { x, z } = item.position;
  const gaps = { '-z': z - room.z0, '+z': room.z1 - z, '-x': x - room.x0, '+x': room.x1 - x };
  let back;
  if (width >= depth * 1.2) back = gaps['+z'] < gaps['-z'] ? '+z' : '-z';
  else if (depth >= width * 1.2) back = gaps['+x'] < gaps['-x'] ? '+x' : '-x';
  else back = Object.entries(gaps).sort((a, b) => a[1] - b[1])[0][0];
  const turns = { '-z': 0, '-x': 1, '+z': 2, '+x': 3 }[back];
  return turns % 2 === 1 ? { turns, length: depth, depth: width } : { turns, length: width, depth };
}

// --- Baked contact shadows ------------------------------------------------------

const SHADOW_STRENGTH = { rack: 0.3, table: 0.3, mannequin: 0.28, pedestal: 0.45, register: 0.45 };

/**
 * Soft contact shadows baked into the floor colour. Overlapping translucent
 * shadow splats would fight the floor in Spark's back-to-front sort, so the
 * floor samples are darkened instead. A 1 m grid keeps lookups cheap for
 * large imports.
 */
class ShadowField {
  constructor(items) {
    this.cells = new Map();
    for (const item of items) {
      if (item.position.y > 1) continue;
      const f = footprint(item);
      const reach = clamp(0.1 + 0.09 * f.height, 0.14, 0.4);
      const entry = { x0: f.x0, x1: f.x1, z0: f.z0, z1: f.z1, reach, strength: SHADOW_STRENGTH[fixtureKind(item.type)] ?? 0.42 };
      for (let ix = Math.floor(f.x0 - reach); ix <= Math.floor(f.x1 + reach); ix++) {
        for (let iz = Math.floor(f.z0 - reach); iz <= Math.floor(f.z1 + reach); iz++) {
          const key = `${ix},${iz}`;
          const list = this.cells.get(key);
          if (list) list.push(entry);
          else this.cells.set(key, [entry]);
        }
      }
    }
  }

  /** Occlusion in [0, 1) at a floor point. */
  at(x, z) {
    const list = this.cells.get(`${Math.floor(x)},${Math.floor(z)}`);
    if (!list) return 0;
    let light = 1;
    for (const e of list) {
      const d = Math.hypot(Math.max(e.x0 - x, 0, x - e.x1), Math.max(e.z0 - z, 0, z - e.z1));
      if (d >= e.reach) continue;
      const t = 1 - d / e.reach;
      light *= 1 - e.strength * t * t;
    }
    return 1 - light;
  }
}

// --- Room shell -----------------------------------------------------------------

function buildFloor(w, room, shadows) {
  w.setFrame(0, 0, 0, 0);
  w.reseed(hashString('floor'));
  const plankWidth = 0.19;
  const rows = Math.max(1, Math.ceil((room.z1 - room.z0) / plankWidth - 1e-6));
  for (let row = 0; row < rows; row++) {
    const z0 = room.z0 + row * plankWidth;
    const z1 = Math.min(room.z1, z0 + plankWidth);
    let x = room.x0 - w.rand() * 1.4;
    while (x < room.x1) {
      const start = x;
      const length = 1.1 + w.rand() * 1.0;
      const tone = 0.9 + w.rand() * 0.15;
      const warmth = (w.rand() - 0.5) * 0.06;
      const plank = [FLOOR_OAK[0] * tone * (1 + warmth), FLOOR_OAK[1] * tone, FLOOR_OAK[2] * tone * (1 - warmth)];
      const xa = Math.max(room.x0, start);
      const xb = Math.min(room.x1, start + length);
      if (xb - xa > 0.02) {
        rect(w, [xa, 0, z1], [xb - xa, 0, 0], [0, 0, -(z1 - z0)], {
          perM2: DENSITY.floor,
          aniso: 2,
          jitter: 0.15,
          noise: 0.025,
          colorAt: (a, b, out) => {
            const px = xa + a * (xb - xa);
            let k = 1 - shadows.at(px, z1 - b * (z1 - z0));
            if (b < 0.2 || b > 0.8) k *= 0.94; // seam between plank rows
            if (Math.min(px - start, start + length - px) < 0.035) k *= 0.82; // butt joint
            return setRgb(out, plank, k);
          },
        });
      }
      x = start + length;
    }
  }
}

/** Wall planes: inner face start point, run direction, inward normal (x, z) and plane offset. */
function wallSpec(part, room) {
  switch (part) {
    case 'back':
      return { p: [room.x0, 0, room.z0], u: [room.x1 - room.x0, 0, 0], cap: [0, 0, -1], normal: [0, 1], offset: -room.z0 };
    case 'left':
      return { p: [room.x0, 0, room.z1], u: [0, 0, room.z0 - room.z1], cap: [-1, 0, 0], normal: [1, 0], offset: -room.x0 };
    default:
      return { p: [room.x1, 0, room.z0], u: [0, 0, room.z1 - room.z0], cap: [1, 0, 0], normal: [-1, 0], offset: room.x1 };
  }
}

function buildWall(w, part, room) {
  const spec = wallSpec(part, room);
  w.setFrame(0, 0, 0, 0);
  w.reseed(hashString(`wall:${part}`));
  const H = room.height;
  const color = part === 'back' ? BACK_WALL : SIDE_WALL;
  const skirting = Math.min(0.12, H * 0.05);
  const [px, , pz] = spec.p;
  // The storefront side stays open so the camera can look in.
  rect(w, spec.p, spec.u, [0, skirting, 0], { perM2: DENSITY.trim, color: SKIRTING, noise: 0.02 });
  rect(w, [px, skirting, pz], spec.u, [0, H - skirting, 0], {
    perM2: DENSITY.wall,
    noise: 0.015,
    jitter: 0.25,
    // Darker toward the floor: a cheap ambient-occlusion cue.
    colorAt: (a, b, out) => setRgb(out, color, 0.8 + 0.2 * Math.min(1, (skirting + b * (H - skirting)) / 0.9)),
  });
  // A dark cap on top reads as the cut-away wall section.
  const t = 0.12;
  rect(w, [px, H, pz], spec.u, [spec.cap[0] * t, 0, spec.cap[2] * t], { perM2: DENSITY.trim, color: WALL_CAP, noise: 0.02 });
}

// --- Fixtures -----------------------------------------------------------------

function foldedStack(w, cx, y, cz, sw, sh, sd, color, faces = FACE.front | FACE.top | FACE.left | FACE.right) {
  // Alternate sample rows read as folded layers at any density.
  const folds = { colorAt: (a, b, out, i, j) => setRgb(out, color, j % 2 === 1 ? 0.84 : 1) };
  box(w, cx, y, cz, sw, sh, sd, {
    perM2: DENSITY.detail,
    color,
    faces,
    edge: 0.9,
    byFace: { front: folds, back: folds, left: folds, right: folds },
  });
}

function displayObject(w, cx, y, cz, width, clearance, color) {
  const height = Math.min(clearance * 0.8, 0.32);
  const radius = Math.min(width * 0.32, 0.09);
  if (w.rand() < 0.55) {
    tube(w, [cx, y, cz], radius * 0.8, radius * 0.45, height, color, { perM2: DENSITY.detail });
  } else {
    ellipsoid(w, [cx, y + height * 0.4, cz], [radius, height * 0.4, radius], color, { perM2: DENSITY.detail });
  }
}

function shelfGoods(w, width, depth, y, clearance, level, levels, palette) {
  const style = level === 0 ? 'boxes' : level === levels - 1 && levels >= 3 ? 'display' : 'folded';
  const usable = depth - 0.06;
  const end = width / 2 - 0.03;
  let x = -width / 2 + 0.03;
  for (;;) {
    const sw = style === 'display' ? 0.14 + w.rand() * 0.1 : 0.2 + w.rand() * 0.12;
    if (x + sw > end) break;
    const cx = x + sw / 2;
    if (style === 'folded') {
      const sh = clearance * (0.42 + w.rand() * 0.38);
      const sd = usable * (0.7 + w.rand() * 0.2);
      foldedStack(w, cx, y, depth / 2 - 0.03 - sd / 2, sw, sh, sd, pick(w, palette));
    } else if (style === 'boxes') {
      const sh = clearance * (0.55 + w.rand() * 0.3);
      const sd = usable * 0.85;
      box(w, cx, y, depth / 2 - 0.03 - sd / 2, sw, sh, sd, {
        perM2: DENSITY.detail * 0.8,
        color: pick(w, BOX_COLORS),
        faces: FACE.front | FACE.top | FACE.left | FACE.right,
        edge: 0.85,
      });
    } else {
      displayObject(w, cx, y, 0, sw, clearance, pick(w, palette));
    }
    x += sw + 0.03 + w.rand() * 0.05;
  }
}

/** Wall shelving: uprights, recessed back panel, kick plate, shelves and goods. */
function shelving(w, L, D, H, color) {
  const t = Math.min(0.035, L * 0.06, D * 0.2);
  const plinth = Math.min(0.1, H * 0.08);
  const board = Math.min(0.028, H * 0.03);
  for (const side of [-1, 1]) {
    box(w, side * (L / 2 - t / 2), 0, 0, t, H, D, {
      perM2: DENSITY.frame,
      color,
      faces: FACE.left | FACE.right | FACE.front | FACE.top,
      edge: 0.9,
    });
  }
  const inner = L - 2 * t;
  rect(w, [-inner / 2, plinth, -D / 2 + 0.012], [inner, 0, 0], [0, H - plinth, 0], {
    perM2: DENSITY.panel,
    color: scaleRgb(color, 0.7),
    noise: 0.03,
  });
  box(w, 0, 0, D / 2 - 0.035, inner, plinth, 0.03, { perM2: DENSITY.frame, color: scaleRgb(color, 0.55), faces: FACE.front | FACE.top });
  const levels = clamp(Math.round((H - plinth) / 0.42), 2, 6);
  const pitch = (H - plinth - board) / levels;
  const palette = pickPalette(w, 5);
  const shelf = mixRgb(color, [1, 1, 1], 0.06);
  for (let level = 0; level <= levels; level++) {
    const y = plinth + level * pitch;
    box(w, 0, y, 0.006, inner, board, D - 0.03, { perM2: DENSITY.frame, color: shelf, faces: FACE.top | FACE.front, edge: 0.92 });
    if (level < levels) shelfGoods(w, inner, D, y + board, pitch - board - 0.03, level, levels, palette);
  }
}

function garment(w, x, top, width, length, color) {
  const phase = w.rand() * Math.PI * 2;
  // A soft sheet perpendicular to the rail; the shoulders taper to the hanger.
  rect(w, [x, top - length, -width / 2], [0, 0, width], [0, length, 0], {
    perM2: DENSITY.detail * 0.7,
    thickness: 0.012,
    noise: 0.03,
    colorAt: (a, b, out) => {
      const half = b > 0.86 ? 1 - ((b - 0.86) / 0.14) * 0.45 : 1;
      if (Math.abs(a - 0.5) * 2 > half) return null;
      return setRgb(out, color, 0.9 + 0.1 * Math.sin(a * Math.PI * 7 + phase));
    },
  });
}

/** Chrome clothing rack: feet with casters, uprights, rail and hanging garments. */
function rack(w, L, D, H, color) {
  const chrome = mixRgb(color, [1, 1, 1], 0.2);
  const r = 0.013;
  const xEnd = L / 2 - 0.04;
  const footZ = Math.max(0.08, D / 2 - 0.02);
  for (const side of [-1, 1]) {
    const x = side * xEnd;
    rod(w, [x, 0.035, -footZ], [x, 0.035, footZ], r, chrome, { highlight: true });
    for (const end of [-1, 1]) ellipsoid(w, [x, 0.022, end * footZ], [0.022, 0.022, 0.022], CASTER, { perM2: DENSITY.detail });
    rod(w, [x, 0.035, 0], [x, H - 0.01, 0], r, chrome, { highlight: true });
  }
  const railY = H - 0.03;
  rod(w, [-xEnd, railY, 0], [xEnd, railY, 0], r, chrome, { highlight: true });
  const usable = 2 * xEnd - 0.1;
  const count = Math.max(1, Math.floor(usable / 0.085));
  const palette = pickPalette(w, 4);
  const width = Math.min(D * 0.85, 0.46);
  for (let k = 0; k < count; k++) {
    const x = -usable / 2 + ((k + 0.5) * usable) / count + (w.rand() - 0.5) * 0.015;
    const long = w.rand() < 0.35;
    const length = Math.min(H - 0.25, long ? 0.95 + w.rand() * 0.2 : 0.58 + w.rand() * 0.2);
    garment(w, x, railY - 0.04, width * (long ? 1 : 0.92), length, pick(w, palette));
  }
}

/** Display table: top, legs and folded stacks laid out on a loose grid. */
function table(w, L, D, H, color) {
  const top = Math.min(0.045, H * 0.08);
  box(w, 0, H - top, 0, L, top, D, { perM2: DENSITY.frame, color, faces: SIDES, edge: 0.9 });
  const legColor = scaleRgb(color, 0.72);
  const inset = Math.min(0.08, L * 0.1, D * 0.15);
  for (const sx of [-1, 1]) {
    for (const sz of [-1, 1]) {
      const x = sx * (L / 2 - inset);
      const z = sz * (D / 2 - inset);
      rod(w, [x, 0, z], [x, H - top, z], 0.024, legColor);
    }
  }
  const palette = pickPalette(w, 4);
  const cols = Math.max(1, Math.floor((L - 0.08) / 0.36));
  const rows = D >= 0.7 ? 2 : 1;
  for (let r = 0; r < rows; r++) {
    for (let c = 0; c < cols; c++) {
      const skip = w.rand() < 0.18;
      const sw = Math.min(0.24 + w.rand() * 0.06, (L - 0.06) / cols - 0.04);
      const sd = Math.min(0.28, (D - 0.1) / rows - 0.05);
      const sh = 0.05 + w.rand() * 0.13;
      const stackColor = pick(w, palette);
      const jitter = (w.rand() - 0.5) * 0.04;
      if (skip || sw <= 0.02 || sd <= 0.02) continue;
      const cx = -L / 2 + ((c + 0.5) * L) / cols + jitter;
      const cz = -D / 2 + ((r + 0.5) * D) / rows;
      foldedStack(w, cx, H, cz, sw, sh, sd, stackColor, SIDES);
    }
  }
}

function handbag(w, cx, y, cz, width, accent) {
  const bw = width;
  const bh = width * 0.68;
  const bd = width * 0.36;
  // Contrast with the pedestal: a dark bag on a light block, a cream bag on a bold one.
  const leather = luminance(accent) > 0.45 ? rgb('#211f1f') : rgb('#ede1cc');
  const flap = scaleRgb(leather, 0.86);
  box(w, cx, y, cz, bw, bh, bd, {
    perM2: DENSITY.detail,
    color: leather,
    faces: SIDES,
    edge: 0.86,
    byFace: { front: { colorAt: (a, b, out) => setRgb(out, b > 0.62 ? flap : leather) } },
  });
  const r = bw * 0.3;
  const points = [];
  for (let i = 0; i <= 10; i++) {
    const t = (Math.PI * i) / 10;
    points.push([cx - Math.cos(t) * r, y + bh + Math.sin(t) * r * 0.9, cz]);
  }
  polyline(w, points, 0.008, HANDLE);
  ellipsoid(w, [cx, y + bh * 0.62, cz + bd / 2 + 0.006], [0.02, 0.013, 0.006], GOLD, { perM2: DENSITY.detail * 4 });
}

/** Promo pedestal: a bold colour block with a promo band, a stone lip and a featured bag. */
function pedestal(w, L, D, H, color) {
  const lip = Math.min(0.04, H * 0.06);
  const body = H - lip;
  const band = mixRgb(rgb('#f7f3ec'), color, 0.06);
  box(w, 0, 0, 0, L * 0.94, body, D * 0.94, {
    perM2: DENSITY.frame,
    color,
    faces: FACE.front | FACE.back | FACE.left | FACE.right,
    edge: 0.82,
    byFace: { front: { colorAt: (a, b, out) => setRgb(out, b > 0.66 && b < 0.8 ? band : color) } },
  });
  box(w, 0, body, 0, L, lip, D, { perM2: DENSITY.frame, color: MARBLE, faces: SIDES, noise: 0.05 });
  handbag(w, 0, H, 0, Math.min(0.42, L * 0.5, D * 0.9), color);
}

/** Display mannequin on a base and pole, wearing a dress or a coat. */
function mannequin(w, L, D, H, color) {
  const s = H / 1.8;
  const k = clamp(Math.min(L, D) / 0.5, 0.6, 1.4);
  const skin = color;
  disk(w, [0, 0.012, 0], Math.min(L, D) * 0.42, METAL, { perM2: DENSITY.frame });
  rod(w, [0, 0.02, -0.05 * k], [0, 0.62 * s, -0.05 * k], 0.011, scaleRgb(METAL, 1.8), { highlight: true });
  const outfit = pickPalette(w, 1)[0];
  const coat = w.rand() < 0.45;
  for (const side of [-1, 1]) {
    rod(w, [side * 0.075 * k, 0.07 * s, 0.01], [side * 0.08 * k, 0.62 * s, 0], 0.05 * k, skin);
    ellipsoid(w, [side * 0.075 * k, 0.035 * s, 0.035], [0.04 * k, 0.03 * s, 0.08 * k], skin, { perM2: DENSITY.detail });
  }
  const arm = (side, radius, armColor) =>
    polyline(w, [[side * 0.2 * k, 1.41 * s, 0], [side * 0.245 * k, 1.12 * s, 0.02], [side * 0.215 * k, 0.86 * s, 0.05]], radius, armColor);
  if (coat) {
    const placket = (around, up, out) => setRgb(out, outfit, Math.abs(around - 0.25) < 0.012 ? 0.7 : 1);
    tube(w, [0, 0.62 * s, 0], 0.23 * k, 0.18 * k, 0.8 * s, outfit, { perM2: DENSITY.frame, colorAt: placket });
    ellipsoid(w, [0, 1.43 * s, 0], [0.21 * k, 0.075 * s, 0.11 * k], outfit, { perM2: DENSITY.detail });
    for (const side of [-1, 1]) {
      arm(side, 0.04 * k, outfit);
      ellipsoid(w, [side * 0.215 * k, 0.82 * s, 0.06], [0.03 * k, 0.045 * s, 0.025 * k], skin, { perM2: DENSITY.detail });
    }
  } else {
    const pleats = (around, up, out) => setRgb(out, outfit, 0.92 + 0.08 * Math.cos(around * Math.PI * 2 * 14));
    tube(w, [0, 0.55 * s, 0], 0.25 * k, 0.13 * k, 0.45 * s, outfit, { perM2: DENSITY.frame, colorAt: pleats });
    tube(w, [0, 1.0 * s, 0], 0.13 * k, 0.155 * k, 0.4 * s, outfit, { perM2: DENSITY.frame });
    ellipsoid(w, [0, 1.43 * s, 0], [0.2 * k, 0.07 * s, 0.1 * k], skin, { perM2: DENSITY.detail });
    for (const side of [-1, 1]) arm(side, 0.034 * k, skin);
  }
  tube(w, [0, 1.48 * s, 0], 0.045 * k, 0.04 * k, 0.11 * s, skin, { perM2: DENSITY.detail });
  ellipsoid(w, [0, 1.66 * s, 0.005], [0.075 * k, 0.1 * s, 0.085 * k], skin, { perM2: DENSITY.detail });
}

const curtainQuaternion = new THREE.Quaternion();

/** A gathered curtain: a sheet whose depth follows a sine wave, shaded per fold. */
function curtain(w, x0, width, top, z, color) {
  const folds = Math.max(3, Math.round(width / 0.13));
  const amplitude = 0.03;
  const spacing = w.spacing(DENSITY.detail * 0.75);
  const height = top - 0.05;
  const columns = Math.max(6, Math.round((width * 1.3) / spacing)); // gathered fabric is longer than its span
  const rows = Math.max(4, Math.round(height / spacing));
  const sigmaX = ((width * 1.3) / columns) * 0.62;
  const sigmaY = (height / rows) * 0.62;
  const wave = (amplitude * folds * Math.PI * 2) / width;
  for (let j = 0; j < rows; j++) {
    for (let i = 0; i < columns; i++) {
      const a = (i + 0.5) / columns;
      const b = (j + 0.5 + (w.rand() - 0.5) * 0.3) / rows;
      const phase = a * folds * Math.PI * 2;
      const n = orientDisc(1, 0, Math.cos(phase) * wave, 0, 1, 0, curtainQuaternion);
      const k = w.shadeLocal(n.x, n.y, n.z) * (0.9 + 0.1 * Math.sin(phase)) * (1 + (w.rand() - 0.5) * 0.05);
      w.emit(x0 + a * width, 0.05 + b * height, z + Math.sin(phase) * amplitude, sigmaX, sigmaY, 0.006, curtainQuaternion, 1, color[0] * k, color[1] * k, color[2] * k);
    }
  }
}

/** Curtained fitting booth: three panels, mirror, bench, rod and curtain. */
function fittingRoom(w, L, D, H, color) {
  const panel = mixRgb(color, rgb('#f0ebe3'), 0.72);
  const trim = scaleRgb(color, 0.82);
  const chrome = rgb('#c7ccd3');
  const mirror = { x0: -Math.min(0.28, L * 0.2), x1: Math.min(0.28, L * 0.2), y0: 0.35, y1: Math.min(1.95, H - 0.3) };
  const inMirror = (x, y, pad) => x > mirror.x0 - pad && x < mirror.x1 + pad && y > mirror.y0 - pad && y < mirror.y1 + pad;
  // Back panel with the mirror cut out, so the two never overlap in the sort.
  rect(w, [-L / 2, 0, -D / 2], [L, 0, 0], [0, H, 0], {
    perM2: DENSITY.panel,
    colorAt: (a, b, out) => (inMirror(-L / 2 + a * L, b * H, 0.035) ? null : setRgb(out, panel)),
  });
  const glass = rgb('#a9bcc8');
  const frame = rgb('#3a3530');
  const mw = mirror.x1 - mirror.x0 + 0.06;
  const mh = mirror.y1 - mirror.y0 + 0.06;
  rect(w, [mirror.x0 - 0.03, mirror.y0 - 0.03, -D / 2 + 0.004], [mw, 0, 0], [0, mh, 0], {
    perM2: DENSITY.detail,
    colorAt: (a, b, out) => {
      const x = mirror.x0 - 0.03 + a * mw;
      const y = mirror.y0 - 0.03 + b * mh;
      return inMirror(x, y, -0.005) ? setRgb(out, glass, 0.85 + 0.25 * b) : setRgb(out, frame);
    },
  });
  rect(w, [-L / 2, 0, D / 2], [0, 0, -D], [0, H, 0], { perM2: DENSITY.panel, color: panel });
  rect(w, [L / 2, 0, -D / 2], [0, 0, D], [0, H, 0], { perM2: DENSITY.panel, color: panel });
  box(w, 0, H - 0.1, D / 2 - 0.025, L, 0.1, 0.05, { perM2: DENSITY.frame, color: trim, faces: FACE.front | FACE.top | FACE.back });
  for (const side of [-1, 1]) {
    box(w, side * (L / 2 - 0.02), 0, D / 2 - 0.02, 0.04, H - 0.1, 0.04, { perM2: DENSITY.frame, color: trim, faces: FACE.front | FACE.left | FACE.right });
  }
  const rodY = H - 0.16;
  rod(w, [-L / 2 + 0.03, rodY, D / 2 - 0.07], [L / 2 - 0.03, rodY, D / 2 - 0.07], 0.011, chrome, { highlight: true });
  curtain(w, -L / 2 + 0.05, (L - 0.1) * 0.66, rodY - 0.02, D / 2 - 0.08, color);
  box(w, L / 2 - 0.2, 0, -0.05, 0.3, 0.44, Math.min(0.8, D * 0.55), { perM2: DENSITY.frame, color: BENCH, faces: SIDES, edge: 0.85 });
}

function posScreen(w, center, width, height, tilt) {
  // Faces the staff side (local -z), leaning back by `tilt` radians.
  const u = [-width, 0, 0];
  const v = [0, Math.cos(tilt) * height, Math.sin(tilt) * height];
  const p = [center[0] + width / 2, center[1] - v[1] / 2, center[2] - v[2] / 2];
  const bezel = rgb('#121417');
  const backdrop = rgb('#16324a');
  const header = rgb('#2bb3a3');
  const sidebar = rgb('#d9e4ea');
  const tiles = ['#7cc4e8', '#f2c46d', '#9fd8b4', '#e9a3a3', '#b9b4f0', '#8fd3d1'].map(rgb);
  rect(w, p, u, v, {
    perM2: DENSITY.detail * 6,
    noise: 0.02,
    jitter: 0.1,
    colorAt: (a, b, out) => {
      if (a < 0.06 || a > 0.94 || b < 0.09 || b > 0.91) return setRgb(out, bezel);
      const sa = (a - 0.06) / 0.88;
      const sb = (b - 0.09) / 0.82;
      if (sb > 0.82) return setRgb(out, header);
      if (sa > 0.68) return setRgb(out, sidebar, sb < 0.2 ? 0.75 : 1);
      const col = Math.floor(sa / 0.34);
      const row = Math.floor(sb / 0.275);
      const inset = (sa % 0.34) > 0.03 && (sa % 0.34) < 0.31 && (sb % 0.275) > 0.03 && (sb % 0.275) < 0.245;
      return inset ? setRgb(out, tiles[(row * 2 + col) % tiles.length]) : setRgb(out, backdrop);
    },
  });
  // Dark back plate 12 mm behind the display (opposite its normal (0, sin, -cos)).
  const back = [p[0], p[1] - Math.sin(tilt) * 0.012, p[2] + Math.cos(tilt) * 0.012];
  rect(w, back, u, v, { perM2: DENSITY.detail, color: bezel });
}

function carrierBag(w, x, y, z) {
  box(w, x, y, z, 0.2, 0.26, 0.08, { perM2: DENSITY.detail, color: KRAFT, faces: SIDES, edge: 0.85 });
  const points = [];
  for (let i = 0; i <= 8; i++) {
    const t = (Math.PI * i) / 8;
    points.push([x - Math.cos(t) * 0.05, y + 0.26 + Math.sin(t) * 0.06, z]);
  }
  polyline(w, points, 0.005, scaleRgb(KRAFT, 0.6));
}

/** Cash wrap: counter with panel grooves, stone top, POS screen, card reader and bags. */
function register(w, L, D, H, color) {
  const topT = 0.04;
  const counterH = H - topT;
  const groove = scaleRgb(color, 0.72);
  box(w, 0, 0, 0, L, counterH, D, {
    perM2: DENSITY.frame,
    color,
    faces: FACE.front | FACE.back | FACE.left | FACE.right,
    edge: 0.86,
    byFace: { front: { colorAt: (a, b, out, i) => setRgb(out, i % 7 === 0 ? groove : color) } },
  });
  box(w, 0, counterH, 0, L + 0.05, topT, D + 0.05, { perM2: DENSITY.frame, color: STONE, faces: SIDES, noise: 0.06 });
  const px = L * 0.18;
  const pz = -D * 0.1;
  box(w, px, H, pz, 0.14, 0.012, 0.12, { perM2: DENSITY.detail, color: DARK, faces: SIDES });
  rod(w, [px, H, pz], [px, H + 0.17, pz + 0.02], 0.014, DARK);
  posScreen(w, [px, H + 0.2, pz + 0.03], 0.36, 0.24, 0.26);
  box(w, L * 0.34, H, -D * 0.18, 0.08, 0.05, 0.14, { perM2: DENSITY.detail, color: DARK, faces: SIDES });
  for (let k = 0; k < 2; k++) carrierBag(w, -L * 0.38 + k * 0.13, H, -0.02 + k * 0.05);
}

function genericBox(w, L, D, H, color) {
  box(w, 0, 0, 0, L, H, D, { perM2: DENSITY.frame, color, faces: SIDES, edge: 0.84 });
}

const BUILDERS = { shelving, rack, table, pedestal, mannequin, 'fitting-room': fittingRoom, register, box: genericBox };

function buildFixture(w, item, room) {
  let kind = fixtureKind(item.type);
  const { turns, length, depth } = orient(item, room, kind);
  const height = item.dimensions.height;
  const min = MIN_SIZE[kind];
  if (min && (length < min[0] || depth < min[1] || height < min[2])) kind = 'box';
  w.setFrame(item.position.x, item.position.y, item.position.z, turns);
  w.reseed(hashString(`${kind}:${item.id}`));
  BUILDERS[kind](w, length, depth, height, hexToRgb(item.color));
}

// --- Scene assembly -----------------------------------------------------------

function emitBoutique(writers, items, room, shadows) {
  buildFloor(writers.main, room, shadows);
  for (const part of ['back', 'left', 'right']) buildWall(writers[part], part, room);
  for (const item of items) buildFixture(writers.main, item, room);
  return Object.fromEntries(PARTS.map((part) => [part, writers[part].count]));
}

function makeWriters(packed, origin, density) {
  return Object.fromEntries(PARTS.map((part) => [part, new SplatWriter({ packedSplats: packed?.[part] ?? null, origin, density })]));
}

/**
 * Build one boutique scene.
 * @param manifest  floorproof.manifest.v1 object
 * @param room      room shell from geometry.roomOf()
 * @param origin    {x, y, z} the SplatMeshes will be placed at
 * @param quality   "standard" | "high"
 * @returns {{ main: PackedSplats, walls: Array, count: number, density: number }}
 */
export function buildBoutique({ manifest, room, origin, quality = 'standard' }) {
  const items = manifest?.items ?? [];
  const shadows = new ShadowField(items);
  const cap = SPLAT_CAP[quality] ?? SPLAT_CAP.standard;
  // Dry runs count splats without allocating; the density is then scaled so
  // that large imports stay within the per-scene budget.
  let density = QUALITY_DENSITY[quality] ?? 1;
  let counts;
  for (let attempt = 0; ; attempt++) {
    counts = emitBoutique(makeWriters(null, origin, density), items, room, shadows);
    const total = PARTS.reduce((sum, part) => sum + counts[part], 0);
    if (total <= cap || attempt === 4) break;
    density *= (cap / total) * 0.96;
  }
  const packed = {};
  for (const part of PARTS) {
    packed[part] = new PackedSplats();
    packed[part].ensureSplats(Math.max(1, counts[part]));
  }
  const written = emitBoutique(makeWriters(packed, origin, density), items, room, shadows);
  const walls = ['back', 'left', 'right']
    .filter((part) => written[part] > 0)
    .map((part) => {
      const { normal, offset } = wallSpec(part, room);
      return { part, packedSplats: packed[part], normal, offset };
    });
  return {
    main: packed.main,
    walls,
    count: PARTS.reduce((sum, part) => sum + written[part], 0),
    density,
  };
}
