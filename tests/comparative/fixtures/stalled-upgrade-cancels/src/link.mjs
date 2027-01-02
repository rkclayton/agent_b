// Asks a peer to take over a transfer, and waits for its answer.
import { EventEmitter } from "node:events";

export class Link extends EventEmitter {
  send(message) { this.sent = (this.sent || []).concat(message); }
}

export function upgrade(link, options = {}) {
  link.send("upgrade");
  // The peer's answer is the only thing that ends the wait.
  return new Promise((resolve) => link.on("upgraded", () => resolve("upgraded")));
}
