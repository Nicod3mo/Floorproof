// Top-down plan: the fallback when WebGL2 or Spark is unavailable, and an
// alternative view via #view-toggle. Plan coordinates are manifest metres:
// SVG x = world x, SVG y = world z (so the back wall, z = 0, is at the top).
// Planned footprints are dashed outlines, observed footprints are filled, and
// each finding is highlighted in its kind colour.
import { el, svgEl } from './dom.js';
import { findingSummary, metres } from './format.js';
import { footprint, roomOf, sceneBounds } from './geometry.js';

const HEX_COLOR = /^#[0-9a-f]{6}$/i;
const safeColor = (value) => (HEX_COLOR.test(String(value)) ? value : '#9aa5b1');
const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v));

function gridStep(span) {
  const steps = [0.5, 1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000];
  return steps.find((step) => step >= span / 14) ?? 10_000;
}

function legendItem(className, text) {
  return el('li', {}, el('span', { class: `legend-swatch ${className}`, 'aria-hidden': 'true' }), text);
}

export class TopDown {
  constructor({ host, review, findings, label, onSelect }) {
    this.host = host;
    this.label = label;
    this.findings = findings;
    this.onSelect = onSelect ?? (() => {});
    this.selectedId = null;
    this.active = false;
    this.groups = new Map();
    this.build(review);
    this.resizeObserver = new ResizeObserver(() => this.positionLabel());
    this.resizeObserver.observe(host);
  }

  build({ planned, observed }) {
    const bounds = sceneBounds(planned, observed);
    const room = roomOf(planned, bounds);
    const minX = Math.min(bounds.x0, room.x0);
    const maxX = Math.max(bounds.x1, room.x1);
    const minZ = Math.min(bounds.z0, room.z0);
    const maxZ = Math.max(bounds.z1, room.z1);
    const span = Math.max(maxX - minX, maxZ - minZ, 1);
    const margin = span * 0.06;
    this.unit = span / 60; // base size for text and markers, in metres
    const viewBox = [minX - margin, minZ - margin, maxX - minX + 2 * margin, maxZ - minZ + 2 * margin];

    const svg = svgEl('svg', {
      class: 'plan',
      viewBox: viewBox.map((v) => v.toFixed(3)).join(' '),
      preserveAspectRatio: 'xMidYMid meet',
      role: 'img',
      'aria-label': `Top-down plan: ${planned.items.length} planned fixtures as dashed outlines, ${observed.items.length} observed fixtures filled, ${this.findings.length} findings highlighted.`,
    });

    svg.append(svgEl('rect', { class: 'plan-floor', x: room.x0, y: room.z0, width: room.x1 - room.x0, height: room.z1 - room.z0 }));
    const grid = svgEl('g', { class: 'plan-grid' });
    const step = gridStep(span);
    for (let x = Math.ceil(room.x0 / step) * step; x <= room.x1 + 1e-9; x += step) {
      grid.append(svgEl('line', { x1: x, y1: room.z0, x2: x, y2: room.z1 }));
    }
    for (let z = Math.ceil(room.z0 / step) * step; z <= room.z1 + 1e-9; z += step) {
      grid.append(svgEl('line', { x1: room.x0, y1: z, x2: room.x1, y2: z }));
    }
    svg.append(grid);
    svg.append(
      svgEl('polyline', {
        class: 'plan-wall',
        fill: 'none',
        points: `${room.x0},${room.z1} ${room.x0},${room.z0} ${room.x1},${room.z0} ${room.x1},${room.z1}`,
      }),
      svgEl('line', { class: 'plan-front', x1: room.x0, y1: room.z1, x2: room.x1, y2: room.z1 }),
    );

    // Observed fills below, planned dashed outlines above, so both stay visible.
    const observedLayer = svgEl('g', { class: 'plan-observed-layer' });
    for (const item of observed.items) {
      const f = footprint(item);
      observedLayer.append(svgEl('rect', { class: 'plan-observed', x: f.x0, y: f.z0, width: f.width, height: f.depth, fill: safeColor(item.color) }));
    }
    const plannedLayer = svgEl('g', { class: 'plan-planned-layer' });
    for (const item of planned.items) {
      const f = footprint(item);
      plannedLayer.append(svgEl('rect', { class: 'plan-planned', x: f.x0, y: f.z0, width: f.width, height: f.depth, stroke: safeColor(item.color) }));
    }
    svg.append(observedLayer, plannedLayer);

    this.findingLayer = svgEl('g', { class: 'plan-findings' });
    for (const finding of this.findings) this.findingLayer.append(this.findingShape(finding));
    svg.append(this.findingLayer);

    const labels = svgEl('g', { class: 'plan-labels', 'aria-hidden': 'true' });
    const labelled = new Set();
    for (const item of observed.items) {
      labels.append(this.fixtureLabel(item));
      labelled.add(item.id);
    }
    for (const item of planned.items) if (!labelled.has(item.id)) labels.append(this.fixtureLabel(item));
    svg.append(labels, this.scaleBar(viewBox, step));

    this.svg = svg;
    const legend = el(
      'ul',
      { class: 'plan-legend', 'aria-label': 'Legend' },
      legendItem('legend-swatch--planned', 'Planned (dashed)'),
      legendItem('legend-swatch--observed', 'Observed (filled)'),
      legendItem('legend-swatch--missing', 'Missing'),
      legendItem('legend-swatch--added', 'Added'),
      legendItem('legend-swatch--moved', 'Moved'),
    );
    this.host.replaceChildren(svg, legend);
  }

