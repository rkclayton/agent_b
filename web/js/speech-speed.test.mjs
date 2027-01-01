import test from "node:test";
import assert from "node:assert/strict";
import {speechClips, speechRate, speechSpeeds, stretchSpeech} from "./speech-speed.js";
import {createSpeech} from "./response-actions.js";

test("speed defaults to Normal and tracks voice changes independently", () => {
  assert.equal(speechRate(undefined), 1);
  assert.equal(speechRate(""), 1);
  assert.equal(speechRate("9"), 1);
  const rates = [];
  const speech = createSpeech({
    SpeechSynthesisUtterance: class {},
    speechSynthesis: { getVoices: () => [{name:"Windows", localService:true}], cancel(){},
      speak(utterance) { rates.push(utterance.rate); utterance.onend(); } },
  });
  for (const speed of speechSpeeds) {
    speech.selectVoice("Windows", speed);
    speech.speak("a", "Read this.");
  }
  assert.deepEqual(rates, [.75, 1, 1.25, 1.5, 1.75, 2]);
});

test("changing Kokoro speed keeps pitch and scales pauses and audio together", () => {
  const hz = 24000;
  const input = Float32Array.from({length: hz * 2}, (_, i) =>
    i < hz ? Math.sin(2 * Math.PI * i * 220 / hz) : 0);
  for (const speed of speechSpeeds.map(Number)) {
    const result = stretchSpeech(input, hz, speed);
    assert.equal(result.length, Math.round(input.length / speed));
    if (speed === 1) assert.equal(result, input);
    const heard = result.subarray(hz * .1 / speed, hz * .9 / speed);
    let cycles = 0;
    for (let i=1; i<heard.length; i++) if (heard[i-1] < 0 && heard[i] >= 0) cycles++;
    assert.ok(Math.abs(cycles * hz / heard.length - 220) < 3, speed);
    assert.ok(result.subarray(Math.ceil(hz / speed + .06 * hz)).every(x => x === 0));
  }
});

test("Kokoro sends ordinary text and schedules the next piece at the scaled boundary", async () => {
  const scheduled = [], requests = [];
  class AudioContext {
    currentTime = 0;
    async resume() {}
    close() {}
    async decodeAudioData() { return {sampleRate:24000,length:24000,getChannelData:()=>new Float32Array(24000)}; }
    createBuffer(_, length, sampleRate) { return {length,duration:length / sampleRate,copyToChannel(){}}; }
    createBufferSource() { return { connect(){}, start(at){ scheduled.push(at); }, stop(){ this.onended(); } }; }
  }
  const speech = createSpeech({AudioContext});
  speech.configureKokoro(async body => { requests.push(body); });
  speech.selectVoice("kokoro:af_bella","2");
  speech.speak("a","First.\nSecond.");
  await new Promise(resolve=>setImmediate(resolve));
  assert.deepEqual(scheduled,[.015,.515]);
  assert.deepEqual(requests.map(r=>Object.keys(r).sort()),Array(2).fill(["end","text","voice"]));
  speech.stop();
  assert.equal(speech.speakingID(),null);
});
test("a full speech batch handles split frames, retained pauses and single WAV fallback", async () => {
  const chunks = Array.from({length:33}, (_,i) => ({text:String(i),end:"row"}));
  const calls = [], clips = [];
  const synth = async body => {
    const all = [body,...(body.following||[])];
    calls.push(all.length);
    if (all.length === 1) return Uint8Array.of(Number(body.text)).buffer;
    const bytes = new TextEncoder().encode(all.map(p=>JSON.stringify({audio:btoa(String.fromCharCode(Number(p.text)))})+"\n").join(""));
    return new ReadableStream({start(controller) {
      for(let i=0;i<bytes.length;i+=7) controller.enqueue(bytes.slice(i,i+7));
      controller.close();
    }});
  };
  for await(const clip of speechClips(chunks,"af_heart",synth,new AbortController().signal,true)) clips.push(new Uint8Array(clip.wav)[0]);
  assert.deepEqual(calls,[32,1]);
  assert.deepEqual(clips,chunks.map(p=>Number(p.text)));
  let count = 0;
  for await (const clip of speechClips(chunks.slice(0,3),"af_heart",async body => body.text,null,true)) {
    assert.equal(clip.wav,String(count++));
  }
  assert.equal(count,3);
});
