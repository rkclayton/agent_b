// Rebuild the fixed overlay from the last unfiltered grey and alpha map.
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { decodePNG, encodePNG } from "../tests/png.mjs";

const path = "web/assets/etching.png";
const source = execFileSync("git", ["show", "2533efa714ffaee2d9ccc6c92437a192b63cbf74:" + path],
  { windowsHide: true, maxBuffer: 16 << 20 });
const image = decodePNG(source);
const data = Buffer.alloc(image.width * image.height * 2);
for (let i = 0; i < image.data.length; i += 4) {
  data[i / 2] = image.data[i];
  data[i / 2 + 1] = Math.round(Math.min(18, Math.max(0, image.data[i + 3] - 6)) * 30 / 18);
}
writeFileSync(path, encodePNG({ ...image, data, grey: true }));
