// Finding markers drawn with plain three.js over both halves of the reveal:
// missing = outline at the planned spot, added = outline at the observed spot,
// moved = dashed ghost at the planned spot, outline at the observed spot and a
// floor arrow between them. Depth testing is off so markers stay visible over
// the splats on either side of the divider.
import * as THREE from 'three';
import { ACCEPTED_COLOR, KIND_COLOR } from '../format.js';
import { anchorItem, findingFocus, footprint } from '../geometry.js';

const HIT_MATERIAL = new THREE.MeshBasicMaterial({ visible: false });
const ACCEPTED = new THREE.Color(ACCEPTED_COLOR);
const PULSE_MS = 1400;

function overlayMaterial(Material, params) {
  return new Material({ transparent: true, depthTest: false, depthWrite: false, ...params });
}

/** A flat arrow on the floor from one footprint centre to another. */
function floorArrow(from, to, material) {
  const a = from.position;
  const b = to.position;
  const dx = b.x - a.x;
  const dz = b.z - a.z;
  const length = Math.hypot(dx, dz);
  const ux = dx / length;
  const uz = dz / length;
  const head = Math.min(0.3, length * 0.4);
  const half = 0.035;
  const headHalf = 0.12;
  const shape = new THREE.Shape();
  shape.moveTo(0, -half);
  shape.lineTo(length - head, -half);
  shape.lineTo(length - head, -headHalf);
  shape.lineTo(length, 0);
  shape.lineTo(length - head, headHalf);
  shape.lineTo(length - head, half);
  shape.lineTo(0, half);
  shape.closePath();
  const geometry = new THREE.ShapeGeometry(shape);
  // Map the 2D shape (s along the arrow, t across it) onto the floor plane.
  const position = geometry.getAttribute('position');
  const y = Math.max(a.y, b.y) + 0.02;
  for (let i = 0; i < position.count; i++) {
    const s = position.getX(i);
    const t = position.getY(i);
    position.setXYZ(i, a.x + ux * s - uz * t, y, a.z + uz * s + ux * t);
  }
  position.needsUpdate = true;
  geometry.computeBoundingSphere();
  return new THREE.Mesh(geometry, material);
}

export class FindingOverlay {
  constructor(scene, findings) {
    this.group = new THREE.Group();
    this.group.name = 'finding-overlay';
    scene.add(this.group);
    this.entries = new Map();
    this.hitTargets = [];
    this.selectedId = null;
    this.reducedMotion = false;
    for (const finding of findings) {
      const entry = this.#build(finding);
      this.entries.set(finding.id, entry);
      this.group.add(entry.group);
      this.hitTargets.push(...entry.hits);
    }
  }

  #build(finding) {
    const color = new THREE.Color(KIND_COLOR[finding.kind] ?? '#ffffff');
    const group = new THREE.Group();
    const materials = [];
    const track = (material, opacity) => {
      materials.push({ material, opacity });
      return material;
    };
    const hits = [];

    const addFixture = (item, dashed, fillOpacity) => {
      const f = footprint(item);
      const outline = new THREE.LineSegments(
        new THREE.EdgesGeometry(new THREE.BoxGeometry(f.width, f.height, f.depth)),
        dashed
          ? track(overlayMaterial(THREE.LineDashedMaterial, { color, dashSize: 0.14, gapSize: 0.09 }), 0.85)
          : track(overlayMaterial(THREE.LineBasicMaterial, { color }), 1),
      );
      outline.position.set(f.cx, f.y0 + f.height / 2, f.cz);
      if (dashed) outline.computeLineDistances();
      group.add(outline);

      const pad = new THREE.Mesh(
        new THREE.PlaneGeometry(f.width + 0.12, f.depth + 0.12),
        track(overlayMaterial(THREE.MeshBasicMaterial, { color, side: THREE.DoubleSide }), fillOpacity),
      );
      pad.rotation.x = -Math.PI / 2;
      pad.position.set(f.cx, f.y0 + 0.01, f.cz);
      group.add(pad);

      const hit = new THREE.Mesh(new THREE.BoxGeometry(f.width + 0.1, f.height + 0.1, f.depth + 0.1), HIT_MATERIAL);
      hit.position.copy(outline.position);
      hit.userData.findingId = finding.id;
      group.add(hit);
      hits.push(hit);
    };

    if (finding.kind === 'moved') {
      addFixture(finding.planned, true, 0.1);
      addFixture(finding.observed, false, 0.2);
      group.add(floorArrow(finding.planned, finding.observed, track(overlayMaterial(THREE.MeshBasicMaterial, { color, side: THREE.DoubleSide }), 0.95)));
    } else {
      addFixture(anchorItem(finding), finding.kind === 'missing', 0.2);
    }

    // Pulsing ring around the selected fixture.
    const f = footprint(anchorItem(finding));
    const radius = Math.hypot(f.width, f.depth) / 2 + 0.15;
    const ring = new THREE.Mesh(
      new THREE.RingGeometry(radius, radius + 0.05, 64),
      track(overlayMaterial(THREE.MeshBasicMaterial, { color, side: THREE.DoubleSide }), 0.9),
    );
    ring.rotation.x = -Math.PI / 2;
    ring.position.set(f.cx, f.y0 + 0.015, f.cz);
    ring.visible = false;
    group.add(ring);

    return { finding, group, materials, hits, ring, color, focus: findingFocus(finding) };
  }

  /** Restyle markers for the current selection and decisions. */
  setState(selectedId, decisions) {
    this.selectedId = selectedId;
    for (const [id, entry] of this.entries) {
      const accepted = decisions?.[id]?.status === 'accepted';
      const selected = id === selectedId;
      const strength = selected ? 1 : accepted ? 0.35 : 0.7;
      const color = accepted ? ACCEPTED : entry.color;
      for (const { material, opacity } of entry.materials) {
        material.opacity = opacity * strength;
        material.color.copy(color);
      }
      entry.ring.visible = selected;
      entry.ring.scale.setScalar(1);
      // With depth testing off, draw order decides what sits on top.
      const order = selected ? 3 : accepted ? 1 : 2;
      entry.group.traverse((node) => {
        node.renderOrder = order;
      });
    }
  }

  /** Animate the selection pulse. */
  update(time) {
    const entry = this.selectedId ? this.entries.get(this.selectedId) : null;
    if (!entry || this.reducedMotion) return;
    const t = (time % PULSE_MS) / PULSE_MS;
    entry.ring.scale.setScalar(1 + t * 0.35);
    entry.ring.material.opacity = 0.9 * (1 - t);
  }

  focusOf(id) {
    return this.entries.get(id)?.focus ?? null;
  }

  /** The finding under a ray, if any. */
  pick(raycaster) {
    const hit = raycaster.intersectObjects(this.hitTargets, false)[0];
    return hit ? hit.object.userData.findingId : null;
  }

  dispose() {
    this.group.traverse((node) => {
      node.geometry?.dispose();
      if (node.material && node.material !== HIT_MATERIAL) node.material.dispose();
    });
    this.group.removeFromParent();
  }
}
