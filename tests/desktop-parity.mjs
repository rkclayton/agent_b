import { checkDesktopWindow } from "./desktop-window.mjs";
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { tmpdir } from 'node:os';
import { start } from './ui-harness.mjs';
import { removeTreeWithinAllowedRoots } from '../tools/removal-guard.mjs';

const [exe, directory] = process.argv.slice(2);
assert.ok(exe && directory, 'usage: node tests/desktop-parity.mjs EXE DIRECTORY');
const output = resolve(directory);
const fixture = await mkdtemp(join(tmpdir(), 'agentb-parity-'));
await mkdir(output, { recursive: true });
const harness = await start({ exe, appRoot: '.', data: fixture, nativeDesktop: true, viewport: { width: 1280, height: 860 }, readyTimeout: 60000 });
const inventory = {};
try {
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat?setup=skip`);
  await page.locator('#chat-task').fill('Example message');
  await page.locator('#chat-send').click();
  await page.locator('#chat-log').getByText('ui harness reply', { exact: false }).waitFor();
  await page.screenshot({ path: join(output, 'chat.png'), animations: 'disabled' });
  await page.evaluate(() => document.dispatchEvent(new CustomEvent('settings.open', { detail: { section: 'agents' } })));
  await page.locator('#settings-page').waitFor();
  const sections = await page.locator('.settings-nav button[data-action="settings-section"]').evaluateAll(nodes => nodes.map(node => node.dataset.id));
  assert.ok(sections.length > 0);
  for (const id of sections) {
    await page.locator(`.settings-nav [data-id="${id}"]`).click();
    const content = page.locator('.settings-content');
    await content.waitFor();
    // Allow asynchronously loaded Settings values to settle before documenting them.
    await page.waitForTimeout(500);
    inventory[id] = await content.evaluate(root => ({
      text: root.innerText,
      controls: [...root.querySelectorAll('input, select, textarea, button')].filter(node => node.checkVisibility()).map(node => ({
        field: node.dataset.path || node.dataset.serverField || node.dataset.action || node.id || node.getAttribute('aria-label') || node.textContent.trim(),
        type: node.getAttribute('role') || node.tagName.toLowerCase(),
        label: node.getAttribute('aria-label') || node.textContent.trim(),
        options: node.matches('select') ? [...node.options].map(option => option.textContent) : undefined,
        disabled: node.disabled,
      })),
    }));
    const scrollers = await page.locator('#settings-page *').evaluateAll(nodes => nodes.filter(node => node.checkVisibility() && node.clientHeight > 0 && /auto|scroll/.test(getComputedStyle(node).overflowY) && node.scrollHeight > node.clientHeight + 2).map(node => ({ id: node.id, className: node.className, max: node.scrollHeight - node.clientHeight, step: Math.max(100, node.clientHeight - 40) })));
    let part = 1;
    await page.screenshot({ path: join(output, `${id}-${part}.png`), animations: 'disabled' });
    for (const scroll of scrollers) {
      for (let y = scroll.step; y < scroll.max + scroll.step; y += scroll.step) {
        await page.evaluate(({ scroll, y }) => {
          const node = scroll.id ? document.getElementById(scroll.id) : [...document.querySelectorAll('#settings-page *')].find(n => n.className === scroll.className);
          if (node) node.scrollTop = Math.min(y, scroll.max);
        }, { scroll, y });
        await page.screenshot({ path: join(output, `${id}-${++part}.png`), animations: 'disabled' });
      }
    }
  }
  await writeFile(join(output, 'inventory.json'), JSON.stringify({ platform: process.platform, commit: process.env.GITHUB_SHA || '', sections: inventory }, null, 2));
  await page.close();
  await checkDesktopWindow(exe, fixture, output);
} finally {
  await harness.stop();
  removeTreeWithinAllowedRoots(fixture, [tmpdir()], "desktop parity cleanup");
}
