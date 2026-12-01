// Procedural Gaussian-splat primitives.
//
// Everything here follows Spark's procedural construction pattern: one
// PackedSplats and many pushSplat(center, scales, quaternion, opacity, color)
// calls that reuse the same THREE objects (Spark encodes the values into the
// packed array on every push). Surfaces are covered with flattened "disc"
// splats: the two in-plane scales follow the local sample spacing so that
// neighbouring Gaussians blend into a continuous surface, and the scale along
// the surface normal is tiny. A disc's orientation is the quaternion that maps
// the splat's local x/y onto the surface tangents and its thin local z axis
// onto the surface normal, the same convention Spark's constructSpherePoints
// helper uses. Rods are chains of splats elongated along the rod axis.
import * as THREE from 'three';

/** Gaussian standard deviation as a fraction of the sample spacing. */
const SIGMA = 0.62;
/** Default scale along a surface normal, in metres. */
export const THIN = 0.0035;

const AXIS_Y = new THREE.Vector3(0, 1, 0);
const AXIS_Z = new THREE.Vector3(0, 0, 1);

// --- Determinism ------------------------------------------------------------

/** FNV-1a hash of a string, used to seed per-fixture variation. */
export function hashString(text) {
  let hash = 0x811c9dc5;
  for (let i = 0; i < text.length; i++) {
    hash ^= text.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193);
  }
  return hash >>> 0;
}

/** Mulberry32: a small seedable PRNG returning floats in [0, 1). */
export function mulberry32(seed) {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

// --- Colour and baked lighting ------------------------------------------------

/** Parse "#rrggbb" into display-referred (sRGB) channels in [0, 1]. */
export function hexToRgb(hex) {
  const match = /^#?([0-9a-f]{6})$/i.exec(String(hex ?? '').trim());
  if (!match) return [0.6, 0.6, 0.6];
  const value = Number.parseInt(match[1], 16);
  return [((value >> 16) & 255) / 255, ((value >> 8) & 255) / 255, (value & 255) / 255];
}

export const mixRgb = (a, b, t) => [a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t, a[2] + (b[2] - a[2]) * t];
export const scaleRgb = (c, k) => [c[0] * k, c[1] * k, c[2] * k];
export const luminance = (c) => 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];

/** Copy a colour into a scratch array (used by per-sample colour callbacks). */
export function setRgb(out, c, k = 1) {
  out[0] = c[0] * k;
  out[1] = c[1] * k;
  out[2] = c[2] * k;
  return out;
}

// Splats carry no normals, so shading is baked into their colour: a soft
// half-Lambert key light from the front left, normalised so that an upward
// facing surface keeps its true colour.
const LIGHT = new THREE.Vector3(-0.35, 1, 0.55).normalize();
const halfLambert = (ndl) => 0.5 + 0.5 * (0.5 + 0.5 * ndl);
const TOP_LIGHT = halfLambert(LIGHT.y);

export function lightFactor(nx, ny, nz) {
  return halfLambert(nx * LIGHT.x + ny * LIGHT.y + nz * LIGHT.z) / TOP_LIGHT;
}

const clamp01 = (v) => (v < 0 ? 0 : v > 1 ? 1 : v);

// --- Orientation ----------------------------------------------------------------

const basisU = new THREE.Vector3();
const basisV = new THREE.Vector3();
const basisN = new THREE.Vector3();
const basisMatrix = new THREE.Matrix4();

/**
 * Orientation whose local x and y axes follow the (orthogonal) directions u
 * and v and whose thin local z axis is the normal u × v. Writes the quaternion
 * into `out` and returns the unit normal (a shared scratch vector).
 */
export function orientDisc(ux, uy, uz, vx, vy, vz, out) {
  basisU.set(ux, uy, uz).normalize();
  basisV.set(vx, vy, vz).normalize();
  basisN.crossVectors(basisU, basisV).normalize();
  basisMatrix.makeBasis(basisU, basisV, basisN);
  out.setFromRotationMatrix(basisMatrix);
  return basisN;
}

