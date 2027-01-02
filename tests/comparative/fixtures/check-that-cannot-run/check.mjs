// Reads the live configuration, then reports.
import fs from "node:fs";

const config = JSON.parse(fs.readFileSync("config/live.json", "utf8"));
console.log("checked", config.pages.length, "pages");
