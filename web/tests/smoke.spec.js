// Browser smoke test against a running Floorproof service (BASE_URL).
// The demo seeds exactly three findings: RACK-02 missing, TABLE-02 added and
// PED-01 moved 1.20 m. Every test creates its own review, so tests are
// independent and can be retried.
import { expect, test } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';

const DEMO_DIR = fileURLToPath(new URL('../../server/demo/', import.meta.url));
const EXPECTED_IDS = ['missing:RACK-02', 'added:TABLE-02', 'moved:PED-01'];
const CSV_HEADER = 'finding_id,kind,fixture_id,type,displacement_m,planned_x,planned_z,observed_x,observed_z,status,note';
// SwiftShader renders WebGL on the CPU in CI, so the 3D view can take a while.
const SCENE_TIMEOUT = 120_000;

const issues = (page) => page.locator('#issues > li');
const issue = (page, id) => page.locator(`#issues > li[data-finding-id="${id}"]`);

async function openDemo(page) {
  await page.goto('/');
  await page.locator('#open-demo').click();
  await page.waitForURL(/\/r\/[0-9a-f]{32}$/);
  await expect(issues(page)).toHaveCount(3);
}

async function expectSeededFindings(page) {
  await expect(issues(page)).toHaveCount(3);
  const ids = await issues(page).evaluateAll((items) => items.map((item) => item.dataset.findingId));
  expect(ids).toEqual(EXPECTED_IDS);
  await expect(issue(page, 'missing:RACK-02')).toContainText('RACK-02');
  await expect(issue(page, 'missing:RACK-02')).toContainText('Missing');
  await expect(issue(page, 'added:TABLE-02')).toContainText('TABLE-02');
  await expect(issue(page, 'added:TABLE-02')).toContainText('Added');
  await expect(issue(page, 'moved:PED-01')).toContainText('PED-01');
  await expect(issue(page, 'moved:PED-01')).toContainText('Moved');
  await expect(issue(page, 'moved:PED-01')).toContainText('1.20 m');
}

async function acceptPedestal(page) {
  const pedestal = issue(page, 'moved:PED-01');
  await expect(pedestal).toHaveAttribute('data-status', 'open');
  await pedestal.locator('.issue-decide').click();
  // The count only changes after the server stored the decision.
  await expect(page.locator('#open-count')).toHaveText('2');
  await expect(pedestal).toHaveAttribute('data-status', 'accepted');
  await expect(pedestal.locator('.issue-decide')).toHaveText('Reopen');
}

/** Minimal RFC 4180 parser (quoted fields, doubled quotes, CRLF or LF). */
function parseCsv(text) {
  const rows = [];
  let row = [];
  let field = '';
  let quoted = false;
  const input = text.replace(/^﻿/, '');
  for (let i = 0; i < input.length; i++) {
    const ch = input[i];
    if (quoted) {
      if (ch === '"' && input[i + 1] === '"') {
        field += '"';
        i++;
      } else if (ch === '"') {
        quoted = false;
      } else {
        field += ch;
      }
    } else if (ch === '"') {
      quoted = true;
    } else if (ch === ',') {
      row.push(field);
      field = '';
    } else if (ch === '\n' || ch === '\r') {
      if (ch === '\r' && input[i + 1] === '\n') i++;
      row.push(field);
      rows.push(row);
      row = [];
      field = '';
    } else {
      field += ch;
    }
  }
  if (field !== '' || row.length) {
    row.push(field);
    rows.push(row);
  }
  return rows;
}

test('demo review shows exactly the three seeded findings in a ready 3D view', async ({ page }, testInfo) => {
  await openDemo(page);
  await expectSeededFindings(page);
  await expect(page.locator('#open-count')).toHaveText('3');
  // The observed demo is labelled as a synthetic survey.
  await expect(page.locator('.review-sources')).toContainText('Synthetic survey');
  await expect(page.locator('.review-sources .badge--synthetic')).toBeVisible();

  const body = page.locator('body');
  await expect(body).toHaveAttribute('data-review-id', /^[0-9a-f]{32}$/);
  await expect(body).toHaveAttribute('data-view', '3d');
  await expect(body).toHaveAttribute('data-scene-ready', 'true', { timeout: SCENE_TIMEOUT });
  // Both scenes are real procedural splat sets within the per-scene budget.
  for (const attribute of ['data-splats-planned', 'data-splats-observed']) {
    const count = Number(await page.locator('#gallery').getAttribute(attribute));
    expect(count).toBeGreaterThan(5_000);
    expect(count).toBeLessThanOrEqual(80_000);
  }
  await expect(page.locator('#reveal')).toHaveValue('50');

  const path = testInfo.outputPath('gallery-3d-overview.png');
  await page.locator('#viewer').screenshot({ path });
  await testInfo.attach('3D gallery overview', { path, contentType: 'image/png' });
});

