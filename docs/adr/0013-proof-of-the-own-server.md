# ADR 0013: Proof that the UI talks to its own server

- **Status:** Accepted
- **Date:** 2026-12-25
- **Issue:** #600
- **Builds on:** [ADR 0003](0003-no-server-mode-or-browser-access.md) (the API
  listens on `127.0.0.1` for the desktop UI only)

## Context

The UI sends the login password, the emergency key and the tokens to
`http://localhost:3001`. Nothing showed that the own server answers there.
Another local program that holds the port got them. Browsers usually try `::1`
for `localhost` first, where the own server never listens, so a program there
can receive requests even while the own server runs.

The page cannot tell on its own. Anything it could compare, such as a fixed
health answer, another program can imitate. A second instance of the app uses
the server of the first one and has to keep working.

## Decision

### 1. Who checks

The desktop shell runs the bundled server binary as `check-port 3001`
(Tauri command `check_server`; the port is fixed in the shell). That process
reads the same config directory as the server and reports with its exit code:
`0` own, `3` foreign, anything else unknown.

### 2. Proof

- The check sends 32 random bytes in hex as `challenge` to
  `GET /api/v2/system/identity`, which needs no login.
- Key: `HMAC-SHA256(JWT secret, "open-clubmanager server identity key v1")`.
  The derived key keeps the answers apart from the login tokens, which the JWT
  secret signs.
- Answer: `HMAC-SHA256(key, challenge || "\n" || address)` in hex. `address` is
  the local IP address and port at which the server was reached.
- **Bound to the address:** the check expects `127.0.0.1:3001`. A program at the
  port cannot pass the challenge on to the own server at another port.
- Both sides ship in the same installer, so the format can change with any
  release. An older server that still runs gives no proof and counts as foreign.

### 3. `::1`

Whoever accepts a connection at `[::1]:3001` counts as foreign. If the
connection times out, the check on Linux and macOS takes the address itself for
a moment: if that works, nobody listens there, and a firewall that drops the
packets does not keep the user out. If the address is in use, that counts as
foreign. On Windows a timeout is the usual answer when nothing listens, so it
counts as "nobody there".

### 4. When

The UI checks before it starts, right before every request that carries a
password, the emergency key or the refresh token, and before the next request
after one that got no answer. Other requests, which carry the access token, rely
on the last check.

### 5. Fail closed

Foreign or unknown: no request is sent, and a message takes the place of the
app. The check repeats until the own server answers. Without the desktop shell
a release build stays at the message. Only the Vite dev server skips the check.

### 6. Port on Windows

The server takes the port with `SO_EXCLUSIVEADDRUSE`. Otherwise another program
could bind the same address with `SO_REUSEADDR`.

## Limits

The check protects against programs that hold the port by accident, and against
those of other user accounts that hold it when the check runs. It does not
protect against:

- **Programs of the same user account.** They can read the secret, and also the
  database.
- **Open connections.** The check uses a connection of its own. The webview may
  send a request over a connection that is still open from before. A program that
  accepted it earlier still gets the request, also after it stopped listening and
  also right after a successful check. The page cannot force a new connection.
- **A change after the check.** A program that takes the port, or `::1`, between
  the check and the request gets that request, and further ones until a check
  finds it.
- **A listener on `::1` that does not accept within 300 ms, on Windows.**
- **A short secret of the user's own.** `JWT_SECRET` can be set by hand. Every
  local program can ask for a proof and then guess the secret offline. The
  generated secret has 256 bits. We do not refuse the proof for a short one: it
  would lock out people who use one today. The README asks for at least 32 random
  characters.

If the CSP allows `http://127.0.0.1:3001` and the UI uses that address, `::1` is
out of the way. A change of the program at `127.0.0.1` stays possible, and so do
the open connections.

## Alternatives

- **Fixed health answer or version number:** any program can imitate it.
- **Secret made by the shell at each start:** a second instance would not
  recognise the server of the first.
- **Check in the page itself:** the page would need the secret, and a script in
  the page could read it.
- **TLS on the loopback address:** would bind every request to the own server and
  close the gaps above. It needs a certificate that each of the three webviews
  trusts, so a change to the trust store of the system.
- **Requests through the shell instead of HTTP:** would also close them, but
  moves the whole API client into Rust code that the CI does not build. Worth
  another look if the limits above become a problem.
- **A random port per start:** the CSP names the port, and a second instance
  would have to learn it.

## Consequences

- One more process for a moment at each check.
- `/api/v2/system/identity` is reachable without a login. It reveals only that
  Open ClubManager runs.
- The login depends on the Tauri command. If it fails, nobody can log in, so the
  installers have to be tried on every system before a release.
