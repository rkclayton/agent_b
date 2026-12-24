# Google credentials

agent_b can sign a connector in to a Google API. Sign-in stays in **Settings › Keys and sign-ins**; tools can use an existing sign-in but cannot start one.

## Configure Google Cloud

1. In Google Cloud Console, configure the OAuth consent screen as **External**, leave it in **Testing**, add your Google account as a test user, and enable the API the connector will call.
2. Open **Credentials**, choose **Create credentials → OAuth client ID → Desktop app**, then copy its client ID and client secret. agent_b uses an available loopback redirect with authorization-code PKCE.
3. Under **Settings › Keys and sign-ins → Add a key or sign-in → Sign in with an account → Google**, enter a name, the client ID and the client secret, choose **Read only** or **Full** for each of Gmail, Calendar and Drive you want, then press **Sign in with browser**. agent_b works out the scopes and API addresses, and always asks for `openid email` so it knows which account signed in. Other scopes go under **Advanced**.

agent_b needs only those OAuth values. The client secret and refresh token are protected with Windows user-scope DPAPI. Access tokens remain only in process memory.

## Connector reference

Use `google:<credential-name>` as the connector auth value. The connector address must have the same HTTPS scheme, host, and port as one the sign-in covers: `https://gmail.googleapis.com` for Gmail, `https://www.googleapis.com` for Calendar and Drive.

An absolute request to the saved origin can also use that sign-in directly. A connector can keep its explicit `google:` reference and method allowlist.

The complete read-only Gmail connector is in [CONNECTORS.md](CONNECTORS.md#gmail-read-only). Add the Google credential in **Settings › Keys and sign-ins**, then approve the connector once; it appears under **Settings › Keys and sign-ins → Connectors**.

**Switch account** replaces the stored account. **Sign out** asks Google to revoke the refresh token and then clears the protected local sign-in. Google does not offer device-code sign-in here.
