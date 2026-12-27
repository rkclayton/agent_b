// Item 38h: both Agent_b.ico files are the one drawing in web/assets/mark.svg, rendered by the
// browser at every size Windows asks for. `node tools/build-icon.mjs` writes them; `--check` renders
// the drawing again and fails when any entry's pixels differ from it.
import { readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { bindTestProcesses, windowsTestBrowserArgs } from "./test-process-job.mjs";

export const iconSizes = [16, 20, 24, 32, 40, 48, 64, 128, 256];
const root = join(dirname(fileURLToPath(import.meta.url)), "..");
export const iconFiles = [join(root, "web", "assets", "Agent_b.ico"), join(root, "cmd", "harness", "Agent_b.ico")];

// render returns each size's RGBA pixels and PNG bytes; given PNG entries, it decodes those too
async function render(svg, entries = []) {
  await bindTestProcesses();
  const { chromium } = await import("@playwright/test");
  const browser = await chromium.launch({ channel: "msedge", headless: true, args: windowsTestBrowserArgs });
  try {
    const page = await browser.newPage();
    return await page.evaluate(async ({ svg, sizes, entries }) => {
      const load = (src) => new Promise((done, fail) => { const image = new Image(); image.onload = () => done(image); image.onerror = fail; image.src = src; });
      const draw = async (src, size) => {
        const canvas = Object.assign(document.createElement("canvas"), { width: size, height: size });
        const context = canvas.getContext("2d");
        context.drawImage(await load(src), 0, 0, size, size);
        return { pixels: [...context.getImageData(0, 0, size, size).data], png: canvas.toDataURL("image/png").split(",")[1] };
      };
      const drawing = `data:image/svg+xml;base64,${btoa(svg)}`;
      const out = [];
      for (const [index, size] of sizes.entries()) {
        out.push({ size, ...(await draw(drawing, size)), ...(entries[index] && { entry: (await draw(`data:image/png;base64,${entries[index]}`, size)).pixels }) });
      }
      return out;
    }, { svg, sizes: iconSizes, entries });
  } finally {
    await browser.close();
  }
}

export function readIcon(bytes) {
  const entries = [];
  for (let index = 0; index < bytes.readUInt16LE(4); index++) {
    const at = 6 + index * 16, length = bytes.readUInt32LE(at + 8), offset = bytes.readUInt32LE(at + 12);
    entries.push({ size: bytes[at] || 256, png: bytes.subarray(offset, offset + length) });
  }
  return entries;
}

function writeIcon(images) {
  const header = Buffer.alloc(6 + images.length * 16);
  header.writeUInt16LE(1, 2);
  header.writeUInt16LE(images.length, 4);
  let offset = header.length;
  images.forEach(({ size, png }, index) => {
    const at = 6 + index * 16;
    header[at] = header[at + 1] = size % 256;
    header.writeUInt16LE(1, at + 4);
    header.writeUInt16LE(32, at + 6);
    header.writeUInt32LE(png.length, at + 8);
    header.writeUInt32LE(offset, at + 12);
    offset += png.length;
  });
  return Buffer.concat([header, ...images.map(({ png }) => png)]);
}

// checkIcon names each entry whose pixels differ from the drawing by more than rounding
export async function checkIcon(file) {
  const entries = readIcon(readFileSync(file));
  const rendered = await render(readFileSync(join(root, "web", "assets", "mark.svg"), "utf8"), entries.map(({ png }) => png.toString("base64")));
  const wrong = [];
  if (entries.map(({ size }) => size).join() !== iconSizes.join()) wrong.push(`sizes ${entries.map(({ size }) => size).join()}`);
  for (const { size, pixels, entry } of rendered) {
    if (!entry || pixels.some((value, index) => Math.abs(value - entry[index]) > 2)) wrong.push(`${size}px`);
  }
  return wrong;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  if (process.argv.includes("--check")) {
    const wrong = (await Promise.all(iconFiles.map(async (file) => (await checkIcon(file)).map((what) => `${file}: ${what}`)))).flat();
    console.log(wrong.length ? wrong.join("\n") : "ICON: both files are the drawing at every size");
    process.exit(wrong.length ? 1 : 0);
  }
  const icon = writeIcon((await render(readFileSync(join(root, "web", "assets", "mark.svg"), "utf8"))).map(({ size, png }) => ({ size, png: Buffer.from(png, "base64") })));
  for (const file of iconFiles) writeFileSync(file, icon);
  console.log(`ICON: wrote ${iconSizes.length} sizes, ${icon.length} bytes, to both files`);
}
