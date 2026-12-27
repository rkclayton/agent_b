import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { splitSource } from "../../tests/split-sources.mjs";

const chat = splitSource("chat.js");
const shell = readFileSync(new URL("./shell.js", import.meta.url), "utf8");
const robot = readFileSync(new URL("./agent-robot.js", import.meta.url), "utf8");
const chatStyles = readFileSync(new URL("../css/chat.css", import.meta.url), "utf8");
const sharedStyles = readFileSync(new URL("../css/tokens.css", import.meta.url), "utf8");
const styles = `${chatStyles}\n${sharedStyles}`;

test("one shared drawing replaces the old image in both places 2tj", () => {
  assert.match(shell, /createAgentRobot\(document, \{ place: "shell" \}\)/);
  assert.match(chat, /createAgentRobot\(document, \{ place: "chat" \}\)/);
  assert.equal([...robot.matchAll(/<svg /g)].length, 1);
  assert.doesNotMatch(`${shell}\n${chat}`, /agent\.svg|chat-run-robot-eyes/);
});

test("the empty chat well uses the shared robot and the exact occasional stir 2v7", () => {
  assert.match(chat, /createAgentRobot\(document, \{ place: "well" \}\)/);
  assert.doesNotMatch(chat, /createElement\("img"\)[\s\S]{0,160}operator-off-48\.png/);
  assert.match(robot, /place === "well" \? "well-robot"/);
  for (const exact of [
    ".well-robot{width:48px;height:48px;color:var(--signal)}",
    ".well-robot .agent-robot-line,.well-robot .agent-robot-shell,.well-robot .agent-robot-mouth{stroke:var(--line)}",
    ".well-robot .agent-robot-eyes{animation:agent-robot-stir-glance 47s linear infinite}",
    ".well-robot .agent-robot-eye{animation:agent-robot-stir-blink 47s linear infinite}",
    ".well-robot .agent-robot-head{animation:agent-robot-stir-tilt 47s ease-in-out infinite}",
    ".well-robot .agent-robot-lamp{fill:var(--well);stroke:var(--signal);stroke-width:1.1;animation:agent-robot-stir-lamp 47s ease-in-out infinite}",
    "@keyframes agent-robot-stir-glance{0%,94.9%,100%{transform:translateX(0)}96%{transform:translateX(-1.3px)}97.6%{transform:translateX(1.3px)}98.8%{transform:translateX(0)}}",
    "@keyframes agent-robot-stir-blink{0%,94.9%,98.2%,98.8%,99.4%,100%{transform:scaleY(1)}98.5%,99.1%{transform:scaleY(.12)}}",
    "@keyframes agent-robot-stir-tilt{0%,94.9%,99.6%,100%{transform:rotate(0)}97%{transform:rotate(-7deg)}98.6%{transform:rotate(0)}}",
    "@keyframes agent-robot-stir-lamp{0%,94.9%,100%{fill:var(--well);stroke-width:1.1}95.6%,98.9%{fill:var(--signal);stroke-width:0}}",
  ]) assert.ok(sharedStyles.includes(exact), exact);
  assert.match(sharedStyles, /@media \(prefers-reduced-motion:reduce\)\{\.agent-robot \*\{animation:none!important\}/);
});

test("compacting uses the exact press and crush pose and reduced motion hides its bar 2uv", () => {
  assert.match(robot, /<svg[^>]*><path class="agent-robot-press" d="M6\.25 \.75h7\.5"\/>/);
  for (const exact of [
    ".agent-robot-press{display:none;fill:none;stroke:var(--mute);stroke-width:1.5;stroke-linecap:round;transform-box:fill-box;transform-origin:center}",
    "@keyframes agent-robot-press{0%,12%{transform:translateY(0)}34%{transform:translateY(1.4px)}52%,62%{transform:translateY(9.2px)}78%{transform:translateY(-.6px)}100%{transform:translateY(0)}}",
    "@keyframes agent-robot-crush{0%,12%{transform:scale(1,1)}34%{transform:scale(1.02,.96)}52%,62%{transform:scale(1.16,.4)}78%{transform:scale(.97,1.07)}100%{transform:scale(1,1)}}",
    "@keyframes agent-robot-squint{0%,30%{transform:scaleY(1)}52%,62%{transform:scaleY(.18)}80%,100%{transform:scaleY(1)}}",
    "@keyframes agent-robot-flatten{0%,30%{transform:scaleX(1)}52%,62%{transform:scaleX(1.45)}80%,100%{transform:scaleX(1)}}",
  ]) assert.ok(sharedStyles.includes(exact), exact);
  assert.match(sharedStyles, /@media \(prefers-reduced-motion:reduce\)\{\.agent-robot \*\{animation:none!important\}\.agent-robot\[data-doing=compacting\] \.agent-robot-press\{display:none\}\}/);
});

test("the running robot is live state, present only while a run is live", () => {
  // Bound to the live activity line, which is empty unless run.status is running.
  assert.match(chat, /const running = !!activity && !activeWorkRendered;/);
  // rel-1.42.0 (2o2): the robot node is built once and kept; it takes its class
  // only while a run is live and is hidden on every other condition.
  assert.match(chat, /if \(running && !promptOnly\) \{[\s\S]{0,400}updateAgentRobot/);
  assert.match(chat, /setProperty\(composerRobot, "hidden", !running \|\| promptOnly\)/);
});

test("the running robot takes the strip's existing height and adds no chrome", () => {
  assert.match(styles, /\.chat-live-robot\{[^}]*width:16px[^}]*height:16px/);
  const notice = styles.match(/\.chat-notice \{([^}]+)\}/);
  assert.ok(notice, "no .chat-notice rule");
  // 12px glyph inside the strip's existing 16px line box: no reflow, no growth.
  assert.match(notice[1], /min-height: 16px/);
  assert.match(notice[1], /line-height: 16px/);
  assert.match(notice[1], /display: flex/);
});