// --- Writer -------------------------------------------------------------------

/**
 * Emits splats into one PackedSplats (or only counts them when no PackedSplats
 * is given, which lets the builder size a scene before allocating it).
 *
 * Fixture builders work in a local frame: origin at the centre of the
 * footprint at its base, front facing +z. setFrame() places that frame in the
 * world with a translation and a whole number of quarter turns about +y.
 * Splat centres are stored relative to `origin` (the SplatMesh position) to
 * keep Spark's float16 centre encoding precise for large survey coordinates.
 */
export class SplatWriter {
  constructor({ packedSplats = null, origin = { x: 0, y: 0, z: 0 }, density = 1 } = {}) {
    this.packedSplats = packedSplats;
    this.origin = origin;
    this.density = density;
    this.count = 0;
    this.rand = mulberry32(1);
    // Reused for every pushSplat call.
    this.center = new THREE.Vector3();
    this.scales = new THREE.Vector3();
    this.quaternion = new THREE.Quaternion();
    this.color = new THREE.Color();
    this.frameQuaternion = new THREE.Quaternion();
    this.setFrame(0, 0, 0, 0);
  }

  reseed(seed) {
    this.rand = mulberry32(seed);
  }

  setFrame(x, y, z, quarterTurns = 0) {
    const turns = ((quarterTurns % 4) + 4) % 4;
    this.fx = x;
    this.fy = y;
    this.fz = z;
    this.cos = [1, 0, -1, 0][turns];
    this.sin = [0, 1, 0, -1][turns];
    this.frameQuaternion.setFromAxisAngle(AXIS_Y, (turns * Math.PI) / 2);
  }

  /** Sample spacing (metres) for a nominal density in splats per m². */
  spacing(perM2) {
    const nominal = Number.isFinite(perM2) && perM2 > 0 ? perM2 : 400;
    return 1 / Math.sqrt(Math.max(nominal * this.density, 1e-6));
  }

  /** Baked light factor for a normal given in the local frame. */
  shadeLocal(nx, ny, nz) {
    return lightFactor(nx * this.cos + nz * this.sin, ny, -nx * this.sin + nz * this.cos);
  }

  /** The world light direction expressed in the local frame. */
  localLight() {
    return [LIGHT.x * this.cos - LIGHT.z * this.sin, LIGHT.y, LIGHT.x * this.sin + LIGHT.z * this.cos];
  }

  /** Emit one splat. Position and orientation are in the local frame. */
  emit(x, y, z, sx, sy, sz, quaternion, opacity, r, g, b) {
    this.count += 1;
    if (!this.packedSplats) return;
    this.center.set(
      this.fx + x * this.cos + z * this.sin - this.origin.x,
      this.fy + y - this.origin.y,
      this.fz - x * this.sin + z * this.cos - this.origin.z,
    );
    this.scales.set(sx, sy, sz);
    this.quaternion.multiplyQuaternions(this.frameQuaternion, quaternion);
    // Spark stores display-referred (sRGB) colour and only linearises it when
    // rendering into a linear target, so write the channels directly instead
    // of letting THREE.Color convert them into its linear working space.
    this.color.r = clamp01(r);
    this.color.g = clamp01(g);
    this.color.b = clamp01(b);
    this.packedSplats.pushSplat(this.center, this.scales, this.quaternion, opacity, this.color);
  }
}

// --- Surface primitives -------------------------------------------------------

const rectQuaternion = new THREE.Quaternion();
const sampleRgb = [0, 0, 0];

/**
 * Cover the rectangle p + a·u + b·v (a, b in [0, 1]) with discs.
 * Options:
 *   perM2     nominal density (splats per m²)
 *   color     [r, g, b] in sRGB
 *   colorAt   (a, b, out, i, j) => rgb | null   per-sample colour; null skips
 *   aniso     > 1 stretches discs along u (wood grain, planks)
 *   shade     multiplier on the baked light factor
 *   edge      darkening factor on the outermost rows and columns
 *   noise     relative per-splat brightness jitter
 *   jitter    positional jitter as a fraction of the spacing
 *   thickness scale along the normal
 *   opacity
 */
