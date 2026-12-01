// The 3D reveal gallery.
//
// One WebGLRenderer, one PerspectiveCamera and two scenes (planned and
// observed), each with its own SparkRenderer and procedurally built splat
// meshes. Every frame renders the planned scene left of the divider and the
// observed scene right of it with a scissor test. Both use the full-canvas
// viewport, so they share one projection and a physical change appears in
// place as the divider moves. A plain three.js overlay with finding markers is
// drawn last over the whole canvas.
import { SparkRenderer, SplatMesh } from '@sparkjsdev/spark';
import * as THREE from 'three';
import { OrbitControls } from 'three/addons/controls/OrbitControls.js';
import { el, prefersReducedMotion } from '../dom.js';
import { roomOf, sceneBounds } from '../geometry.js';
import { buildBoutique } from './boutique.js';
import { FindingOverlay } from './overlay.js';

const CLEAR_COLOR = 0x0b1016;
const FLY_MS = 900;
const SETTLE_FRAMES = 8;
const READY_TIMEOUT_MS = 60_000;
const MAX_PINS = 50;

const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v));
const easeInOutCubic = (t) => (t < 0.5 ? 4 * t * t * t : 1 - (-2 * t + 2) ** 3 / 2);

function boxCorners(x0, x1, y0, y1, z0, z1) {
  const corners = [];
  for (const x of [x0, x1]) for (const y of [y0, y1]) for (const z of [z0, z1]) corners.push(new THREE.Vector3(x, y, z));
  return corners;
}

const probe = new THREE.PerspectiveCamera();
const probePoint = new THREE.Vector3();

/**
 * Smallest distance along `direction` from `target` at which every point
 * projects inside ±margin in normalised device coordinates.
 */
function fitDistance(camera, target, direction, points, margin) {
  probe.fov = camera.fov;
  probe.aspect = camera.aspect;
  probe.near = camera.near;
  probe.far = camera.far;
  probe.updateProjectionMatrix();
  const fits = (distance) => {
    probe.position.copy(target).addScaledVector(direction, distance);
    probe.lookAt(target);
    probe.updateMatrixWorld(true);
    for (const point of points) {
      probePoint.copy(point).applyMatrix4(probe.matrixWorldInverse);
      if (probePoint.z > -probe.near) return false;
      probePoint.applyMatrix4(probe.projectionMatrix);
      if (Math.abs(probePoint.x) > margin || Math.abs(probePoint.y) > margin) return false;
    }
    return true;
  };
  let lo = 0.05;
  let hi = 8;
  while (!fits(hi) && hi < 20_000) hi *= 2;
  for (let i = 0; i < 40; i++) {
    const mid = (lo + hi) / 2;
    if (fits(mid)) hi = mid;
    else lo = mid;
  }
  return hi;
}

export async function createGallery(options) {
  const gallery = new Gallery(options);
  try {
    await gallery.init();
  } catch (error) {
    gallery.dispose();
    throw error;
  }
  return gallery;
}

class Gallery {
  /**
   * @param {object} o
   * @param {HTMLElement} o.host      container (#gallery); the canvas is inserted here
   * @param {HTMLElement} o.divider   draggable divider (#divider)
   * @param {HTMLInputElement} o.reveal  range input (#reveal, 0–100)
   * @param {HTMLElement} o.label     selection label (#selection-label)
   * @param {object} o.review         { planned, observed } manifests
   * @param {Array} o.findings        comparator findings
   * @param {string} o.quality        "standard" | "high"
   */
  constructor({ host, divider, reveal, label, review, findings, quality = 'standard', onSelect, onReady, onFailure }) {
    this.host = host;
    this.divider = divider;
    this.reveal = reveal;
    this.label = label;
    this.review = review;
    this.findings = findings;
    this.quality = quality;
    this.onSelect = onSelect ?? (() => {});
    this.onReady = onReady ?? (() => {});
    this.onFailure = onFailure ?? (() => {});
    this.revealPercent = Number(reveal?.value ?? 50);
    this.decisions = {};
    this.selectedId = null;
    this.labelAnchor = null;
    this.flight = null;
    this.arrivedFocus = '';
    this.settleFrames = 0;
    this.frames = 0;
    this.readyFrames = 0;
    this.ready = false;
    this.failed = false;
    this.active = false;
    this.homed = false;
    this.size = { width: 0, height: 0 };
    this.listeners = [];
    this.pins = new Map();
    this.projected = new THREE.Vector3();
  }