test("the running robot uses palette tokens only and no glow", () => {
  assert.match(styles, /\.agent-robot\.running\{color:var\(--signal\)\}/);
  assert.match(styles, /\.agent-robot\.waiting,\.agent-robot\.offline\s*\{color:var\(--alarm\)\}/);
  const block = styles.slice(styles.indexOf(".agent-robot{"), styles.indexOf("@media (prefers-reduced-motion:reduce)"));
  assert.doesNotMatch(block, /#[0-9a-fA-F]{3,6}/, "no raw hex on the run robot");
  assert.doesNotMatch(block, /box-shadow:[^;]*rgba/, "no glow");
  assert.doesNotMatch(block, /scaleX\(-1\)|translateY\(-1px\)/, "no flip or hop");
});

test("the live robot and chat list use the signal palette", () => {
  assert.match(styles, /\.chat-list \.chat-list-working \{[^}]*color:var\(--signal\)/);
  assert.match(styles, /\.chat-list-name\.offline \{[^}]*color:var\(--alarm\)/);
  assert.match(styles, /\.agent-robot-eye\s*\{[^}]*fill:currentColor/);
  // The class the renderer picks mirrors chatState's own vocabulary.
  assert.match(chat, /model_unreachable \? "offline" :[\s\S]{0,120}"waiting" : "running"/);
});

test("reduced motion freezes the robot without removing it", () => {
  const reduced = styles.slice(styles.indexOf("@media (prefers-reduced-motion: reduce)"));
  assert.match(reduced, /animation-duration: 0ms !important/);
  // The robot lives inside .chat-page and is not .app-shell, so the blanket rule
  // reaches it. Nothing hides it: the frame stays, the motion stops.
  assert.match(reduced, /\.agent-robot \*\{animation:none!important\}/);
});

test("the two placements have different blink rhythms and only transform or opacity moves 2tj", () => {
  assert.match(styles, /\.shell-app-robot\{[^}]*--agent-robot-blink:5\.3s/);
  assert.match(styles, /\.chat-live-robot\{[^}]*--agent-robot-blink:4\.1s/);
  for (const body of styles.matchAll(/@keyframes agent-robot-[^{]+\{([^@]+?)(?=@keyframes|@media|$)/gs)) {
    assert.doesNotMatch(body[1], /(?:^|[;{])(?:left|right|top|bottom|width|height|margin|padding):/);
  }
});

test("the live line's own text is unchanged beside the glyph", () => {
  assert.match(chat, /composerText\.className = "chat-notice-text";/);
  assert.match(chat, /setText\(composerText, message\);/);
});