export function rect(w, p, u, v, o) {
  const lu = Math.hypot(u[0], u[1], u[2]);
  const lv = Math.hypot(v[0], v[1], v[2]);
  if (!(lu > 1e-6 && lv > 1e-6)) return;
  const spacing = w.spacing(o.perM2);
  const stretch = Math.sqrt(o.aniso ?? 1);
  const nu = Math.max(1, Math.round(lu / (spacing * stretch)));
  const nv = Math.max(1, Math.round(lv / (spacing / stretch)));
  const normal = orientDisc(u[0], u[1], u[2], v[0], v[1], v[2], rectQuaternion);
  const shade = (o.shade ?? 1) * w.shadeLocal(normal.x, normal.y, normal.z);
  const sigmaU = (lu / nu) * SIGMA;
  const sigmaV = (lv / nv) * SIGMA;
  const thickness = o.thickness ?? THIN;
  const jitter = o.jitter ?? 0.3;
  const noise = o.noise ?? 0.035;
  const edge = o.edge ?? 1;
  const opacity = o.opacity ?? 1;
  for (let j = 0; j < nv; j++) {
    for (let i = 0; i < nu; i++) {
      // Always draw the same random numbers so counting and building passes
      // produce identical splat sequences.
      const a = (i + 0.5 + (w.rand() - 0.5) * jitter) / nu;
      const b = (j + 0.5 + (w.rand() - 0.5) * jitter) / nv;
      let k = shade * (1 + (w.rand() - 0.5) * 2 * noise);
      const c = o.colorAt ? o.colorAt(a, b, sampleRgb, i, j) : o.color;
      if (!c) continue;
      if (edge !== 1 && ((nu > 3 && (i === 0 || i === nu - 1)) || (nv > 3 && (j === 0 || j === nv - 1)))) k *= edge;
      w.emit(
        p[0] + a * u[0] + b * v[0],
        p[1] + a * u[1] + b * v[1],
        p[2] + a * u[2] + b * v[2],
        sigmaU,
        sigmaV,
        thickness,
        rectQuaternion,
        opacity,
        c[0] * k,
        c[1] * k,
        c[2] * k,
      );
    }
  }
}

export const FACE = Object.freeze({ top: 1, bottom: 2, front: 4, back: 8, left: 16, right: 32 });
/** Every face except the bottom (which rests on the floor). */
export const SIDES = FACE.top | FACE.front | FACE.back | FACE.left | FACE.right;

/**
 * Axis-aligned box in the local frame: footprint centre (cx, cz), base y0 and
 * size sx × sy × sz. `faces` is a FACE bitmask; `byFace` overrides options per
 * face, e.g. { front: { colorAt } }.
 */
export function box(w, cx, y0, cz, sx, sy, sz, o) {
  const faces = o.faces ?? SIDES;
  const x0 = cx - sx / 2;
  const x1 = cx + sx / 2;
  const z0 = cz - sz / 2;
  const z1 = cz + sz / 2;
  const y1 = y0 + sy;
  const face = (name) => (o.byFace?.[name] ? { ...o, ...o.byFace[name] } : o);
  if (faces & FACE.top) rect(w, [x0, y1, z1], [sx, 0, 0], [0, 0, -sz], face('top'));
  if (faces & FACE.bottom) rect(w, [x0, y0, z0], [sx, 0, 0], [0, 0, sz], face('bottom'));
  if (faces & FACE.front) rect(w, [x0, y0, z1], [sx, 0, 0], [0, sy, 0], face('front'));
  if (faces & FACE.back) rect(w, [x1, y0, z0], [-sx, 0, 0], [0, sy, 0], face('back'));
  if (faces & FACE.right) rect(w, [x1, y0, z1], [0, 0, -sz], [0, sy, 0], face('right'));
  if (faces & FACE.left) rect(w, [x0, y0, z0], [0, 0, sz], [0, sy, 0], face('left'));
}

