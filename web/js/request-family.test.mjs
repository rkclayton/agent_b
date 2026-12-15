import assert from "node:assert/strict";
import { readFile, readdir } from "node:fs/promises";
import test from "node:test";
import { REQUEST_FAMILIES, requestFamily } from "./request-family.js";

test("35e: the request families are the program's routes and the server's list, and nothing of a path leaves", async () => {
	const dir = new URL("../../internal/web/", import.meta.url);
	const routes = new Set();
	for (const name of (await readdir(dir)).filter((file) => file.endsWith(".go") && !file.endsWith("_test.go"))) {
		for (const match of (await readFile(new URL(name, dir), "utf8")).matchAll(/HandleFunc\("\/api\/([a-z0-9_-]+)/g)) routes.add(match[1]);
	}
	assert.deepEqual([...REQUEST_FAMILIES].sort(), [...routes].sort());
	const server = await readFile(new URL("ui_error_family.go", dir), "utf8");
	const listed = [...server.matchAll(/"([a-z0-9_-]+)": true/g)].map((match) => match[1]).filter((word) => word !== "other");
	assert.deepEqual(listed.sort(), [...REQUEST_FAMILIES].sort());
	assert.equal(requestFamily("/api/sessions/s-7/messages?q=acme"), "sessions");
	assert.equal(requestFamily("/api/state?session=s-7"), "state");
	assert.equal(requestFamily("/api/acme"), "other");
	assert.equal(requestFamily("/js/app.js"), "other");
});
