// Manifest geometry shared by the 3D gallery and the top-down plan.
// Frame: right-handed, y up, metres; the floor is the x–z plane; an item's
// position is the centre of its footprint at its base.

export function footprint(item) {
  const { x, y, z } = item.position;
  const { width, depth, height } = item.dimensions;
  return {
    x0: x - width / 2,
    x1: x + width / 2,
    z0: z - depth / 2,
    z1: z + depth / 2,
    y0: y,
    y1: y + height,
    cx: x,
    cz: z,
    width,
    depth,
    height,
  };
}

/** Horizontal extent (and height) covering both manifests' rooms and items. */
export function sceneBounds(...manifests) {
  let x0 = Infinity;
  let x1 = -Infinity;
  let z0 = Infinity;
  let z1 = -Infinity;
  let height = 0;
  const include = (ax, bx, az, bz, top) => {
    x0 = Math.min(x0, ax);
    x1 = Math.max(x1, bx);
    z0 = Math.min(z0, az);
    z1 = Math.max(z1, bz);
    height = Math.max(height, top);
  };
  for (const manifest of manifests) {
    if (!manifest) continue;
    if (manifest.room) include(0, manifest.room.width, 0, manifest.room.depth, manifest.room.height);
    for (const item of manifest.items ?? []) {
      const f = footprint(item);
      include(f.x0, f.x1, f.z0, f.z1, f.y1);
    }
  }
  if (!Number.isFinite(x0)) return { x0: 0, x1: 10, z0: 0, z1: 8, height: 3 };
  return { x0, x1, z0, z1, height: Math.max(height, 2.4) };
}

/**
 * The room shell to draw for a manifest. `room` is display metadata anchored
 * at the frame origin (x 0..width, z 0..depth). Without it, a shell is derived
 * from the bounds of both manifests so the two scenes stay comparable.
 */
export function roomOf(manifest, bounds) {
  if (manifest?.room) {
    const { width, depth, height } = manifest.room;
    return { x0: 0, z0: 0, x1: width, z1: depth, height, derived: false };
  }
  const margin = 0.8;
  return {
    x0: bounds.x0 - margin,
    z0: bounds.z0 - margin,
    x1: bounds.x1 + margin,
    z1: bounds.z1 + margin,
    height: Math.min(Math.max(bounds.height + 0.6, 2.6), 6),
    derived: true,
  };
}

/** The item a finding is anchored to: where the fixture is now, or should be. */
export function anchorItem(finding) {
  return finding.kind === 'missing' ? finding.planned : finding.observed;
}

/** Box around every position involved in a finding, plus its label anchor. */
export function findingFocus(finding) {
  const items = [finding.planned, finding.observed].filter(Boolean);
  const box = { x0: Infinity, x1: -Infinity, y0: Infinity, y1: -Infinity, z0: Infinity, z1: -Infinity };
  for (const item of items) {
    const f = footprint(item);
    box.x0 = Math.min(box.x0, f.x0);
    box.x1 = Math.max(box.x1, f.x1);
    box.y0 = Math.min(box.y0, f.y0);
    box.y1 = Math.max(box.y1, f.y1);
    box.z0 = Math.min(box.z0, f.z0);
    box.z1 = Math.max(box.z1, f.z1);
  }
  const anchor = footprint(anchorItem(finding));
  return {
    box,
    center: { x: (box.x0 + box.x1) / 2, y: (box.y0 + box.y1) / 2, z: (box.z0 + box.z1) / 2 },
    anchor: { x: anchor.cx, y: anchor.y1 + 0.12, z: anchor.cz },
  };
}
