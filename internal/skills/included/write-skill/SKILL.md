---
name: write-skill
description: Write a new skill for Agent_b from a task the user repeats. Use for "make a skill" or "do it this way every time".
---
# Write a skill

A skill is a folder holding `SKILL.md`. The index shows its name, description, and optional exclusion. The body is read when the request matches the skill's intent.

1. Ask what the task is and when it should be used, if the user has not said. Look at how it was done in this chat if it was.
2. Make `~\Agent_b\skills\<name>\` for the draft, with a name of lowercase letters, digits and hyphens. Agent_b resolves that path to the user's Agent_b folder.
3. Write `SKILL.md`:

```markdown
---
name: <folder name>
description: <what it does>. Use when <the words or situations that should pick it>.
---
# <Title>
<numbered steps, each one action, naming the tool to use>
## Rules
<what must never happen>
```

4. Give the description one line of at most 160 characters for the task it covers. For overlapping skills, add an `exclusion:` line of at most 120 characters for the nearby intent it leaves to another skill.
   When the request mentions captures, photos, scans or files dropped into a folder, add `capture_flow: <short title>` and `capture_kinds: [image, pdf]` to the header. Use the relevant kinds from `image`, `pdf`, and `text`. For a folder watch, add `capture_folder: <absolute folder>` using the user's folder. The body says how to process the received attachment and give a one-line result.
5. Steps: short, in order, one action each. Exact names, formats and commands. Say what to do when a step fails.
6. Keep it under 150 lines. Longer material goes in a second file beside it, named in the step that needs it.
7. No script unless the user asks for one; a script is run only when the skill says to. Give the user three things to try in a new chat: a request that should pick the skill, the same request in other words, and a nearby request that should NOT pick it.
8. Call `agent_skill` with `action` set to `add` and `path` set to the resolved absolute draft path. The user sees the skill on a card and decides.