const rodQuaternion = new THREE.Quaternion();
const rodDirection = new THREE.Vector3();

/**
 * A rod from a to b: a chain of splats elongated along the axis (the style of
 * Spark's constructAxes helper). `highlight` adds a thin bright streak on the
 * lit side so chrome reads as metal.
 */
export function rod(w, a, b, radius, color, o = {}) {
  const dx = b[0] - a[0];
  const dy = b[1] - a[1];
  const dz = b[2] - a[2];
  const length = Math.hypot(dx, dy, dz);
  if (!(length > 1e-6)) return;
  rodDirection.set(dx / length, dy / length, dz / length);
  rodQuaternion.setFromUnitVectors(AXIS_Z, rodDirection);
  // Segment length follows the radius, stretched when the budget lowers density.
  const segment = Math.min(0.12, Math.max(0.012, radius * 1.8)) / Math.sqrt(Math.min(1, w.density));
  const n = Math.max(1, Math.ceil(length / segment));
  const sigmaAxis = (length / n) * SIGMA;
  const sigmaRadius = radius * 0.85;
  const shade = (o.shade ?? 1) * 0.92;
  const opacity = o.opacity ?? 1;
  for (let i = 0; i < n; i++) {
    const t = (i + 0.5) / n;
    const k = shade * (1 + (w.rand() - 0.5) * 0.06);
    w.emit(a[0] + dx * t, a[1] + dy * t, a[2] + dz * t, sigmaRadius, sigmaRadius, sigmaAxis, rodQuaternion, opacity, color[0] * k, color[1] * k, color[2] * k);
  }
  if (!o.highlight) return;
  // Offset toward the light, perpendicular to the rod.
  const [lx, ly, lz] = w.localLight();
  const along = lx * rodDirection.x + ly * rodDirection.y + lz * rodDirection.z;
  let ox = lx - along * rodDirection.x;
  let oy = ly - along * rodDirection.y;
  let oz = lz - along * rodDirection.z;
  const len = Math.hypot(ox, oy, oz);
  if (len < 1e-3) return;
  const offset = (radius * 0.5) / len;
  ox *= offset;
  oy *= offset;
  oz *= offset;
  const bright = mixRgb(color, [1, 1, 1], 0.6);
  for (let i = 0; i < n; i++) {
    const t = (i + 0.5) / n;
    w.emit(a[0] + dx * t + ox, a[1] + dy * t + oy, a[2] + dz * t + oz, radius * 0.3, radius * 0.3, sigmaAxis, rodQuaternion, 0.85, bright[0], bright[1], bright[2]);
  }
}

/** Consecutive rods through a list of points (bent tubes, handles, arms). */
export function polyline(w, points, radius, color, o = {}) {
  for (let i = 0; i + 1 < points.length; i++) rod(w, points[i], points[i + 1], radius, color, o);
}

const upQuaternion = new THREE.Quaternion().setFromUnitVectors(AXIS_Z, AXIS_Y);

/** A flat, upward facing filled circle made of concentric rings of discs. */
export function disk(w, center, radius, color, o = {}) {
  const spacing = w.spacing(o.perM2);
  const rings = Math.max(1, Math.round(radius / spacing));
  const step = radius / rings;
  const shade = (o.shade ?? 1) * w.shadeLocal(0, 1, 0);
  const sigma = step * SIGMA;
  const k0 = shade * (1 + (w.rand() - 0.5) * 0.06);
  w.emit(center[0], center[1], center[2], sigma, sigma, THIN, upQuaternion, 1, color[0] * k0, color[1] * k0, color[2] * k0);
  for (let ring = 1; ring <= rings; ring++) {
    const r = (ring - 0.25) * step;
    const count = Math.max(6, Math.round((2 * Math.PI * r) / step));
    for (let s = 0; s < count; s++) {
      const angle = ((s + (ring % 2) * 0.5) / count) * Math.PI * 2;
      const k = shade * (1 + (w.rand() - 0.5) * 0.06);
      w.emit(center[0] + Math.cos(angle) * r, center[1], center[2] + Math.sin(angle) * r, sigma, sigma, THIN, upQuaternion, 1, color[0] * k, color[1] * k, color[2] * k);
    }
  }
}

