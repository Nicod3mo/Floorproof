// Landing page: open the demo review, or import a planned/observed pair.
import { api } from './api.js';
import { instantiate } from './dom.js';

/** The API accepts request bodies up to 8 MiB; leave room for the wrapper. */
const MAX_IMPORT_BYTES = 8 * 1024 * 1024 - 16 * 1024;
const REVIEW_ID = /^[0-9a-f]{32}$/;

class ImportError extends Error {}

function setBusy(button, busy, busyText) {
  if (busy) {
    button.dataset.label = button.textContent;
    button.textContent = busyText;
    button.setAttribute('aria-disabled', 'true');
  } else {
    button.textContent = button.dataset.label ?? button.textContent;
    button.removeAttribute('aria-disabled');
  }
}

/** Only follow review URLs this app produces. */
function reviewUrl(created) {
  if (REVIEW_ID.test(String(created?.id ?? ''))) return `/r/${created.id}`;
  throw new ImportError('The server returned an unexpected response.');
}

async function readManifest(file, which) {
  let text;
  try {
    text = await file.text();
  } catch {
    throw new ImportError(`Could not read the ${which} file.`);
  }
  let data;
  try {
    data = JSON.parse(text);
  } catch (error) {
    throw new ImportError(`The ${which} file (${file.name}) is not valid JSON: ${error.message}`);
  }
  if (!data || typeof data !== 'object' || Array.isArray(data)) {
    throw new ImportError(`The ${which} file must contain one manifest object.`);
  }
  return data;
}

async function submitImport(form) {
  const error = form.querySelector('#import-error');
  const submit = form.querySelector('button[type="submit"]');
  if (submit.getAttribute('aria-disabled') === 'true') return;
  const plannedInput = form.querySelector('#planned-file');
  const observedInput = form.querySelector('#observed-file');
  const title = form.querySelector('#review-title').value.trim();
  error.textContent = '';
  const plannedFile = plannedInput.files?.[0];
  const observedFile = observedInput.files?.[0];
  if (!plannedFile || !observedFile) {
    error.textContent = 'Choose both the planned manifest and the observed manifest.';
    (plannedFile ? observedInput : plannedInput).focus();
    return;
  }
  if (plannedFile.size + observedFile.size > MAX_IMPORT_BYTES) {
    error.textContent = 'The two manifests together must be smaller than 8 MiB.';
    return;
  }
  setBusy(submit, true, 'Comparing…');
  try {
    const [planned, observed] = await Promise.all([readManifest(plannedFile, 'planned'), readManifest(observedFile, 'observed')]);
    const payload = { planned, observed };
    if (title) payload.title = title.slice(0, 200);
    const created = await api.createReview(payload);
    location.assign(reviewUrl(created));
  } catch (failure) {
    // Comparator validation errors carry a code such as frame_mismatch or duplicate_id.
    const code = failure.code && failure.code !== 'network' && !failure.code.startsWith('http_') ? ` (${failure.code})` : '';
    error.textContent = `${failure.message}${code}`;
    setBusy(submit, false);
  }
}

export function renderLanding(app) {
  const { root } = instantiate('tpl-landing');
  document.title = 'Floorproof · Store reset sign-off';

  const demoButton = root.querySelector('#open-demo');
  const demoError = root.querySelector('#demo-error');
  demoButton.addEventListener('click', async () => {
    if (demoButton.getAttribute('aria-disabled') === 'true') return;
    demoError.textContent = '';
    setBusy(demoButton, true, 'Opening the demo…');
    try {
      const created = await api.createDemoReview();
      location.assign(reviewUrl(created));
    } catch (error) {
      demoError.textContent = error.message;
      setBusy(demoButton, false);
    }
  });

  const form = root.querySelector('#import-form');
  form.addEventListener('submit', (event) => {
    event.preventDefault();
    submitImport(form);
  });

  app.replaceChildren(root);
}
