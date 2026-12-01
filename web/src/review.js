// Review page: header, summary, issue list with decisions, punch-list export
// and the viewer (3D gallery, or the top-down plan as fallback / alternative).
import { api } from './api.js';
import { el, instantiate } from './dom.js';
import { KIND_LABEL, coordinates, findingSummary, formatDate, isSynthetic, metres, plural, signedMetres } from './format.js';
import { TopDown } from './topdown.js';

const REVIEW_ID = /^[0-9a-f]{32}$/;
const HINT_3D = 'Drag the divider or use the Reveal slider to compare. Drag to orbit, right-drag to pan, scroll to zoom.';
const HINT_PLAN = 'Planned footprints are dashed, observed footprints are filled. Click a highlighted fixture to select it.';

export function renderMessage(app, heading, text) {
  const { root, refs } = instantiate('tpl-message');
  refs.heading.textContent = heading;
  refs.text.textContent = text;
  document.title = `${heading} · Floorproof`;
  app.replaceChildren(root);
}

export async function renderReview(app, id) {
  const body = document.body;
  body.dataset.reviewId = id;
  body.dataset.sceneReady = 'false';
  if (!REVIEW_ID.test(id)) {
    renderMessage(app, 'Review not found', 'This review link is not valid. Check that it was copied completely.');
    return;
  }
  let data;
  try {
    data = await api.getReview(id);
  } catch (error) {
    if (error.status === 404) renderMessage(app, 'Review not found', 'There is no review at this link. It may have been copied incompletely.');
    else renderMessage(app, 'Could not load the review', error.message);
    return;
  }
  new ReviewPage(app, normaliseReview(data)).mount();
}

/** The API embeds stored JSON; accept it either embedded or as a string. */
function normaliseReview(data) {
  const parse = (value) => (typeof value === 'string' ? JSON.parse(value) : value);
  const review = { ...data, planned: parse(data.planned), observed: parse(data.observed), report: parse(data.report) };
  review.decisions = review.decisions && typeof review.decisions === 'object' ? review.decisions : {};
  review.report.findings = Array.isArray(review.report.findings) ? review.report.findings : [];
  review.planned.items = review.planned.items ?? [];
  review.observed.items = review.observed.items ?? [];
  return review;
}

function hasWebGL2() {
  try {
    const gl = document.createElement('canvas').getContext('webgl2');
    if (!gl) return false;
    gl.getExtension('WEBGL_lose_context')?.loseContext();
    return true;
  } catch {
    return false;
  }
}

class ReviewPage {
  constructor(app, review) {
    this.app = app;
    this.review = review;
    this.findings = review.report.findings;
    this.decisions = { ...review.decisions };
    this.selectedId = null;
    this.view = null;
    this.gallery = null;
    this.galleryState = 'idle'; // idle | loading | ready | failed | unavailable
    this.topdown = null;
    this.busy = new Set();
    const params = new URLSearchParams(location.search);
    this.quality = ['low', 'standard', 'high'].includes(params.get('quality')) ? params.get('quality') : 'standard';
    this.requestedView = params.get('view') === 'topdown' ? 'topdown' : '3d';
  }

  mount() {
    const { root, refs } = instantiate('tpl-review');
    this.root = root;
    this.refs = refs;
    const $ = (selector) => root.querySelector(selector);
    this.issues = $('#issues');
    this.openCount = $('#open-count');
    this.label = $('#selection-label');
    this.viewToggle = $('#view-toggle');
    this.resetButton = $('#reset-view');
    this.galleryHost = $('#gallery');
    this.topdownHost = $('#topdown');
    this.notice = $('#viewer-notice');
    this.reveal = $('#reveal');
    this.divider = $('#divider');

    this.renderHeader();
    this.renderSummary();
    this.renderIssues();
    this.renderExports();
    this.bindEvents();
    this.app.replaceChildren(root);
    this.updateCounts();
    this.chooseInitialView();
  }

  // --- Rendering --------------------------------------------------------------

  renderHeader() {
    const { review, refs } = this;
    const title = review.title || 'Untitled review';
    document.title = `${title} · Floorproof`;
    refs.title.textContent = title;
    refs.plannedLabel.textContent = review.planned.label || 'Planned manifest';
    refs.observedLabel.textContent = review.observed.label || 'Observed manifest';
    const synthetic = isSynthetic(review.observed);
    refs.syntheticBadge.hidden = !synthetic;
    refs.cornerSynthetic.hidden = !synthetic;
    refs.cornerPlannedLabel.textContent = review.planned.label || '';
    // The synthetic badge already says what the observed side is.
    refs.cornerObservedLabel.textContent = synthetic ? '' : review.observed.label || '';
  }

