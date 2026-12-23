# Connectors

<!-- agent-help: Connectors -->
Connectors give `call_service` a named address, identity reference, and method allowlist. Add the credential in **Settings › Keys and sign-ins**, then ask Agent_b to add the connector and approve its connector card. Saved connectors appear in **Settings › Keys and sign-ins → Connectors**.
<!-- /agent-help -->

<!-- agent-help: Credentials -->
An absolute HTTPS service URL uses the key or sign-in saved for its exact origin. Add a key in **Settings › Keys and sign-ins → Add a key or sign-in → Paste a key from a website**, and enter each website it works on, one per line. Logins accept `user@host` or `user@host:port`, one per line. A named connector can still select its credential explicitly. An address can be listed by one credential. **Ask before use** applies to credentials selected by address as well as to named bindings.

Choose **Login** for a username and password or **Sign-in** for a supported account. Enter a static key or password directly in Settings. A stored key needs its name, origin and key value. Client registration belongs to custom sign-in settings.
<!-- /agent-help -->

## Gmail read-only

First add a Google credential for the exact origin `https://gmail.googleapis.com` with scope `https://www.googleapis.com/auth/gmail.readonly`. Then add this connector, replacing `<name>` with that credential's name:

```json
{
  "name": "gmail",
  "kind": "http",
  "base_url": "https://gmail.googleapis.com",
  "auth": "google:<name>",
  "allowed_methods": ["GET"],
  "allowed_headers": ["X-Confirmation"]
}
```

The ledger skill uses only `messages.list` and `messages.get`. The `GET` allowlist makes every modifying Gmail endpoint unavailable to it.

## How the agent reaches Microsoft

The agent reaches Microsoft one way: a service call to a Microsoft address, which Agent_b signs with the saved sign-in for that address. Agent_b attaches the token; the model and scripts never receive it. One-off PowerShell through `shell` and `run_script` runs as the agent's Windows account, and no stored value is placed in it. Persistent PowerShell sessions were removed (item 30d).