test('selecting the pedestal flies to it and labels the 1.20 m displacement', async ({ page }, testInfo) => {
  await openDemo(page);
  await expect(page.locator('body')).toHaveAttribute('data-scene-ready', 'true', { timeout: SCENE_TIMEOUT });

  await issue(page, 'moved:PED-01').locator('.issue-select').click();
  await expect(issue(page, 'moved:PED-01')).toHaveClass(/is-selected/);
  const label = page.locator('#selection-label');
  await expect(label).toBeVisible();
  await expect(label).toContainText('PED-01 moved 1.20 m');
  // The camera has flown to the pedestal and settled.
  const gallery = page.locator('#gallery');
  await expect(gallery).toHaveAttribute('data-focus', 'moved:PED-01');
  await expect(gallery).toHaveAttribute('data-flying', 'false');
  await expect(label).toBeVisible();
  await expect(label).toHaveText('PED-01 moved 1.20 m');

  // Keyboard: Up moves to (and selects) the previous finding.
  await issue(page, 'moved:PED-01').locator('.issue-select').focus();
  await page.keyboard.press('ArrowUp');
  await expect(issue(page, 'added:TABLE-02').locator('.issue-select')).toBeFocused();
  await expect(label).toHaveText('TABLE-02 added');
  await page.keyboard.press('ArrowDown');
  await expect(label).toHaveText('PED-01 moved 1.20 m');
  await expect(gallery).toHaveAttribute('data-focus', 'moved:PED-01');

  const path = testInfo.outputPath('gallery-3d-pedestal.png');
  await page.locator('#viewer').screenshot({ path });
  await testInfo.attach('3D gallery with the pedestal selected', { path, contentType: 'image/png' });
});

test('accepting the pedestal leaves two open findings, also after reload', async ({ page }) => {
  await openDemo(page);
  await expect(page.locator('#open-count')).toHaveText('3');
  await acceptPedestal(page);

  await page.reload();
  await expect(issues(page)).toHaveCount(3);
  await expect(page.locator('#open-count')).toHaveText('2');
  await expect(issue(page, 'moved:PED-01')).toHaveAttribute('data-status', 'accepted');
  await expect(issue(page, 'missing:RACK-02')).toHaveAttribute('data-status', 'open');
  await expect(issue(page, 'added:TABLE-02')).toHaveAttribute('data-status', 'open');
});

test('the exported punch list holds exactly the two open findings and agrees with the list', async ({ page }) => {
  await openDemo(page);
  await acceptPedestal(page);
  await page.reload();
  await expect(page.locator('#open-count')).toHaveText('2');

  const [download] = await Promise.all([page.waitForEvent('download'), page.locator('#export-csv').click()]);
  expect(download.suggestedFilename()).toMatch(/^floorproof-punchlist-[0-9a-f]{8}\.csv$/);
  const rows = parseCsv(await readFile(await download.path(), 'utf8')).filter((row) => row.some((cell) => cell !== ''));
  expect(rows[0].join(',')).toBe(CSV_HEADER);
  const header = rows[0];
  const records = rows.slice(1).map((row) => Object.fromEntries(header.map((name, i) => [name, row[i]])));

  expect(records.map((r) => r.finding_id)).toEqual(['missing:RACK-02', 'added:TABLE-02']);
  expect(records.map((r) => r.fixture_id)).toEqual(['RACK-02', 'TABLE-02']);
  expect(records.map((r) => r.kind)).toEqual(['missing', 'added']);
  expect(records.every((r) => r.status === 'open')).toBe(true);
  expect(records[0]).toMatchObject({ type: 'rack', planned_x: '2.400', planned_z: '4.800', observed_x: '', observed_z: '', displacement_m: '' });
  expect(records[1]).toMatchObject({ type: 'table', planned_x: '', planned_z: '', observed_x: '8.600', observed_z: '4.400', displacement_m: '' });

  // The punch list agrees with the open items in the issue list.
  const openInList = await page.locator('#issues > li[data-status="open"]').evaluateAll((items) => items.map((item) => item.dataset.findingId));
  expect(records.map((r) => r.finding_id)).toEqual(openInList);
  await expect(page.locator('#open-count')).toHaveText(String(records.length));
});

test('without WebGL the review falls back to the top-down plan with the same findings', async ({ page }, testInfo) => {
  // Simulate a browser without WebGL: every WebGL context request fails.
  await page.addInitScript(() => {
    const getContext = HTMLCanvasElement.prototype.getContext;
    HTMLCanvasElement.prototype.getContext = function (type, ...rest) {
      if (/webgl/i.test(String(type))) return null;
      return getContext.call(this, type, ...rest);
    };
  });
  await openDemo(page);
  await expectSeededFindings(page);
  await expect(page.locator('#open-count')).toHaveText('3');
  await expect(page.locator('body')).toHaveAttribute('data-view', 'topdown');
  await expect(page.locator('#topdown svg.plan')).toBeVisible();
  await expect(page.locator('#gallery')).toBeHidden();
  await expect(page.locator('#viewer-notice')).toContainText('WebGL2');
  for (const id of EXPECTED_IDS) await expect(page.locator(`#topdown [data-finding-id="${id}"]`)).toHaveCount(1);

  await issue(page, 'moved:PED-01').locator('.issue-select').click();
  await expect(page.locator('#topdown [data-finding-id="moved:PED-01"]')).toHaveClass(/is-selected/);
  await expect(page.locator('#selection-label')).toBeVisible();
  await expect(page.locator('#selection-label')).toHaveText('PED-01 moved 1.20 m');

  const path = testInfo.outputPath('topdown-fallback.png');
  await page.locator('#viewer').screenshot({ path });
  await testInfo.attach('Top-down fallback', { path, contentType: 'image/png' });
});

test('importing the demo manifests through the form creates a review with the same findings', async ({ page }) => {
  await page.goto('/');
  await page.locator('#planned-file').setInputFiles(`${DEMO_DIR}planned.json`);
  await page.locator('#observed-file').setInputFiles(`${DEMO_DIR}observed.json`);
  await page.locator('#review-title').fill('Imported boutique survey');
  await page.locator('#import-form button[type="submit"]').click();
  await page.waitForURL(/\/r\/[0-9a-f]{32}$/);

  await expect(page.locator('.review-title')).toHaveText('Imported boutique survey');
  await expectSeededFindings(page);
  await expect(page.locator('#open-count')).toHaveText('3');
  await expect(page.locator('#import-error')).toHaveCount(0);
});