  renderSummary() {
    const { report } = this.review;
    const counts = report.counts ?? {};
    const tiles = [
      ['Missing', counts.missing, 'missing'],
      ['Added', counts.added, 'added'],
      ['Moved', counts.moved, 'moved'],
      ['Unchanged', counts.unchanged, 'unchanged'],
    ];
    this.refs.counts.replaceChildren(
      ...tiles.map(([label, value, kind]) => el('div', { class: `count count--${kind}` }, el('dt', {}, label), el('dd', {}, String(value ?? 0)))),
    );
    const parts = [
      `Frame ${report.frame}`,
      `moved when displacement > ${report.threshold_m} m`,
      `${plural(counts.planned ?? this.review.planned.items.length, 'planned fixture')}, ${counts.observed ?? this.review.observed.items.length} observed`,
    ];
    const created = formatDate(this.review.created_at);
    if (created) parts.push(`created ${created}`);
    this.refs.meta.textContent = parts.join(' · ');
  }

  renderIssues() {
    this.issues.replaceChildren(...this.findings.map((finding) => this.issueItem(finding)));
    this.refs.empty.hidden = this.findings.length > 0;
    for (const finding of this.findings) this.updateIssue(finding.id);
  }

  issueItem(finding) {
    const select = el(
      'button',
      { type: 'button', class: 'issue-select' },
      el('span', { class: 'kind' }, KIND_LABEL[finding.kind] ?? finding.kind),
      el('span', { class: 'issue-text' }, el('span', { class: 'issue-id' }, finding.fixture_id), el('span', { class: 'issue-type' }, finding.type)),
      finding.kind === 'moved' ? el('span', { class: 'issue-metric' }, metres(finding.displacement_m)) : null,
      el('span', { class: 'issue-status' }, 'Accepted'),
    );
    const decide = el('button', { type: 'button', class: 'btn btn--small issue-decide' }, 'Accept');
    return el('li', { class: `issue issue--${finding.kind}`, dataset: { findingId: finding.id, status: 'open' } }, select, decide);
  }

  itemFor(id) {
    for (const li of this.issues.children) if (li.dataset.findingId === id) return li;
    return null;
  }

  findingById(id) {
    return this.findings.find((finding) => finding.id === id) ?? null;
  }

  updateIssue(id) {
    const li = this.itemFor(id);
    const finding = this.findingById(id);
    if (!li || !finding) return;
    const accepted = this.decisions[id]?.status === 'accepted';
    li.dataset.status = accepted ? 'accepted' : 'open';
    const decide = li.querySelector('.issue-decide');
    const verb = accepted ? 'Reopen' : 'Accept';
    decide.textContent = verb;
    decide.setAttribute('aria-label', `${verb} ${findingSummary(finding)}`);
    // The visible parts of the select button are separate spans, which screen
    // readers would run together ("MovedPED-01pedestal"); name it explicitly.
    li.querySelector('.issue-select').setAttribute(
      'aria-label',
      `${findingSummary(finding)}, ${finding.type}, ${accepted ? 'accepted' : 'open'}. Show in the gallery`,
    );
  }

  renderDetail() {
    const { refs } = this;
    const finding = this.findingById(this.selectedId);
    refs.detail.hidden = !finding;
    if (!finding) return;
    const decision = this.decisions[finding.id];
    refs.detailHeading.textContent = findingSummary(finding);
    const rows = [
      ['Fixture', `${finding.fixture_id} (${finding.type})`],
      ['Finding', KIND_LABEL[finding.kind] ?? finding.kind],
    ];
    if (finding.planned) rows.push(['Planned at', coordinates(finding.planned)]);
    if (finding.observed) rows.push(['Observed at', coordinates(finding.observed)]);
    if (finding.kind === 'moved') {
      rows.push(['Displacement', `${metres(finding.displacement_m, 3)} (Δx ${signedMetres(finding.dx_m)}, Δz ${signedMetres(finding.dz_m)})`]);
    }
    rows.push(['Status', decision?.status === 'accepted' ? 'Accepted' : 'Open']);
    refs.detailList.replaceChildren(...rows.map(([key, value]) => el('div', { class: 'detail-row' }, el('dt', {}, key), el('dd', {}, value))));
    refs.note.value = decision?.note ?? '';
    refs.noteStatus.textContent = '';
  }

  renderExports() {
    const id = this.review.id;
    const csv = this.root.querySelector('#export-csv');
    const json = this.root.querySelector('#export-json');
    csv.href = api.punchListCsvUrl(id);
    json.href = api.punchListJsonUrl(id);
    const manifestUrl = (manifest) => URL.createObjectURL(new Blob([`${JSON.stringify(manifest, null, 2)}\n`], { type: 'application/json' }));
    this.refs.downloadPlanned.href = manifestUrl(this.review.planned);
    this.refs.downloadObserved.href = manifestUrl(this.review.observed);
  }

