// A streaming response has exactly one WAV per requested chunk. Older
// engines answer with a single WAV for the first chunk only.
export const speechClips = async function* (chunks, voice, synthesize, signal, streaming) {
  for (let i = 0; i < chunks.length;) {
    const body = {...chunks[i], voice};
    if (streaming && i + 1 < chunks.length) {
      const following = [];
      let bytes = new globalThis.TextEncoder().encode(body.text).length;
      for (let j = i + 1; j < Math.min(i + 32, chunks.length); j++) {
        bytes += new globalThis.TextEncoder().encode(chunks[j].text).length;
        if (bytes > 4000) break;
        following.push(chunks[j]);
      }
      if (following.length) body.following = following;
    }
    const reply = await synthesize(body, signal);
    if (!reply?.getReader) {
      i++;
      yield {wav:reply};
      continue;
    }
    const reader = reply.pipeThrough(new globalThis.TextDecoderStream()).getReader();
    const end = i + 1 + (body.following?.length || 0);
    let pending = "";
    try {
      for (;;) {
        const {done, value} = await reader.read();
        if (done) break;
        const lines = (pending + value).split("\n");
        pending = lines.pop();
        for (const line of lines) {
          if (!line) continue;
          const frame = JSON.parse(line);
          if (frame.error) throw new Error(frame.error);
          const binary = atob(frame.audio);
          const data = new Uint8Array(binary.length);
          for (let j=0; j<data.length; j++) data[j] = binary.charCodeAt(j);
          i++;
          yield {wav:data.buffer, streamed:true};
        }
      }
      if (i !== end) throw new Error("Kokoro playback ended early. Select Speak to retry.");
    } finally { await reader.cancel(); }
  }
};

export const speechSpeeds = ["0.75", "1", "1.25", "1.5", "1.75", "2"];

export function speechRate(value) {
  return speechSpeeds.includes(String(value)) ? Number(value) : 1;
}

// Waveform similarity overlap-add. Move the centre of the search using
// absolute time so phase adjustments never accumulate into a speed error.
// Copy samples at their original spacing, crossfading aligned waveforms.
export function stretchSpeech(input, sampleRate, rate) {
  if (rate === 1) return input;
  const output = new globalThis.Float32Array(Math.round(input.length / rate));
  const hop = Math.min(Math.round(sampleRate * .020), Math.floor(input.length / 2));
  if (!hop) return output;
  const search = Math.round(sampleRate * .012);
  const stride = Math.max(1, Math.floor(sampleRate / 6000));
  const blend = Float32Array.from({length: hop}, (_, i) => .5 - .5 * Math.cos(Math.PI * i / hop));
  output.set(input.subarray(0, Math.min(output.length, 2 * hop)));
  for (let at = hop; at < output.length; at += hop) {
    const size = Math.min(hop * 2, output.length - at);
    const overlap = Math.min(hop, size);
    const centre = Math.min(input.length - size, Math.round(at * rate));
    const lo = Math.max(0, centre - search);
    const hi = Math.min(input.length - size, centre + search);
    let best = centre, score = 0;
    // Search downsampled waveforms, then refine to the nearest sample.
    function compare(offset) {
      let dot = 0, energy = 1e-10;
      for (let i = 0; i < overlap; i += stride) {
        const x = input[offset + i];
        dot += x * output[at + i];
        energy += x * x;
      }
      const weight = 1 - .1 * Math.abs(centre - offset) / search;
      const match = weight * dot / Math.sqrt(energy);
      if (match > score) { score = match; best = offset; }
    }
    for (let j = lo; j <= hi; j += stride) compare(j);
    const coarse = best;
    for (let j = Math.max(lo, coarse - stride); j <= Math.min(hi, coarse + stride); j++) compare(j);
    for (let i = 0; i < overlap; i++) {
      output[at + i] += blend[i] * (input[best + i] - output[at + i]);
    }
    output.set(input.subarray(best + overlap, best + size), at + overlap);
  }
  // The generated pauses normally end in silence. Taper any remaining
  // nonzero samples at a piece boundary to avoid a step at the join.
  const fade = Math.min(Math.ceil(sampleRate * .002), output.length >> 1);
  for (let i = 0; i < fade; i++) {
    output[i] *= i / fade;
    output[output.length - 1 - i] *= i / fade;
  }
  return output;
}

export function speechBuffer(audio, buffer, rate) {
  if (rate === 1) return buffer;
  // Kokoro produces mono PCM.
  const data = stretchSpeech(buffer.getChannelData(0), buffer.sampleRate, rate);
  const result = audio.createBuffer(1, data.length, buffer.sampleRate);
  result.copyToChannel(data, 0);
  return result;
}
