# ADR 0003: No server mode and no browser access

- **Status:** Accepted
- **Date:** 2026-12-19
- **Supersedes:** parts of [ADR 0001](0001-collaboration-and-sync-architecture.md)
  (listed under Decision)

## Context

[ADR 0001](0001-collaboration-and-sync-architecture.md) planned a third
transport, `ServerTransport`: the same Go binary started with `--serve` on a
VPS, YunoHost or Raspberry Pi. In that mode the server would also serve the
embedded web frontend, and people would log in from a browser with username
and password (JWT). The server would be an ACL device, decrypt the data of its
role, and be the only place for per-group visibility (a coach sees only their
group). The [sync protocol specification](../sync-protocol.md) describes this
in §18.4 (`ServerTransport`) and §19 (Server mode).

This contradicts the project limits that were set after ADR 0001
(`LEITLINIE.md`, `CLAUDE.md` "Project limits", `README.md` "What it is not"):

- Open ClubManager is a desktop app only. There is no hosted version, no
  browser login, no public URL and no member portal.
- The backend API listens on `127.0.0.1` for the desktop UI only and is never
  exposed to the network.
- No server may see club data in clear text. A server that is an ACL device
  decrypts everything its role allows.
- Zero operations: nothing to host, patch or pay for.

The specification is due for a review by someone with cryptography
experience. That review should cover only the protocol that will actually be
built, not a mode the project has ruled out.

## Decision

1. **There is no server mode.** The Go binary has no `--serve` mode and never
   listens on anything but `127.0.0.1`.
2. **There is no `ServerTransport`.** Collaboration uses only transports that
   store immutable, encrypted and signed files in storage the club already has:
   `LocalFolderTransport` and, as described but not yet built,
   `WebDAVTransport`.
3. **There is no browser access.** No embedded web frontend is served to the
   network, and there is no username/password or JWT login for remote users.
   The local `users` table is only the login of the desktop app.
4. **Per-group visibility is not offered.** It was possible only in server
   mode. In folder mode it would need per-group keys and re-keying whenever a
   member changes groups (ADR 0001, section 4). It stays out of scope until a
   separate ADR designs it within the folder model.

### What this replaces in ADR 0001

This ADR replaces exactly these parts of ADR 0001:

- **Section 3 "Pluggable transport":** the `ServerTransport` row of the table
  and the paragraph about moving to a server and serving the web frontend in
  server mode (`go:embed`, browser use).
- **Section 4 "Permissions by scope":** the sentences "In server mode, the
  server additionally serves only the scopes a device may read." and "In
  server mode they are also rejected on upload.", and the paragraph on
  group-level visibility in server mode.
- **Section 5 "Identity and key lifecycle":** the sentence that JWT/password
  login applies to browser access in server mode.
- **Consequences:** "plus by the server in server mode" in the item on
  permissions. Permissions are enforced cryptographically and by signature
  checks on every client.
- **Implementation order, step 4:** `ServerTransport`, group-level
  permissions and the embedded web frontend.

Everything else in ADR 0001 stays in force: local-first with one SQLite per
device, immutable signed change files, field-level last-writer-wins, scopes
with per-scope keys, signed ACL, device identity, invitation, revocation,
recovery, `LocalFolderTransport` and `WebDAVTransport`.

### Changes to the specification

`docs/sync-protocol.md` is changed in the same pull request:

- §18.4 and §19 are kept as headings marked "(removed)" with a pointer to
  this ADR, so that section numbers and links stay stable.
- References to server mode, server storage and browser access in §1, §17.2,
  §21 and §22 are removed.
- `docs/ux/collaboration-flows.md` no longer promises mobile access through
  the browser in server mode.
- §23.2 records this decision.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Keep server mode in the specification as a later, optional feature | The review would spend effort on a mode that contradicts the project limits, and readers would take it as planned. |
| Server only as a transport (no ACL device, no browser UI) | Still a network-facing server the club must host, patch and secure. A WebDAV share or synced folder gives the same result without our own server code. |
| Browser access to the local desktop app over the LAN | Exposes the API beyond `127.0.0.1` and needs a browser login; both are excluded by the project limits. |
| Delete §18.4 and §19 and renumber the specification | Breaks section links in other documents and in review notes; marking them removed is cheaper and clearer. |

## Consequences

**Positive**
- The specification describes only what will be built; the cryptographic
  review has a smaller scope.
- No network-facing code: no TLS deployment, no password login over the
  network, no server that holds decrypted data.
- The documents agree with `LEITLINIE.md` and `README.md`.

**Negative**
- No per-group visibility. A coach with read access to `members.core` sees all
  members of that scope, not only their group.
- No access from a phone or from a computer without the app.
- No server-side rejection of invalid uploads. Clients still verify every
  segment before applying it, so invalid data is never applied; it can only
  take up space in the shared folder.

## Hard limits

- **Cost:** nothing to buy or host; the change removes a hosting option.
- **User data:** data leaves the device only as encrypted, signed files in
  storage the club chose. No server of ours or of a third party can read it.
  Removing server mode removes the only design in which a server held
  decrypted data.
- **Security:** fewer attack surfaces (no network listener, no remote login).
- **No telemetry:** unchanged; nothing phones home.