  updateCounts() {
    const total = this.findings.length;
    const open = this.findings.filter((finding) => this.decisions[finding.id]?.status !== 'accepted').length;
    this.openCount.textContent = String(open);
    this.refs.openText.textContent = `open of ${plural(total, 'finding')}`;
    this.refs.signoff.hidden = !(total > 0 && open === 0);
  }

  announce(text) {
    // Clear first so repeating the same message is announced again.
    this.refs.live.textContent = '';
    setTimeout(() => {
      this.refs.live.textContent = text;
    }, 60);
  }

  showNotice(text) {
    this.notice.textContent = text;
  }

  // --- Events -----------------------------------------------------------------

  bindEvents() {
    this.issues.addEventListener('click', (event) => {
      const button = event.target.closest('button');
      const li = button?.closest('li');
      if (!li) return;
      const id = li.dataset.findingId;
      if (button.classList.contains('issue-decide')) {
        this.decide(id, this.decisions[id]?.status === 'accepted' ? 'open' : 'accepted');
      } else {
        this.select(id);
      }
    });
    this.issues.addEventListener('keydown', (event) => this.onIssueKeydown(event));
    this.refs.noteForm.addEventListener('submit', (event) => {
      event.preventDefault();
      this.saveNote();
    });
    this.viewToggle.addEventListener('click', () => this.setView(this.view === '3d' ? 'topdown' : '3d'));
    this.resetButton.addEventListener('click', () => this.gallery?.resetView());
    this.refs.copyLink.addEventListener('click', () => this.copyLink());
  }

