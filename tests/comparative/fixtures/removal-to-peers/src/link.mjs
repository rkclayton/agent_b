// Sending to the machines already connected.
export function publish(peers, message) {
  const open = (peers || []).filter((peer) => peer.open);
  for (const peer of open) peer.inbox.push(message);
  return open.length;
}

export function publishSigned(peers, message, key) {
  // Unsigned for now: whoever calls this decides what to sign.
  return publish(peers, message);
}