  findingShape(finding) {
    const group = svgEl('g', { class: `plan-finding plan-finding--${finding.kind}`, 'data-finding-id': finding.id });
    group.append(svgEl('title', {}, findingSummary(finding)));
    const pad = this.unit * 0.6;
    const outline = (item, className) => {
      const f = footprint(item);
      return svgEl('rect', { class: className, x: f.x0 - pad, y: f.z0 - pad, width: f.width + 2 * pad, height: f.depth + 2 * pad, rx: pad * 0.6 });
    };
    const anchorItem = finding.kind === 'missing' ? finding.planned : finding.observed;
    if (finding.kind === 'missing') {
      const f = footprint(finding.planned);
      group.append(
        outline(finding.planned, 'shape shape--dashed'),
        svgEl('line', { class: 'cross', x1: f.x0, y1: f.z0, x2: f.x1, y2: f.z1 }),
        svgEl('line', { class: 'cross', x1: f.x1, y1: f.z0, x2: f.x0, y2: f.z1 }),
      );
    } else if (finding.kind === 'added') {
      group.append(outline(finding.observed, 'shape'));
    } else {
      group.append(outline(finding.planned, 'ghost'), outline(finding.observed, 'shape'));
      const a = finding.planned.position;
      const b = finding.observed.position;
      const length = Math.hypot(b.x - a.x, b.z - a.z);
      if (length > 1e-6) {
        const ux = (b.x - a.x) / length;
        const uz = (b.z - a.z) / length;
        const head = Math.min(this.unit * 2.2, length * 0.4);
        const half = head * 0.55;
        const baseX = b.x - ux * head;
        const baseZ = b.z - uz * head;
        group.append(
          svgEl('line', { class: 'arrow', x1: a.x, y1: a.z, x2: b.x - ux * head * 0.8, y2: b.z - uz * head * 0.8 }),
          svgEl('polygon', {
            class: 'arrow-head',
            points: `${b.x},${b.z} ${baseX - uz * half},${baseZ + ux * half} ${baseX + uz * half},${baseZ - ux * half}`,
          }),
          svgEl(
            'text',
            {
              class: 'distance',
              x: (a.x + b.x) / 2 - uz * this.unit * 1.6,
              y: (a.z + b.z) / 2 + ux * this.unit * 1.6,
              'font-size': (this.unit * 1.25).toFixed(3),
            },
            metres(finding.displacement_m),
          ),
        );
      }
    }
    group.addEventListener('click', () => this.onSelect(finding.id));
    const f = footprint(anchorItem);
    this.groups.set(finding.id, { element: group, anchor: { x: f.cx, z: f.z0 - pad } });
    return group;
  }

  fixtureLabel(item) {
    const f = footprint(item);
    const text = String(item.id);
    const vertical = f.depth > f.width * 1.4;
    const size = clamp(Math.max(f.width, f.depth) / (0.62 * text.length + 1), this.unit * 0.85, this.unit * 1.5);
    return svgEl(
      'text',
      {
        class: 'plan-label',
        x: f.cx,
        y: f.cz,
        'font-size': size.toFixed(3),
        transform: vertical ? `rotate(-90 ${f.cx} ${f.cz})` : undefined,
      },
      text,
    );
  }

  scaleBar(viewBox, step) {
    const [vx, vy, vw, vh] = viewBox;
    const x = vx + vw * 0.03;
    const y = vy + vh - vh * 0.035;
    const tick = this.unit * 0.5;
    return svgEl(
      'g',
      { class: 'plan-scale', 'aria-hidden': 'true' },
      svgEl('path', { d: `M${x},${y - tick} V${y} H${x + step} V${y - tick}`, fill: 'none' }),
      svgEl('text', { x: x + step + this.unit * 0.8, y, 'font-size': (this.unit * 1.1).toFixed(3) }, `${step} m  ·  x →  z ↓`),
    );
  }

  select(id) {
    this.selectedId = id;
    for (const [findingId, entry] of this.groups) entry.element.classList.toggle('is-selected', findingId === id);
    const entry = this.groups.get(id);
    if (entry) this.findingLayer.append(entry.element); // draw the selection on top
    this.positionLabel();
  }

  setDecisions(decisions) {
    for (const [id, entry] of this.groups) entry.element.classList.toggle('is-accepted', decisions?.[id]?.status === 'accepted');
  }

  setActive(active) {
    this.active = active;
    if (active) this.positionLabel();
  }

  /** Anchor the shared selection label above the selected fixture. */
  positionLabel() {
    if (!this.active || !this.selectedId || !this.label || this.label.hidden) return;
    const entry = this.groups.get(this.selectedId);
    const matrix = this.svg.getScreenCTM();
    if (!entry || !matrix) return;
    const point = new DOMPoint(entry.anchor.x, entry.anchor.z).matrixTransform(matrix);
    const container = (this.label.offsetParent ?? this.host).getBoundingClientRect();
    this.label.classList.add('is-anchored');
    this.label.classList.remove('is-offscreen');
    this.label.style.left = `${clamp(point.x - container.left, 16, container.width - 16).toFixed(1)}px`;
    this.label.style.top = `${clamp(point.y - container.top, 48, container.height).toFixed(1)}px`;
  }

  dispose() {
    this.resizeObserver.disconnect();
    this.host.replaceChildren();
  }
}
