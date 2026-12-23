# The score of a local model

Formula version: 1

The quick test measures five things on the machine the model runs on. The score, 0 to 100, is one formula over those five measurements and nothing else. The measurements are the facts. The number only sums them up. Remote and API models get no score.

| Factor | Weight | 0% at | 100% at | How it is measured | Why it counts |
|---|---|---|---|---|---|
| Speed | 30% | 2 tokens a second | 60 tokens a second | One streamed reply of up to 128 tokens: tokens after the first, over the time they took | Most of a task's waiting is the model writing |
| First answer | 20% | 30 seconds | 0.5 seconds | The time to the first token of that reply, after a prompt of about 1,500 tokens that no cache holds | It is paid again at every step |
| Room to think | 15% | 4k tokens | 128k tokens | The context window the server reports, or the saved context size where it reports none | A small window ends or squeezes long work |
| Tool use | 25% | 0 of 10 | 10 of 10 | Ten scripted requests, each of which needs one well-formed call of the offered tool | An agent acts only through tools |
| Memory left | 10% | 0.5 GB | 8 GB | Free memory where the model runs, with the model loaded: the graphics card's or the PC's | With none left, the model or other programs stall |

## The formula

1. Each measurement becomes a share from 0 to 1. Speed, first answer, room to think and memory use a logarithmic scale between the two ends above, because going from 5 to 10 tokens a second matters far more than going from 50 to 55. For first answer, less is better.
2. Tool use is the share of calls that were right, raised to the third power. Even a small task needs about three calls in a row to work: at 9 in 10 that happens 73% of the time, at 5 in 10 only 13%.
3. The score is 100 times the weighted geometric mean of the five shares. A share under 0.01 counts as 0.01.

A geometric mean is used so that a strong factor cannot hide a failing one. A fast model that gets no tool call right scores 32, where a plain average would give it 75.

## What it does not say

- Tool use is ten calls, so it moves in steps of 10%. A difference of one call between two tests can be chance.
- It checks the form of a tool call, not whether the model thinks well. It says nothing about the quality of the answers.
- The test always measures after the model has loaded. Loading time is not in the score; telemetry says whether the test had to load it.
- A model split between the graphics card and the PC's memory is measured on the graphics card.
- If any of the five cannot be measured, there is no score. The ones that were measured are still shown.
- The weights and the ends are judgement, not findings. Telemetry sends the version and each factor as a band, so the score can be checked against how runs on that install then end. Any change to a weight or an end is a new version.
