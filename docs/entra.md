# Microsoft Entra credentials

In **Settings › Keys and sign-ins**, choose **Add a key or sign-in**. Set **Type** to **Sign in with an account (Microsoft, Google)** and **Provider** to **Microsoft**. The form starts with **microsoft** as the name and **https://graph.microsoft.com** as the address. For Microsoft Graph, choose **Sign in with browser** and complete the browser prompts.

A chat that shows **Credential needed** opens the relevant Settings form. The same service call continues after you sign in. The chat and the tool cannot start or complete sign-in.

## How the agent reaches Microsoft

The agent reaches Microsoft one way: a service call to a Microsoft address, which agent_b signs with the saved sign-in for that address. agent_b attaches the token; the model and scripts never receive it. One-off PowerShell through `shell` and `run_script` runs as the agent's Windows account, and no stored value is placed in it.

## Use a custom public client

Create an app registration in the tenant that owns the target API:

1. Add a **Mobile and desktop applications** platform with the loopback redirect URI `http://localhost`. agent_b uses an available loopback port for authorization code with PKCE.
2. Treat it as a public client. Do not create or enter a client secret.
3. Add the target API's delegated permissions. Enter those scope values in agent_b exactly as the API publishes them.
4. If operators may choose device-code sign-in, enable public client flows for the registration. Browser sign-in does not require enabling device code.
5. Grant or consent to those delegated permissions according to the tenant's policy.

The target API must validate the token issuer and audience. Its exposed Application ID URI (or other documented audience) must match the audience the API validates. Authorize the signed-in person with the API's own policy, such as an assigned app role or an allowed group; receiving a valid token is not by itself authorization to every operation.

## Add and sign in

When an MCP endpoint publishes a pre-registered public-client definition in its
protected-resource metadata or unauthenticated `401` body, an agent may include that
public definition in a connector proposal. The approval card shows the exact tenant,
client ID, scopes, credential name, and destination origin. Approval stores the Entra
definition and connector binding together; it never signs in or grants consent. Continue
with **Sign in with browser** in Settings as below.

In **Settings › Keys and sign-ins**:

1. For a custom API, choose **Add a key or sign-in**. Set **Type** to **Sign in with an account (Microsoft, Google)** and **Provider** to **Microsoft**.
2. Enter a **Name** and the API origin in **Address**, for example `https://<api-host>:<port>`.
3. Under **Microsoft application details**, fill in **Tenant**, **Client ID** and **Scopes**. Separate the delegated scopes with spaces.
4. Choose **Sign in with browser**. For a custom API the first click saves the definition. When **Entra credential added — sign in when ready** appears, choose **Sign in with browser** on the saved entry.
5. To use a device code instead, choose **Use a device code** on the entry. Follow the verification link and enter the displayed code.

Settings shows the sign-in state. **Switch account** replaces that credential's cached account. **Sign out** clears its protected token cache. When silent acquisition fails, the call requests sign-in again. A failure for a second Microsoft resource does not clear the shared account cache.

## Use it from a connector

Set the connector auth reference to `entra:<credential-name>`. The connector's `base_url` origin must equal the origin stored with the credential.

Placeholder example:

```json
{
  "kind": "http",
  "base_url": "https://<api-host>:<port>",
  "auth": "entra:<credential-name>",
  "allowed_methods": ["GET", "POST"]
}
```

An imported OpenAPI document describes operations and parameters, but it never supplies identity configuration. The connector keeps the `entra:` reference, and the API still decides what the signed-in account may do.

## Storage and sign-out

The MSAL refresh/account cache is persisted with the same Windows user-scope DPAPI protection as other agent_b credentials. Access-token entries are removed before that cache is written and remain in process memory. User-scope DPAPI protects against other Windows users. The separate service-account OS boundary protects the store from a tool process.