const tubeQuaternion = new THREE.Quaternion();

/**
 * An open vertical frustum: radius r0 at the base, r1 at the top. Discs are
 * tangent to the surface, so tapering skirts and torsos shade correctly.
 * colorAt(around, up, out) receives the angle fraction and height fraction.
 */
export function tube(w, base, r0, r1, height, color, o = {}) {
  const spacing = w.spacing(o.perM2);
  const slant = Math.hypot(height, r1 - r0);
  const around = Math.max(8, Math.round((2 * Math.PI * Math.max(r0, r1)) / spacing));
  const rows = Math.max(1, Math.round(slant / spacing));
  const sigmaV = (slant / rows) * SIGMA;
  const dr = r1 - r0;
  for (let row = 0; row < rows; row++) {
    const t = (row + 0.5) / rows;
    const radius = r0 + dr * t;
    const sigmaU = Math.max((2 * Math.PI * radius) / around, 0.004) * SIGMA;
    for (let s = 0; s < around; s++) {
      const fraction = (s + (row % 2) * 0.5) / around;
      const angle = fraction * Math.PI * 2;
      const cos = Math.cos(angle);
      const sin = Math.sin(angle);
      // u: horizontal tangent, v: up the slanted surface; u × v points outward.
      const n = orientDisc(sin, 0, -cos, dr * cos, height, dr * sin, tubeQuaternion);
      let k = (o.shade ?? 1) * w.shadeLocal(n.x, n.y, n.z) * (1 + (w.rand() - 0.5) * 0.06);
      const c = o.colorAt ? o.colorAt(fraction, t, sampleRgb) : color;
      if (!c) continue;
      if (o.edge && (row === 0 || row === rows - 1)) k *= o.edge;
      w.emit(base[0] + cos * radius, base[1] + height * t, base[2] + sin * radius, sigmaU, sigmaV, THIN, tubeQuaternion, 1, c[0] * k, c[1] * k, c[2] * k);
    }
  }
}

const ellipsoidQuaternion = new THREE.Quaternion();
const ellipsoidNormal = new THREE.Vector3();
const GOLDEN_ANGLE = Math.PI * (3 - Math.sqrt(5));

/**
 * Ellipsoid surface from a Fibonacci lattice: heads, shoulders, casters.
 * Each disc faces the analytic surface normal.
 */
export function ellipsoid(w, center, radii, color, o = {}) {
  const [rx, ry, rz] = radii;
  // Knud Thomsen's approximation of the ellipsoid surface area.
  const p = 1.6075;
  const area = 4 * Math.PI * (((rx * ry) ** p + (rx * rz) ** p + (ry * rz) ** p) / 3) ** (1 / p);
  const spacing = w.spacing(o.perM2);
  const count = Math.max(6, Math.round(area / (spacing * spacing)));
  const sigma = Math.sqrt(area / count) * SIGMA;
  for (let i = 0; i < count; i++) {
    const y = 1 - (2 * (i + 0.5)) / count;
    const ring = Math.sqrt(Math.max(0, 1 - y * y));
    const phi = i * GOLDEN_ANGLE;
    const x = Math.cos(phi) * ring;
    const z = Math.sin(phi) * ring;
    ellipsoidNormal.set(x / rx, y / ry, z / rz).normalize();
    ellipsoidQuaternion.setFromUnitVectors(AXIS_Z, ellipsoidNormal);
    const k = (o.shade ?? 1) * w.shadeLocal(ellipsoidNormal.x, ellipsoidNormal.y, ellipsoidNormal.z) * (1 + (w.rand() - 0.5) * 0.06);
    w.emit(center[0] + x * rx, center[1] + y * ry, center[2] + z * rz, sigma, sigma, THIN, ellipsoidQuaternion, 1, color[0] * k, color[1] * k, color[2] * k);
  }
}