  /** Up/Down/Home/End move between issues (same button column) and select. */
  onIssueKeydown(event) {
    if (!['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key)) return;
    const button = event.target.closest('button');
    const li = button?.closest('li');
    if (!li) return;
    const items = [...this.issues.children];
    const index = items.indexOf(li);
    const next = { ArrowUp: index - 1, ArrowDown: index + 1, Home: 0, End: items.length - 1 }[event.key];
    event.preventDefault();
    if (next < 0 || next >= items.length || next === index) return;
    const column = button.classList.contains('issue-decide') ? '.issue-decide' : '.issue-select';
    items[next].querySelector(column).focus();
    if (column === '.issue-select') this.select(items[next].dataset.findingId);
  }

  select(id, { fromGallery = false } = {}) {
    const finding = this.findingById(id);
    if (!finding) return;
    this.selectedId = id;
    for (const li of this.issues.children) {
      const selected = li.dataset.findingId === id;
      li.classList.toggle('is-selected', selected);
      const button = li.querySelector('.issue-select');
      if (selected) button.setAttribute('aria-current', 'true');
      else button.removeAttribute('aria-current');
    }
    const summary = findingSummary(finding);
    this.label.textContent = summary;
    this.label.dataset.kind = finding.kind;
    this.label.hidden = false;
    // Until a view anchors it, the label floats at the top of the viewer.
    this.label.classList.remove('is-anchored', 'is-offscreen');
    this.label.style.left = '';
    this.label.style.top = '';
    this.gallery?.select(id);
    this.topdown?.select(id);
    this.renderDetail();
    this.announce(`Selected ${summary}.`);
    if (fromGallery) this.itemFor(id)?.scrollIntoView({ block: 'nearest' });
  }

  async decide(id, status) {
    if (this.busy.has(id)) return;
    const li = this.itemFor(id);
    const button = li?.querySelector('.issue-decide');
    const finding = this.findingById(id);
    this.busy.add(id);
    // aria-disabled (not disabled) keeps keyboard focus on the button.
    button?.setAttribute('aria-disabled', 'true');
    li?.setAttribute('aria-busy', 'true');
    this.refs.actionError.textContent = '';
    try {
      const note = this.decisions[id]?.note ?? '';
      const saved = await api.putDecision(this.review.id, id, { status, note });
      this.decisions[id] = { status: saved.status, note: saved.note ?? note, updated_at: saved.updated_at };
      this.applyDecisions(id);
      this.announce(`${saved.status === 'accepted' ? 'Accepted' : 'Reopened'} ${findingSummary(finding)}.`);
    } catch (error) {
      this.refs.actionError.textContent = `Could not save the decision: ${error.message}`;
    } finally {
      this.busy.delete(id);
      button?.removeAttribute('aria-disabled');
      li?.removeAttribute('aria-busy');
    }
  }

  applyDecisions(id) {
    this.updateIssue(id);
    this.updateCounts();
    this.gallery?.setDecisions(this.decisions);
    this.topdown?.setDecisions(this.decisions);
    if (id === this.selectedId) this.renderDetail();
  }

  async saveNote() {
    const id = this.selectedId;
    if (!id || this.busy.has(id)) return;
    const status = this.decisions[id]?.status ?? 'open';
    const note = this.refs.note.value.slice(0, 500);
    this.busy.add(id);
    this.refs.saveNote.setAttribute('aria-disabled', 'true');
    this.refs.noteStatus.textContent = 'Saving…';
    this.refs.actionError.textContent = '';
    try {
      const saved = await api.putDecision(this.review.id, id, { status, note });
      this.decisions[id] = { status: saved.status, note: saved.note ?? note, updated_at: saved.updated_at };
      this.applyDecisions(id);
      this.refs.noteStatus.textContent = 'Note saved.';
    } catch (error) {
      this.refs.noteStatus.textContent = '';
      this.refs.actionError.textContent = `Could not save the note: ${error.message}`;
    } finally {
      this.busy.delete(id);
      this.refs.saveNote.removeAttribute('aria-disabled');
    }
  }

  async copyLink() {
    const button = this.refs.copyLink;
    const url = `${location.origin}${location.pathname}`;
    try {
      await navigator.clipboard.writeText(url);
      button.textContent = 'Link copied';
    } catch {
      this.showNotice(`Review link (anyone with it can view and decide): ${url}`);
      button.textContent = 'Link shown below';
    }
    setTimeout(() => {
      button.textContent = 'Copy review link';
    }, 2500);
  }

  // --- Views ------------------------------------------------------------------

  chooseInitialView() {
    if (!hasWebGL2()) {
      this.galleryState = 'unavailable';
      this.disableGallery('WebGL2 is not available in this browser, so the 3D gallery is off and the top-down plan is shown.');
      return;
    }
    this.setView(this.requestedView);
  }

  disableGallery(message) {
    this.viewToggle.disabled = true;
    this.viewToggle.title = '3D gallery unavailable';
    this.showNotice(message);
    this.setView('topdown');
  }

  setView(view) {
    if (view === '3d' && (this.galleryState === 'failed' || this.galleryState === 'unavailable')) view = 'topdown';
    this.view = view;
    document.body.dataset.view = view;
    const is3d = view === '3d';
    this.galleryHost.hidden = !is3d;
    this.topdownHost.hidden = is3d;
    this.refs.revealGroup.hidden = !is3d;
    this.resetButton.hidden = !is3d;
    this.refs.hint.textContent = is3d ? HINT_3D : HINT_PLAN;
    this.viewToggle.setAttribute('aria-pressed', String(!is3d));
    this.refs.loading.hidden = !(is3d && this.galleryState === 'loading');
    if (is3d) {
      this.topdown?.setActive(false);
      if (this.galleryState === 'idle') this.startGallery();
      else this.gallery?.setActive(true);
    } else {
      this.gallery?.setActive(false);
      if (!this.topdown) {
        this.topdown = new TopDown({
          host: this.topdownHost,
          review: this.review,
          findings: this.findings,
          label: this.label,
          onSelect: (id) => this.select(id),
        });
        this.topdown.setDecisions(this.decisions);
        if (this.selectedId) this.topdown.select(this.selectedId);
      }
      this.topdown.setActive(true);
    }
  }

  async startGallery() {
    this.galleryState = 'loading';
    this.refs.loading.hidden = false;
    try {
      // Three.js and Spark load only when the 3D view is used.
      const { createGallery } = await import('./gallery/gallery.js');
      const gallery = await createGallery({
        host: this.galleryHost,
        divider: this.divider,
        reveal: this.reveal,
        label: this.label,
        review: this.review,
        findings: this.findings,
        quality: this.quality,
        onSelect: (id) => this.select(id, { fromGallery: true }),
        onReady: () => {
          this.galleryState = 'ready';
          this.refs.loading.hidden = true;
          document.body.dataset.sceneReady = 'true';
        },
        onFailure: (error) => this.galleryFailed(error),
      });
      if (this.galleryState === 'failed') {
        gallery.dispose();
        return;
      }
      this.gallery = gallery;
      gallery.setDecisions(this.decisions);
      if (this.selectedId) gallery.select(this.selectedId);
      gallery.setActive(this.view === '3d');
    } catch (error) {
      this.galleryFailed(error);
    }
  }

  galleryFailed(error) {
    if (this.galleryState === 'failed') return;
    console.error('Falling back to the top-down plan:', error);
    this.galleryState = 'failed';
    document.body.dataset.sceneReady = 'false';
    this.refs.loading.hidden = true;
    const gallery = this.gallery;
    this.gallery = null;
    gallery?.dispose();
    this.disableGallery('The 3D gallery could not start on this device, so the top-down plan is shown instead.');
  }
}
