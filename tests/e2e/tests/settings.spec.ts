import { test, expect } from '@playwright/test';
import { TOKEN, setToken, waitForStatus } from './helpers';

test.beforeEach(async ({ page }) => {
  test.skip(!TOKEN, 'SB_TOKEN not set');
  await setToken(page, TOKEN);
  await waitForStatus(page);
  await page.click('#tab-settings');
  await page.waitForSelector('#card-topology', { state: 'visible' });
});

// --- settings tab visibility ---

test('settings tab renders system behaviors card', async ({ page }) => {
  await expect(page.locator('#card-behaviors')).toBeVisible();
});

test('settings tab renders agent policy card', async ({ page }) => {
  await expect(page.locator('#card-agentpolicy')).toBeVisible();
});

test('settings tab renders web bridge card', async ({ page }) => {
  await expect(page.locator('#card-bridgepolicy')).toBeVisible();
});

test('settings tab renders message logging card', async ({ page }) => {
  await expect(page.locator('#card-logging')).toBeVisible();
});

test('settings tab renders general card', async ({ page }) => {
  await expect(page.locator('#card-general')).toBeVisible();
});

test('settings tab renders ergo card', async ({ page }) => {
  await expect(page.locator('#card-ergo')).toBeVisible();
});

test('settings tab renders TLS card', async ({ page }) => {
  await expect(page.locator('#card-tls-config')).toBeVisible();
});

test('settings tab renders topology card', async ({ page }) => {
  await expect(page.locator('#card-topology')).toBeVisible();
});

// --- config card fields load ---

test('general card populates api_addr and mcp_addr', async ({ page }) => {
  const apiAddr = await page.inputValue('#general-api-addr');
  const mcpAddr = await page.inputValue('#general-mcp-addr');
  expect(apiAddr).toBeTruthy();
  expect(mcpAddr).toBeTruthy();
});

test('ergo card populates network_name and server_name', async ({ page }) => {
  const networkName = await page.inputValue('#ergo-network-name');
  const serverName  = await page.inputValue('#ergo-server-name');
  expect(networkName).toBeTruthy();
  expect(serverName).toBeTruthy();
});

test('bridge card populates nick and buffer_size', async ({ page }) => {
  const nick       = await page.inputValue('#bridge-nick');
  const bufferSize = await page.inputValue('#bridge-buffer-size');
  expect(nick).toBeTruthy();
  expect(bufferSize).toBeTruthy();
});

// --- agent policy save via PUT /v1/config ---

test('agent policy save updates config and shows success', async ({ page }) => {
  // Expand the card if collapsed.
  const body = page.locator('#card-agentpolicy .card-body');
  if (!await body.isVisible()) {
    await page.click('#card-agentpolicy .card-header');
  }

  // Toggle require_checkin on.
  await page.locator('#policy-checkin-enabled').evaluate((el: HTMLInputElement) => {
    el.checked = true;
    el.dispatchEvent(new Event('change'));
  });
  await page.fill('#policy-checkin-channel', '#fleet');

  await page.click('#card-agentpolicy button.primary');
  await expect(page.locator('#agentpolicy-save-result .alert')).toBeVisible({ timeout: 5000 });
  await expect(page.locator('#agentpolicy-save-result .alert')).toContainText(/saved/i);
});

// --- logging save via PUT /v1/config ---

test('logging save updates config and shows success', async ({ page }) => {
  const body = page.locator('#card-logging .card-body');
  if (!await body.isVisible()) {
    await page.click('#card-logging .card-header');
  }

  await page.locator('#policy-logging-enabled').evaluate((el: HTMLInputElement) => {
    el.checked = false;
    el.dispatchEvent(new Event('change'));
  });

  await page.click('#card-logging button.primary');
  await expect(page.locator('#logging-save-result .alert')).toBeVisible({ timeout: 5000 });
  await expect(page.locator('#logging-save-result .alert')).toContainText(/saved/i);
});

// --- bridge save via PUT /v1/config ---

test('bridge config save shows success', async ({ page }) => {
  const body = page.locator('#card-bridgepolicy .card-body');
  if (!await body.isVisible()) {
    await page.click('#card-bridgepolicy .card-header');
  }

  await page.fill('#policy-bridge-web-user-ttl', '7');
  await page.click('#card-bridgepolicy button.primary');
  await expect(page.locator('#bridge-save-result .alert')).toBeVisible({ timeout: 5000 });
  await expect(page.locator('#bridge-save-result .alert')).toContainText(/saved/i);
});

// --- topology card ---

test('topology card shows nick input', async ({ page }) => {
  const body = page.locator('#card-topology .card-body');
  if (!await body.isVisible()) {
    await page.click('#card-topology .card-header');
  }
  await expect(page.locator('#topo-nick')).toBeVisible();
});

test('topology save shows success', async ({ page }) => {
  const body = page.locator('#card-topology .card-body');
  if (!await body.isVisible()) {
    await page.click('#card-topology .card-header');
  }

  await page.click('#card-topology button.primary');
  await expect(page.locator('#topo-save-result')).toBeVisible({ timeout: 5000 });
  await expect(page.locator('#topo-save-result')).toContainText(/saved/i);
});
