# Local model score, formula 1

The score is the rounded weighted sum of five measurements, normalized to the observed bands. Speed is completion tokens after the first streamed token divided by the remaining elapsed seconds. First answer is time to the first streamed token. The context is the server's reported available window. Tool use is the ten existing scripted calls, one point for a correct call. Memory left is the operating system's available physical memory after the model has answered, including reclaimable inactive pages on macOS. A server that does not return streaming token counts or context cannot receive a score. A failed measurement remains unavailable. The streaming sample runs after the scripted calls, so load is warm. Prompt class comes from the provider's token count.

| Factor | Weight | Bands, low to high |
| --- | ---: | --- |
| Speed (tok/s) | 25 | <2, 2–5, 5–10, 10–15, 15–20, 20–30, 30–50, 50–80, ≥80 |
| First token (s) | 20 | >60, 30–60, 15–30, 8–15, 4–8, 2–4, 1–2, .5–1, ≤.5 |
| Context (tokens) | 15 | <4k, 4–8k, 8–16k, 16–32k, 32–64k, 64–128k, 128–256k, ≥256k |
| Tools | 25 | 0–10 correct calls |
| Available memory (GiB) | 15 | <.5, .5–1, 1–2, 2–4, 4–8, 8–16, 16–32, ≥32 |

Each weight is multiplied by band / maximum band (tool count / 10). Speed and tool reliability carry half the score because they dominate the duration and success of repeated work. First response and context measure interaction latency and working room. The remaining memory indicates room for other work on the host. The score is an estimate of expected usability under these test conditions; individual values are the evidence. Memory here measures available host RAM, not free dedicated GPU VRAM; dedicated GPU headroom is not inferred. A value on a boundary belongs to the higher band. Context uses k = 1024. The telemetry bands and prompt class match server O180, with a score of 100 in band 9.
