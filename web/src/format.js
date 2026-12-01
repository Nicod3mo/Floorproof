// Display formatting shared by the issue list, labels, plan and detail panel.

export const KIND_LABEL = Object.freeze({ missing: 'Missing', added: 'Added', moved: 'Moved' });

/** Finding colours (also used by the 3D overlay and the top-down plan). */
export const KIND_COLOR = Object.freeze({ missing: '#ff6b6b', added: '#4ade80', moved: '#fbbf24' });
export const ACCEPTED_COLOR = '#8796a8';

export function metres(value, digits = 2) {
  return Number.isFinite(value) ? `${value.toFixed(digits)} m` : '';
}

/** Signed distance with a real minus sign, e.g. "+0.72 m" or "−0.10 m". */
export function signedMetres(value, digits = 2) {
  if (!Number.isFinite(value)) return '';
  const rounded = Number(value.toFixed(digits));
  const sign = rounded > 0 ? '+' : rounded < 0 ? '−' : '±';
  return `${sign}${Math.abs(rounded).toFixed(digits)} m`;
}

/** The selection label text, e.g. "PED-01 moved 1.20 m", "RACK-02 missing". */
export function findingSummary(finding) {
  if (finding.kind === 'moved') return `${finding.fixture_id} moved ${metres(finding.displacement_m)}`.trim();
  return `${finding.fixture_id} ${finding.kind}`;
}

export function isSynthetic(manifest) {
  return /synthetic/i.test(String(manifest?.source ?? ''));
}

export function coordinates(item) {
  if (!item) return '';
  return `x ${item.position.x.toFixed(2)}, z ${item.position.z.toFixed(2)}`;
}

export function formatDate(iso) {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '';
  return new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).format(date);
}

export function plural(count, singular, pluralForm = `${singular}s`) {
  return `${count} ${count === 1 ? singular : pluralForm}`;
}