  async init() {
    const renderer = new THREE.WebGLRenderer({ antialias: false, powerPreference: 'high-performance' });
    this.renderer = renderer;
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, this.quality === 'high' ? 2 : 1.5));
    renderer.setClearColor(CLEAR_COLOR, 1);
    // The frame loop clears once and then draws each half under a scissor.
    renderer.autoClear = false;
    const canvas = renderer.domElement;
    canvas.className = 'gallery-canvas';
    canvas.setAttribute('role', 'img');
    canvas.setAttribute('aria-label', '3D gallery: the planned floor is drawn left of the divider and the observed floor right of it.');
    this.host.prepend(canvas);
    this.listen(canvas, 'webglcontextlost', (event) => {
      event.preventDefault();
      this.fail(new Error('The WebGL context was lost.'));
    });

    const { planned, observed } = this.review;
    this.bounds = sceneBounds(planned, observed);
    const b = this.bounds;
    // Splat meshes sit at a shared origin near the middle of the floor so that
    // splat centres stay small for Spark's float16 encoding.
    const origin = new THREE.Vector3(Math.round((b.x0 + b.x1) / 2), 0, Math.round((b.z0 + b.z1) / 2));
    this.camera = new THREE.PerspectiveCamera(40, 1, 0.05, 5000);
    this.plannedScene = this.createScene(planned, roomOf(planned, b), origin);
    this.observedScene = this.createScene(observed, roomOf(observed, b), origin);
    this.overlayScene = new THREE.Scene();
    this.overlay = new FindingOverlay(this.overlayScene, this.findings);
    this.overlay.reducedMotion = prefersReducedMotion();
    this.overlay.setState(null, this.decisions);

    const controls = new OrbitControls(this.camera, canvas);
    controls.enableDamping = true;
    controls.dampingFactor = 0.08;
    controls.screenSpacePanning = false; // pan across the floor plane
    controls.minDistance = 1.2;
    controls.maxPolarAngle = Math.PI * 0.48; // stay above the floor
    controls.addEventListener('change', () => this.clampTarget());
    this.controls = controls;

    this.host.dataset.flying = 'false';
    this.host.dataset.focus = '';
    this.host.dataset.splatsPlanned = String(this.plannedScene.count);
    this.host.dataset.splatsObserved = String(this.observedScene.count);
    this.bindInteraction(canvas);
    this.createPins();
    this.observeSize();
    this.setReveal(this.revealPercent);

    await Promise.all([...this.plannedScene.meshes, ...this.observedScene.meshes].map((mesh) => mesh.initialized));
    window.__galleryProbe = this; // TEMP perf probe
    this.startedAt = performance.now();
    this.setActive(true);
  }

  createScene(manifest, room, origin) {
    const scene = new THREE.Scene();
    // One SparkRenderer per scene: it sorts and draws that scene's splats when
    // the scene is rendered. Procedural PackedSplats have no LoD tree, so LoD
    // is off, which also avoids starting an idle LoD worker.
    const spark = new SparkRenderer({ renderer: this.renderer, enableLod: false });
    scene.add(spark);
    const built = buildBoutique({ manifest, room, origin, quality: this.quality });
    const main = new SplatMesh({ packedSplats: built.main });
    main.position.copy(origin);
    scene.add(main);
    const walls = built.walls.map((wall) => {
      const mesh = new SplatMesh({ packedSplats: wall.packedSplats });
      mesh.position.copy(origin);
      scene.add(mesh);
      return { mesh, normal: wall.normal, offset: wall.offset };
    });
    return { scene, spark, room, main, walls, meshes: [main, ...walls.map((wall) => wall.mesh)], count: built.count };
  }

  listen(target, type, handler, options) {
    target.addEventListener(type, handler, options);
    this.listeners.push([target, type, handler, options]);
  }

  // --- Input ------------------------------------------------------------------

  bindInteraction(canvas) {
    const raycaster = new THREE.Raycaster();
    const pointer = new THREE.Vector2();
    const pickAt = (event) => {
      const rect = canvas.getBoundingClientRect();
      pointer.set(((event.clientX - rect.left) / rect.width) * 2 - 1, -((event.clientY - rect.top) / rect.height) * 2 + 1);
      raycaster.setFromCamera(pointer, this.camera);
      return this.overlay.pick(raycaster);
    };
    let down = null;
    // Capture phase: runs before OrbitControls, so grabbing the view cancels a flight.
    this.listen(canvas, 'pointerdown', (event) => {
      this.cancelFlight();
      down = { x: event.clientX, y: event.clientY };
    }, { capture: true });
    this.listen(canvas, 'wheel', () => this.cancelFlight(), { capture: true, passive: true });
    this.listen(canvas, 'pointerup', (event) => {
      if (!down) return;
      const travelled = Math.hypot(event.clientX - down.x, event.clientY - down.y);
      down = null;
      if (travelled > 6) return; // a drag, not a click
      const id = pickAt(event);
      if (id) this.onSelect(id);
    });
    let hoverQueued = false;
    this.listen(canvas, 'pointermove', (event) => {
      if (event.buttons !== 0 || hoverQueued) return;
      hoverQueued = true;
      requestAnimationFrame(() => {
        hoverQueued = false;
        if (this.camera) canvas.style.cursor = pickAt(event) ? 'pointer' : '';
      });
    });

    let dragging = false;
    const dragTo = (clientX) => {
      const rect = this.host.getBoundingClientRect();
      this.setReveal(((clientX - rect.left) / rect.width) * 100);
    };
    this.listen(this.divider, 'pointerdown', (event) => {
      event.preventDefault();
      dragging = true;
      this.divider.setPointerCapture(event.pointerId);
      this.divider.classList.add('is-dragging');
      dragTo(event.clientX);
    });
    this.listen(this.divider, 'pointermove', (event) => {
      if (dragging) dragTo(event.clientX);
    });
    const stop = (event) => {
      if (!dragging) return;
      dragging = false;
      this.divider.classList.remove('is-dragging');
      if (this.divider.hasPointerCapture?.(event.pointerId)) this.divider.releasePointerCapture(event.pointerId);
    };
    this.listen(this.divider, 'pointerup', stop);
    this.listen(this.divider, 'pointercancel', stop);
    this.listen(this.reveal, 'input', () => this.setReveal(Number(this.reveal.value)));
  }

  setReveal(percent) {
    const value = clamp(Number.isFinite(percent) ? percent : 50, 0, 100);
    this.revealPercent = value;
    this.divider.style.left = `${value}%`;
    const rounded = Math.round(value);
    if (Number(this.reveal.value) !== rounded) this.reveal.value = String(rounded);
    this.reveal.setAttribute('aria-valuetext', `Planned left of the divider ${rounded}%, observed right ${100 - rounded}%`);
    this.host.classList.toggle('reveal-all-observed', value < 8);
    this.host.classList.toggle('reveal-all-planned', value > 92);
  }

  clampTarget() {
    const b = this.bounds;
    const t = this.controls.target;
    t.x = clamp(t.x, b.x0 - 2, b.x1 + 2);
    t.y = clamp(t.y, 0, b.height + 1);
    t.z = clamp(t.z, b.z0 - 2, b.z1 + 2);
  }

  // --- Camera -----------------------------------------------------------------

  homeView() {
    const b = this.bounds;
    const target = new THREE.Vector3((b.x0 + b.x1) / 2, Math.min(0.9, b.height * 0.3), (b.z0 + b.z1) / 2);
    // Elevated three-quarter view from the open storefront side (+z).
    const direction = new THREE.Vector3(0.16, 0.95, 1).normalize();
    const distance = fitDistance(this.camera, target, direction, boxCorners(b.x0, b.x1, 0, b.height, b.z0, b.z1), 0.92);
    return { target, position: target.clone().addScaledVector(direction, distance), distance };
  }

  /** Flush OrbitControls' damping momentum so it doesn't fight a flight. */
  flushControls() {
    const damping = this.controls.enableDamping;
    this.controls.enableDamping = false;
    this.controls.update();
    this.controls.enableDamping = damping;
  }

  flyTo(target, position, focusId) {
    this.flushControls();
    this.flight = {
      start: performance.now(),
      duration: prefersReducedMotion() ? 0 : FLY_MS,
      fromPosition: this.camera.position.clone(),
      toPosition: position,
      fromTarget: this.controls.target.clone(),
      toTarget: target,
      focusId,
    };
    this.controls.enabled = false;
    this.settleFrames = 0;
    this.host.dataset.flying = 'true';
    this.host.dataset.focus = '';
  }

  flyToFinding(id) {
    const focus = this.overlay.focusOf(id);
    if (!focus || !this.homed) return;
    const { box, center } = focus;
    const target = new THREE.Vector3(center.x, Math.max(0.3, (box.y0 + box.y1) * 0.45), center.z);
    // Look from the room interior, biased toward the open storefront (+z).
    const b = this.bounds;
    let hx = (b.x0 + b.x1) / 2 - center.x;
    let hz = (b.z0 + b.z1) / 2 - center.z;
    const toCentre = Math.hypot(hx, hz);
    if (toCentre > 1e-3) {
      hx /= toCentre;
      hz /= toCentre;
    } else {
      hx = 0;
      hz = 1;
    }
    hz += 1.5;
    const direction = new THREE.Vector3(hx, 0, hz).normalize();
    direction.y = 0.95;
    direction.normalize();
    const corners = boxCorners(box.x0, box.x1, box.y0, box.y1, box.z0, box.z1);
    const distance = clamp(fitDistance(this.camera, target, direction, corners, 0.5), 2.4, 16);
    this.flyTo(target, target.clone().addScaledVector(direction, distance), id);
  }

  stepFlight(now) {
    const f = this.flight;
    const t = f.duration > 0 ? Math.min(1, (now - f.start) / f.duration) : 1;
    const k = easeInOutCubic(t);
    this.controls.target.lerpVectors(f.fromTarget, f.toTarget, k);
    this.camera.position.lerpVectors(f.fromPosition, f.toPosition, k);
    // A gentle arc keeps long flights from skimming through fixtures.
    this.camera.position.y += Math.sin(Math.PI * k) * Math.min(1.5, f.fromPosition.distanceTo(f.toPosition) * 0.12);
    this.camera.lookAt(this.controls.target);
    if (t >= 1) {
      this.flight = null;
      this.controls.enabled = true;
      this.controls.update();
      this.arrivedFocus = f.focusId;
      this.settleFrames = SETTLE_FRAMES;
    }
  }

  cancelFlight() {
    if (!this.flight) return;
    this.flight = null;
    this.controls.enabled = true;
    this.host.dataset.flying = 'false';
  }

  // --- Public API -------------------------------------------------------------

  select(id) {
    this.selectedId = id;
    this.overlay.setState(id, this.decisions);
    const focus = id ? this.overlay.focusOf(id) : null;
    this.labelAnchor = focus ? new THREE.Vector3(focus.anchor.x, focus.anchor.y, focus.anchor.z) : null;
    this.updatePins();
    if (id) this.flyToFinding(id);
  }

  setDecisions(decisions) {
    this.decisions = decisions;
    this.overlay.setState(this.selectedId, decisions);
    this.updatePins();
  }

  resetView() {
    if (!this.homed) return;
    const home = this.homeView();
    this.flyTo(home.target, home.position, '');
  }

  setActive(active) {
    this.active = Boolean(active) && !this.failed;
    this.renderer?.setAnimationLoop(this.active ? this.frame : null);
  }

  // --- Frame loop -------------------------------------------------------------

  frame = () => {
    if (this.failed) return;
    try {
      const { width, height } = this.size;
      if (!width || !height || !this.homed) return;
      const now = performance.now();
      if (this.flight) this.stepFlight(now);
      else this.controls.update();
      this.updateWalls();
      this.overlay.update(now);

      const renderer = this.renderer;
      renderer.setScissorTest(false);
      renderer.setViewport(0, 0, width, height);
      renderer.clear();
      const split = Math.round((width * this.revealPercent) / 100);
      renderer.setScissorTest(true);
      if (split > 0) {
        renderer.setScissor(0, 0, split, height);
        renderer.render(this.plannedScene.scene, this.camera);
      }
      if (split < width) {
        // One extra pixel avoids a seam when the device pixel ratio rounds.
        renderer.setScissor(split, 0, width - split + 1, height);
        renderer.render(this.observedScene.scene, this.camera);
      }
      renderer.setScissorTest(false);
      renderer.clearDepth();
      renderer.render(this.overlayScene, this.camera);

      this.positionOverlays();
      this.frames += 1;
      this.trackReadiness(split, width, now);
      if (this.settleFrames > 0) {
        this.settleFrames -= 1;
        if (this.settleFrames === 0) {
          this.host.dataset.flying = 'false';
          this.host.dataset.focus = this.arrivedFocus;
        }
      }
    } catch (error) {
      this.fail(error);
    }
  };

  /** Hide a wall while the camera is behind it (with hysteresis against flicker). */
  updateWalls() {
    const { x, z } = this.camera.position;
    for (const scene of [this.plannedScene, this.observedScene]) {
      for (const wall of scene.walls) {
        const side = wall.normal[0] * x + wall.normal[1] * z + wall.offset; // > 0 on the room side
        const visible = wall.mesh.visible ? side > -0.3 : side > 0.3;
        if (visible !== wall.mesh.visible) wall.mesh.visible = visible;
      }
    }
  }

  trackReadiness(split, width, now) {
    if (this.ready) return;
    // A side that is fully hidden by the divider has nothing to draw.
    const plannedDrawn = split === 0 || this.plannedScene.spark.activeSplats > 0;
    const observedDrawn = split >= width || this.observedScene.spark.activeSplats > 0;
    if (plannedDrawn && observedDrawn) {
      // Sorting has finished and a full frame has drawn the sorted splats.
      this.readyFrames += 1;
      if (this.readyFrames >= 2) {
        this.ready = true;
        this.onReady();
      }
    } else if (now - this.startedAt > READY_TIMEOUT_MS && this.frames > 120) {
      this.fail(new Error('The 3D scene did not finish loading.'));
    }
  }

  fail(error) {
    if (this.failed) return;
    this.failed = true;
    console.error('Floorproof 3D gallery stopped:', error);
    this.setActive(false);
    this.onFailure(error);
  }

  // --- Labels -----------------------------------------------------------------

  createPins() {
    if (this.findings.length > MAX_PINS) return;
    for (const finding of this.findings) {
      const focus = this.overlay.focusOf(finding.id);
      // Mouse shortcut only; the issue list is the accessible way to select.
      const element = el('div', { class: `pin pin--${finding.kind}`, 'aria-hidden': 'true', dataset: { findingId: finding.id } }, finding.fixture_id);
      element.addEventListener('click', () => this.onSelect(finding.id));
      this.host.append(element);
      this.pins.set(finding.id, { element, anchor: new THREE.Vector3(focus.anchor.x, focus.anchor.y, focus.anchor.z), shown: true });
    }
  }

  updatePins() {
    for (const [id, pin] of this.pins) pin.element.classList.toggle('is-accepted', this.decisions[id]?.status === 'accepted');
  }

  project(anchor) {
    const p = this.projected.copy(anchor).project(this.camera);
    if (p.z < -1 || p.z > 1) return null;
    return { x: ((p.x + 1) / 2) * this.size.width, y: ((1 - p.y) / 2) * this.size.height };
  }

  positionOverlays() {
    const { width, height } = this.size;
    for (const [id, pin] of this.pins) {
      const point = id === this.selectedId ? null : this.project(pin.anchor);
      const show = Boolean(point) && point.x > -60 && point.x < width + 60 && point.y > -40 && point.y < height + 40;
      if (show !== pin.shown) {
        pin.element.style.visibility = show ? '' : 'hidden';
        pin.shown = show;
      }
      if (show) pin.element.style.transform = `translate(${point.x.toFixed(1)}px, ${point.y.toFixed(1)}px) translate(-50%, -100%)`;
    }
    if (this.selectedId && this.labelAnchor && !this.label.hidden) {
      const point = this.project(this.labelAnchor);
      const onScreen = Boolean(point) && point.x > 0 && point.x < width && point.y > 0 && point.y < height + 20;
      this.label.classList.toggle('is-offscreen', !onScreen);
      if (onScreen) {
        this.label.classList.add('is-anchored');
        this.label.style.left = `${clamp(point.x, 16, width - 16).toFixed(1)}px`;
        this.label.style.top = `${clamp(point.y, 48, height).toFixed(1)}px`;
      }
    }
  }

  observeSize() {
    const apply = () => {
      const width = this.host.clientWidth;
      const height = this.host.clientHeight;
      if (width === this.size.width && height === this.size.height) return;
      this.size = { width, height };
      if (!width || !height) return;
      this.renderer.setSize(width, height, false);
      this.camera.aspect = width / height;
      this.camera.updateProjectionMatrix();
      if (!this.homed) {
        const home = this.homeView();
        this.camera.position.copy(home.position);
        this.controls.target.copy(home.target);
        this.controls.maxDistance = home.distance * 2.5;
        this.controls.update();
        this.homed = true;
      }
    };
    this.resizeObserver = new ResizeObserver(apply);
    this.resizeObserver.observe(this.host);
    apply();
  }

  dispose() {
    this.setActive(false);
    this.resizeObserver?.disconnect();
    for (const [target, type, handler, options] of this.listeners) target.removeEventListener(type, handler, options);
    this.listeners = [];
    this.controls?.dispose();
    this.overlay?.dispose();
    for (const scene of [this.plannedScene, this.observedScene]) {
      if (!scene) continue;
      for (const mesh of scene.meshes) mesh.dispose();
      scene.spark.dispose();
    }
    for (const pin of this.pins.values()) pin.element.remove();
    this.pins.clear();
    if (this.renderer) {
      this.renderer.dispose();
      this.renderer.forceContextLoss();
      this.renderer.domElement.remove();
    }
  }
}
