# Cards

Everything that asks, warns, confirms or opens over agent_b is one card. In the app `web/js/card.js` draws it and `web/css/card.css` styles it. The phones draw the same card to the same rules.

## Shape

From top to bottom, and nothing else:

1. A small line in capitals: who is speaking.
2. One sentence, the headline.
3. One box for the details. Numbers go here with a label each, never in the sentence. A long text shows its start, and Details shows the rest.
4. Why it is asking, only when outside content is the reason.
5. The card's own content, if it has any: a field, a file, a page of text.
6. The choices.

## Places

- The main choice is first, in solid green.
- Other choices are outlined, after it.
- The choice that refuses is alone on the right, in red text.
- ✕ is at the top right, only where closing without an answer is allowed.
- **The one exception:** when the main choice removes or ends something it is solid red, and Cancel is outlined beside it. Nothing else is ever solid red.

## Kinds

| Kind | When | Who line | Words |
|---|---|---|---|
| `permission` | The agent needs a yes before it goes on | agent_b wants to … | Allow once / For this chat / Always: … / Deny. Instructions: Apply / Dismiss. A loop check: Continue / Stop |
| `question` | The agent asks something | agent_b asks | The choices it offers, then Send / Simplify / Skip, and ✕ |
| `advice` | The app noticed something that can be better | agent_b noticed, or agent_b stopped | The action / Don't show again / Not now. Wait or Leave it where that says it better |
| `stop` | A run stopped and can go on | agent_b stopped | Continue |
| `confirm` | You started something that needs a yes or a name | You asked to | The action / Cancel |
| `dialog` | A window over the app: a form, a file, a source, a page of text | What it is | Its own action, and ✕ |

## Not a card

A menu of commands, a line in the chat that asks nothing, and a Settings page's own groups.

## Adding one

Use a kind above. A new kind is a new row here and in `cardKinds` in the same change. The tests fail on a card, popover or dialog drawn anywhere else, and on a kind this page does not list.

## Simplify

Permission, job, loop and outside-content review cards place Simplify after the choices and before refusal. Keep the target visible. Above it show Does, Changes and Why, followed by “Written by the model. It can be wrong. What runs is the line below.” Simplifying leaves the card pending and cancels the job clock. On failure offer retry. A question still asks again.

## Agent identity

Use the chat’s agent name on requests, decisions and notifications. Job cards identify the asking chat and the receiving agent. Keep the full request and hop count in Details. Product notices still use agent_b.
