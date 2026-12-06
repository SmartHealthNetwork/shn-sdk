# Participant Wire Protocol — Direct Integration Contract

**Audience:** Partner engineers building a native integration with the Smart Health
Network without running the Smart Gateway binary. The details here match the current
public SDK and network behavior; field names and endpoint paths are exact.

**Scope:** The participant wire contract for both SHN networks: preview (synthetic data only) and
production. This document specifies the **general participant wire contract**
(identity, per-operation authorization, sealed envelopes, payload-blind routing); the worked flows
are the first workflow delivered on it, Prior Authorization (Da Vinci CRD+DTR+PAS).

---

## 1. Overview and posture

The Smart Health Network consists of four cooperating components:

| Component | Canonical name | Role |
|---|---|---|
| Routing node | Hub | Payload-blind envelope router |
| Per-operation authority service | Authorization Framework | Mints and verifies scope-bound tokens |
| Participant integration point | Smart Gateway | Holder-side FHIR mapping + envelope handling |
| Signed canonical log | Audit Plane | Append-only audit chain |

**The Hub is payload-blind.** It reads only the cleartext `Metadata` and a SHA-256
hash of the `ciphertext` (to check the token's payload binding, §4.4); it holds no
X25519 private key and cannot decrypt any `ciphertext`. This property is
structural (enforced by the Hub's construction). Every routed leg
is audited before it is forwarded.

**Two integration paths:**

- **Integration path A** — run the SHN Smart Gateway binary. The gateway handles the
  envelope, FHIR mapping, validation, and authority flow on your behalf.
- **Integration path B (this document)** — implement the participant wire protocol
  directly. You manage keys, assertions, tokens, and envelopes yourself. The public
  `shn-sdk` (the `shnsdk` package + `shn` CLI) is the reference implementation of this
  path (the eligibility round-trip, the prior-authorization flows, and a responder for
  answering inbound legs; no Smart Gateway dependency).

This document specifies integration path B.

> **Go participants: use the SDK.** The supported direct-integration path for Go is the public
> participant SDK, **`github.com/SmartHealthNetwork/shn-sdk`** (`shnsdk`). It implements
> this protocol standalone (stdlib + `golang.org/x/crypto` + `github.com/samply/golang-fhir-models/fhir-models`
> only) and ships the `shn`
> CLI (keygen → register → eligibility). This document remains the **canonical wire spec** —
> authoritative for non-Go participants and the exact byte/field contract the SDK is verified against.

---

## 1a. Discovery

A participant's **first call** is the discovery descriptor: a machine-readable
document listing the live endpoints, the test responder(s) you exchange
with, and the seeded personas. It is **sufficient to drive the eligibility loop** — no
out-of-band URL list or key file required. `shn doctor` consumes it; so does a live
discovery probe in the deploy pipeline.

```
GET {accounts}/discovery
```

Returns (the Accounts service, `accounts.<apex>`):

```json
{
  "demo": true,
  "syntheticDataOnly": true,
  "wireProtocolVersion": "1.1.0",
  "wireProtocolVersionsAccepted": ["1.1.0"],
  "requestFrames": ["v1", "v1op"],
  "igVersions": { "uscore": "6.1.0", "crd": "2.0.1", "dtr": "2.0.1", "pas": "2.0.1" },
  "igVersionsByLine": { "2.0": { "uscore": "6.1.0", "crd": "2.0.1", "dtr": "2.0.1", "pas": "2.0.1" }, "2.1": { "uscore": "7.0.0", "crd": "2.1.0", "dtr": "2.1.0", "pas": "2.1.0" }, "2.2": { "uscore": "7.0.0", "crd": "2.2.1", "dtr": "2.2.0", "pas": "2.2.1" } },
  "bridgedContractVersions": ["pa.crd@2.0", "pa.crd@2.1", "pa.crd@2.2", "pa.dtr@2.0", "pa.dtr@2.1", "pa.dtr@2.2", "pa.pas@2.0", "pa.pas@2.1", "pa.pas@2.2"],
  "hubAccepts": ["involved", "involved-summary"],
  "endpoints": {
    "hub": "https://hub.<apex>",
    "authz": "https://authz.<apex>",
    "registrar": "https://registrar.<apex>",
    "patientAccess": "",
    "accounts": "https://accounts.<apex>"
  },
  "authzPublicKeyURL": "https://authz.<apex>/pubkey",
  "hubTransportKeyURL": "https://hub.<apex>/transport-key",
  "demoResponders": [{ "role": "payer", "holderId": "conformance-payer" }],
  "operations": [ { "frame": "provider-tpo", "operation": "eligibility-inquiry", "transactionType": "coverage-eligibility" }, … ],
  "demoPersonas": [
    { "memberId": "MBR-D-UC01",    "dob": "1972-03-14", "family": "Larsen",            "expectedEligibility": "covered",     "expectedPriorAuth": "", "expectedAfterAmend": "", "payerId": { "system": "urn:oid:2.16.840.1.113883.6.300", "value": "00001" } },
    { "memberId": "MBR-D-UC01-NC", "dob": "1972-03-14", "family": "Larsen-Terminated", "expectedEligibility": "not-covered", "expectedPriorAuth": "", "expectedAfterAmend": "", "payerId": { "system": "urn:oid:2.16.840.1.113883.6.300", "value": "00001" } },
    …
  ],
  "docs": "https://github.com/SmartHealthNetwork/shn-sdk/blob/main/docs/PREVIEW.md",
  "workstreams": [
    { "name": "pa", "taxonomyVersion": 1,
      "legs": [ { "transactionType": "pa.coverage-eligibility", "request": { "frame": "provider-tpo", "operation": "eligibility-inquiry" }, "response": { "frame": "payer-coverage", "operation": "eligibility-response" }, "advertised": true }, … ],
      "lines": ["pa.crd@2.0", "pa.crd@2.1", "pa.crd@2.2", "pa.dtr@2.0", "pa.dtr@2.1", "pa.dtr@2.2", "pa.pas@2.0", "pa.pas@2.1", "pa.pas@2.2"] },
    { "name": "fqs", "taxonomyVersion": 1, "legs": [ { "transactionType": "fqs.federated-query", … } ] }
  ]
}
```

Every persona carries `expectedPriorAuth` and `expectedAfterAmend`, empty when
there is no prior-authorization expectation. Two of the four advertised personas
set `expectedPriorAuth` and carry an `order`: `MBR-D-UC04` (`"pended"`, with
`expectedAfterAmend` `"approved"`) and `MBR-D-UC08` (`"denied"`, with
`expectedAfterAmend` empty) — see §7a/§7b and `docs/PREVIEW.md` §1 for the full
four-persona descriptor.

The descriptor may also carry optional fields omitted above: `fhirValidateURL`,
`publishedVersions`, and the `consent`, `audit` and `phg` endpoints (see the
table below).

### Fields

| Field | Meaning |
|---|---|
| `demo` | Whether the network is a demo network. Each network's descriptor states its own: `true` on the preview network's, `false` on the production network's. |
| `syntheticDataOnly` | Whether the network carries synthetic data only. Each network's descriptor states its own: `true` on the preview network's (**synthetic personas only, never production PHI**), `false` on the production network's. |
| `wireProtocolVersion` | The wire-protocol version the network speaks (see below). A consumer rejects a descriptor whose version it does not support **before** running any leg. |
| `wireProtocolVersionsAccepted` | The wire-protocol versions the network accepts, `wireProtocolVersion` among them, while it moves from one version to the next: `["1.1.0"]`, and `["1.1.0", "2.0.0"]` once the network's Audit Plane accepts what a `2.0.0` gateway writes (below). Additive: absent means `wireProtocolVersion` alone. |
| `requestFrames` | The sealed request-frame versions the network's holders accept (today `["v1", "v1op"]`; §6.3). Additive field. |
| `igVersions` | Pinned IG versions the network validates against (server-side gate). |
| `contractVersions` | Legacy — no longer populated in the network descriptor: participant declarations are participant truth, carried per-participant in the registrar feed (§2.3) and the participant directory (below). Field retained for wire compatibility. |
| `igVersionsByLine` | Per-line IG pin sets: each contract line (`"2.0"`, `"2.1"`, `"2.2"`) maps to the IG versions that line validates against — same keys and composition as `igVersions`, which remains the 2.0-line snapshot. Additive field. |
| `bridgedContractVersions` | Contract lines the network's gateways can build (version-matched routing, §8.6) — the network's contract capability surface. It is the SDK's native set: from shn-sdk v0.63.0 it names no `pa.pdex@2.1`, which from shn-gateway v0.62.0 no gateway declares or builds (shn-sdk v0.62.0's native set, and the descriptor, still named it). Additive field. |
| `publishedVersions` | Optional: the SDK, Smart Gateway and kit versions this deployment was built against (`{"sdk", "gateway", "kit"}`; `gateway` may be absent). Omitted when the deployment does not publish them. Additive field. |
| `fhirValidateURL` | Optional: the FHIR `$validate` endpoint a Smart Gateway uses for per-message validation (§8). Omitted when the network exposes none. Additive field. |
| `scenarioPersonas` | Optional: the synthetic persona each of the network's own test scenarios (the `/scenario` routes a Smart Gateway serves for testing) sends, per scenario, lane and persona set: its `memberId`, its `order` (the order and the claim facts the persona states, §7a.3) and, for a scenario that amends, its `amendment.certificationType` and, from shn-sdk v1.2.0, any `amendment.reportType` (the X12 PWK01 report type it states for the answer it attaches). A test driver sends exactly what the persona states and refuses a scenario the descriptor states no persona for; it never fills a value in. Read it with `shnsdk.Discovery.ScenarioPersona`. Omitted by a descriptor that publishes no scenarios. Additive field, from shn-sdk v0.62.0 and shn-gateway v0.62.0. |
| `hubAccepts` | Optional envelope fields the network's Hub reads, sorted. `involved` means the Hub records a leg under every patient its `involved` list names (§5.1): send `involved` only when it is listed. From the network's deploy, `involved-summary` is listed beside it: the Hub reads your signed summary of your `involved` list (`involvedSummary`, §5.1) and records the list as complete only when you stated it complete in a summary that verifies; it never forwards the summary, and never refuses an envelope for it. Send `involvedSummary` only when `involved-summary` is listed. Additive field. |
| `endpoints.{hub,authz,registrar,patientAccess,accounts}` | The live participant-facing base URLs, always present. `hub` is where you originate a leg (`POST /route`); `authz` mints/serves tokens; `registrar` serves the holder feed; `patientAccess` is always empty, because the network runs no Patient Access API of its own and no Smart Gateway from shn-gateway v0.63.0 serves one (read nothing from it; the key stays for compatibility until the descriptor format is versioned); `accounts` is the Accounts service that serves this descriptor and self-serve registration (§2.3a). |
| `endpoints.{consent,audit,phg}` | Optional base URLs for the Global Person Consent service, the Audit Plane and the PHG; each is omitted when the deployment does not publish it. |
| `authzPublicKeyURL` | Where to fetch the Authorization Framework Ed25519 verifying key (`{authz}/pubkey`). |
| `hubTransportKeyURL` | Where to fetch the Hub's Ed25519 transport verifying key (`{hub}/transport-key` → `{"pubkey": "<base64 ed25519>"}`). Responders use this key to verify `X-Hub-Assertion` on every inbound forward (§6.2a). |
| `demoResponders[]` | Responder-hint fallback (`role` + `holderId`) for a consumer whose descriptor parser predates `demoPersonas[].payerId`. Every persona in the current descriptor carries a `payerId`, so a current consumer resolves the test counterparty from the directory (`demoPersonas[].payerId` → operator-attested `payerIds`, §2.3) and never needs this field; it stays populated for that older path. Do not build new consumers against it. |
| `operations[]` | The advertised `(frame, operation, transactionType)` triples the network authorizes. |
| `workstreams[]` | The network's workstreams, in the order it publishes their legs (§4.3). Each has its `name` (the prefix of its legs' names), its `taxonomyVersion`, its `legs` (each leg's prefixed `transactionType`, its `request` and, where it has one, `response` side as `{frame, operation}`, and whether it is `advertised` among `operations[]`), and the contract `lines` its messages are built to (absent for a workstream with none). It is read from the same leg table as `operations[]`, so the two cannot disagree. Additive field: the network serves it, and from shn-sdk v1.0.0 the SDK's `Discovery` decodes it. |
| `demoPersonas[]` | The seeded synthetic patients and their `expectedEligibility` (`"covered"` \| `"not-covered"`) — the inputs + expected outcomes `shn doctor` asserts. Each persona also carries `payerId` — the seeded member's Coverage payor identity; resolve your test counterparty by matching it against operator-attested `payerIds` in `/holders` (§2.3). A persona that also carries `expectedPriorAuth` additionally names its own prior-auth `order` (system/code/display/diagnosis) — the order a payer verdict is a function of. |
| `docs` | Getting-started URL (`docs/PREVIEW.md`). |

**No keys are embedded** in the descriptor (so it cannot drift from the live keys).
You resolve the two keys an eligibility leg needs from the live endpoints:

- **Payer encryption key** (the X25519 `encPub` you seal the envelope to): from the
  registrar feed — `GET {registrar}/holders`, the row whose `id` matches the responder's
  `holderId`, field `encPub` (std-base64, 32 bytes). See §2.3 for the feed shape.
- **Authorization Framework verifying key** (the Ed25519 `authzPub` you check the bound
  response token against): from `GET {authzPublicKeyURL}` → `{"pubkey": "<base64 ed25519>"}`.
  Same value as `authzPub` in the operator's `manifest.json` (§2.2, §4.5).

### `wireProtocolVersion`

The version string gates wire compatibility. **`1.1.0`** is the current value: it is the
**payloadHash wire** — the per-leg authorize token binds `payloadHash = sha256hex(ciphertext)`,
verified STRICTLY in `VerifyBound` (see §4.4). A consumer whose SDK speaks a
different version should refuse to proceed and prompt an upgrade rather than send a leg
the network may reject (`shn doctor` exits code `20` here).

While the network moves from one wire-protocol version to the next, it also lists the
versions it accepts in `wireProtocolVersionsAccepted`. That is `["1.1.0"]`, the version
it speaks, until the network's Audit Plane accepts the version 2 audit records a `2.0.0`
gateway writes. From then the network accepts `2.0.0` beside it, `["1.1.0", "2.0.0"]`,
and still speaks `1.1.0`. Each network moves on its own, so one may list `2.0.0` before
another. A field the descriptor adds this way never changes what a consumer of the
current version sends. From shn-sdk v1.0.0, `shn doctor` and `shn priorauth` go on
when the network speaks or accepts a version the SDK speaks, and refuse only when it
shares none.

From shn-gateway v1.0.0, a Smart Gateway sends wire protocol `2.0.0`'s leg names, and it starts
only on a network whose descriptor accepts `2.0.0`: `wireProtocolVersionsAccepted` contains
it, or, with the field absent, `wireProtocolVersion` is `2.0.0`. Otherwise it refuses to
start, naming the network's accepted list and the remedy, and it never falls back to the
names of `1.1.0`. A descriptor it cannot fetch or read refuses too: the gateway cannot
confirm what the network accepts. A gateway before v1.0.0 makes no such check.

### Participant directory

```
GET {accounts}/participants
```

Requires a developer bearer token (`Authorization: Bearer <id_token>`, the same
credential as `GET {accounts}/clients`). A deliberately **narrow** projection
of the registrar's `/holders` feed (§2.3): every registered participant's id,
role, declared contract versions, and — for payers — operator-attested payer
IDs — nothing else (no keys, no base URLs). Sorted by `id`.

```json
[
  { "id": "acme-payer", "role": "payer", "contractVersions": ["pa.pas@2.0"], "payerIds": [{ "system": "urn:oid:2.16.840.1.113883.6.300", "value": "00078" }] },
  { "id": "acme-provider", "role": "provider" }
]
```

`contractVersions` is omitted for a participant that never declared any
(§2.3's field is optional). `payerIds` is present only on payer rows whose
payer identities are **operator-attested**; omitted otherwise. A payer identity
is never self-asserted at registration: on the self-serve path (§2.3a) the
applicant *claims* it on the access request (`POST {accounts}/access-requests`),
the operator *vouches* it at approval, and client registration (`shn register
--accounts`, wire `POST {accounts}/clients/{id}/pop`) refuses any declared id the
operator did not vouch (`403`, `"payer-id <system>|<value> not authorized for
this org"`) before forwarding the registration to the registrar; on the direct
Trust-admin path the operator attests it in the `POST /register` body itself
(§2.3). Additive field. A feed error surfaces as `502` rather than a
guess — this endpoint never invents a directory.

### Participant directory summary

```
GET {accounts}/participants/summary
```

**Public — no bearer token required.** An anonymous aggregate over the same
registrar `/holders` feed: total participant count and a per-role breakdown,
nothing else (no ids, keys, base URLs, or contract versions).

```json
{ "total": 3, "byRole": { "payer": 2, "provider": 1 } }
```

A feed error surfaces as `502`, same rule as the authenticated directory. Both
`/participants` and `/participants/summary` share ONE per-IP rate budget (120
requests/hour); tripping the cap returns `429`.

---

## 2. Identity and registration

### 2.1 Holder record

Every network participant is a **holder**. A holder record
carries exactly these fields:

```go
type Holder struct {
    ID      string            // stable participant identifier, e.g. "acme-payer"
    Role    string            // "provider" | "payer" | "facility" | "phg" | "partner"
    EncPub  *[32]byte         // X25519 public key — envelope encryption target
    SignPub ed25519.PublicKey  // Ed25519 public key — assertion verification
    BaseURL string            // where the Hub delivers inbound envelopes
}
```

A holder originates envelopes under its `ID` and `SignPub` and receives envelopes
at `BaseURL + /substrate/inbound` (see §6).

### 2.2 Static admission (the founding holders)

The network's founding holders are admitted statically; every other holder is
admitted at runtime (§2.3). The operator produces a
**provisioning bundle**: a public `manifest.json` + per-process secret key files.

`manifest.json` shape (all keys base64-standard-encoded):

```json
{
  "holders": [
    {
      "id": "acme-payer",
      "role": "payer",
      "encPub": "<base64 X25519 32-byte public key>",
      "signPub": "<base64 Ed25519 32-byte public key>",
      "baseURL": "https://acme-payer.example.com",
      "payerIds": [{ "system": "urn:oid:2.16.840.1.113883.6.300", "value": "00078" }],
      "contractVersions": ["pa.crd@2.0", "pa.dtr@2.0", "pa.pas@2.0"]
    }
  ],
  "authzPub": "<base64 Ed25519 public key — Authorization Framework signer>",
  "auditSignPub": "<base64 Ed25519 public key — routing-record signer, held by the Hub>",
  "auditCheckpointPub": "<base64 Ed25519 public key — Audit Plane checkpoint head-attestation signer>",
  "adminPub": "<base64 Ed25519 public key — Trust admin (gates POST /register, /revoke)>",
  "registrarPub": "<base64 Ed25519 public key — Registrar lifecycle-audit signer>",
  "accountsAdminPub": "<base64 Ed25519 public key — Accounts service's admin credential (also gates POST /register, /revoke)>",
  "accountsAuditPub": "<base64 Ed25519 public key — Accounts service's grant-audit signer>",
  "consentAdminPub": "<base64 Ed25519 public key — Trust consent admin (gates the Global Person Consent service's admin API)>",
  "hubTransportPub": "<base64 Ed25519 public key — Hub transport signer (X-Hub-Assertion, §6.2a)>",
  "auditTransportPub": "<base64 Ed25519 public key — Audit Plane transport signer>"
}
```

A holder entry's `payerIds` (payers only), `providerIds` (providers only, §2.4) and
`contractVersions` are optional and omitted when unset.

`manifest.json` is **public**. It is the network's trust root for the session:
the network's own services read it at startup to populate their registry and to
learn the Authorization Framework's verifying key (`authzPub`). A direct-integration
participant does not need it: it resolves the same keys from the live endpoints
(§1a — holder keys from `GET {registrar}/holders`, `authzPub` from
`GET {authzPublicKeyURL}`).

The secrets directory (`secrets/`) holds private key files, never world-readable
(the provisioning step writes them `0640`, group-owned by the services' shared
non-root group, in a `0750` directory):

| File | Contents |
|---|---|
| `<holderID>.enc` | Base64 X25519 private key (32 bytes raw) |
| `<holderID>.sign` | Base64 Ed25519 private key (64 bytes raw) |
| `authz.sign` | Authorization Framework Ed25519 private key |
| `audit.sign` | Routing-record Ed25519 private key, held by the Hub (signs the audit records of every routed leg; public half `auditSignPub`) |
| `hub-transport.sign` | Hub transport Ed25519 private key (signs `X-Hub-Assertion` on every forward; public half `hubTransportPub`) |
| `audit-checkpoint.sign` | Audit Plane Ed25519 private key (signs head checkpoints; head-attestation only, cannot forge record content — see §2.5.1) |
| `audit-transport.sign` | Audit Plane transport Ed25519 private key (public half `auditTransportPub`) |
| `admin.sign` | Trust admin Ed25519 private key (operator-only; gates registration + revoke) |
| `accounts-admin.sign` | The Accounts service's admin Ed25519 private key (the credential it registers self-serve clients with, §2.3a) |
| `accounts-audit.sign` | The Accounts service's grant-audit Ed25519 private key |
| `consent-admin.sign` | Trust consent admin Ed25519 private key (issues, modifies and revokes consents at the Global Person Consent service; held only by the preview network's demo consent fixture loader) |
| `registrar.sign` | Registrar Ed25519 private key (signs holder lifecycle audit records; held by the registrar) |

These are **never** distributed beyond the process that needs them.

Each holder's own keys are also written as a per-holder bundle,
`bundles/<holderID>/{manifest.json, sign.key, enc.key}` — the layout the Smart
Gateway and the SDK load (`shnsdk.LoadBundle`), and the same layout `shn register
-out <dir>` writes: `manifest.json` is the holder's own public record (`id`,
`role`, `encPub`, `signPub`, `baseURL`), `sign.key` the base64 Ed25519 private key,
`enc.key` the base64 X25519 private key. From shn-sdk v1.11.0, `LoadBundle` takes the
identity's public encryption key from `enc.key` (the key it derives), never from
`manifest.json`, and `Bundle.EncKeyCheck()` reports a manifest `encPub` that is missing,
malformed, of small order, or another key than `enc.key`'s, with public fingerprints only.

### 2.3 Dynamic registration

Dynamic registration is delivered. New holders can be admitted at runtime without
a Hub or Authorization Framework restart.

**Trust-operated Registrar** exposes these participant-facing endpoints:

```
POST   /register                  — Trust-admin-gated holder admission
GET    /holders                   — public holder feed (founding + dynamic), polled by Hub + Authorization Framework
POST   /revoke                    — Trust-admin-gated holder revocation (§2.4)
DELETE /register/{id}             — holder-initiated clean exit / deregistration (§2.4)
GET    /register/{id}             — holder-initiated read of its own registration (§2.4)
PUT    /register/{id}             — holder-initiated key-rotation (§2.4)
PUT    /register/{id}/payer-ids   — Trust-admin-gated payer-identity update (§2.4)
PUT    /register/{id}/capabilities — holder-initiated declaration of its capabilities (§2.4)
PUT    /register/{id}/lease       — holder-initiated renewal of its registration (§2.4)
```

**A refusal's body.** From the network's deploy, every refusal a registrar route
answers is `Content-Type: application/problem+json` (RFC 9457), apart from the
plain-text ones below, with the members in this order:

```json
{"error":"<message>","type":"tag:smarthealthnetwork.org,2026:registrar/refusal/<key>","title":"<summary>","status":409}
```

`error` is first and unchanged: the message each route answered before, which this
document quotes. `type` is an RFC 4151 tag URI whose last segment is the refusal's
key, one of a closed set of lower-case, hyphenated keys (`payer-id-taken`,
`no-such-holder`, `stale-precondition`, …); read a refusal by its `type`, never by
its message, whose wording may change and which can echo what you sent. `title` is
a short summary fixed per key, never what you sent, and `status` repeats the HTTP
status. A route that answers as though it did not exist, a path no route matches,
a method the route does not take, and a request whose target is `*` answer
net/http's plain-text `404`, `405` or `400`, as before, with no members. The
Accounts service relays a
registrar refusal with the registrar's Content-Type and bytes (§2.3a). Before the
network's deploy, a refusal answered `application/json` with `{"error": …}` alone;
a client that checks a refusal's Content-Type for `application/json` must accept
`application/problem+json`.

**Route-bound assertions.** Every route above that takes a holder-self or
Trust-admin assertion also refuses one whose route binding (`htm`, `htu`, §3.1)
does not admit the request: `403` on a holder-self route and `401` on a
Trust-admin route, whose `type` ends `route-binding`. The per-route tables below
do not repeat it.

**Signing keys are kept.** The registrar keeps every signing key (`signPub`) it
gives a holder, after a rotation, a revocation or a deregistration too, so the
network can still authenticate the audit records a holder signed with a key it
has since replaced. A key the Trust operator marks compromised is the exception:
it stops authenticating the holder's records, apart from those the network had
already sealed, and no holder may register or rotate to it. Two refusals follow
from this, on `POST /register` and on `PUT /register/{id}` (the tables below):
an id that was registered before cannot be registered again, and a compromised
key cannot be registered or rotated to.

**`POST /register`** — admit a new holder.

Header: `X-Holder-Assertion: base64(json(assertion))` — a standard holder assertion
(§3) signed by a **Trust admin key** — the operator's (`adminPub` in `manifest.json`)
or the Accounts service's (`accountsAdminPub`, the credential it registers
self-serve clients with, §2.3a) — with `audience` set to `"registrar"`. The `jti`
is consumed one-time-use (§3.4).

Body (JSON, all keys base64-standard-encoded):

```json
{
  "id":      "external-payer",
  "role":    "payer",
  "encPub":  "<base64 X25519 32-byte public key>",
  "signPub": "<base64 Ed25519 32-byte public key>",
  "baseURL": "https://external-payer.example.com",
  "messageFrames": ["v1"],
  "contractVersions": ["pa.crd@2.0", "pa.dtr@2.0", "pa.pas@2.0"],
  "requestFrames": ["v1", "v1op"],
  "pop":     "<base64 Ed25519 signature — registration proof-of-possession>"
}
```

| Field | Notes |
|---|---|
| `id` | Stable participant identifier; must be unique. Must not contain ASCII control characters (< 0x20) |
| `role` | `"provider"` \| `"payer"` \| `"facility"` \| `"phg"` \| `"partner"` (`partner` is admitted, but no authority frame grants it an operation today, §4.3) |
| `encPub` | Base64 X25519 public key (32 bytes raw) — envelope encryption target |
| `signPub` | Base64 Ed25519 public key (32 bytes raw) — assertion verification |
| `baseURL` | Where the Hub delivers inbound envelopes. Must be a publicly resolvable https URL — no userinfo, no ASCII control characters (< 0x20) — and must not redirect at /substrate/inbound (the Hub refuses redirects). Originator-only clients are never dialed but the URL must still validate. |
| `messageFrames` | **Optional** JSON array of message-frame versions this holder can decode (today: `["v1"]` — see §6.3). **Self-declared** — the codec-capable SDK/gateway build stamps it automatically; you do not hand-set it. At most 8 tokens, each matching `^[a-z0-9]{1,16}$`. Omitted ⇒ legacy (no framing). It is **outside** the PoP signing payload (below), so advertising it never changes your `pop`. |
| `contractVersions` | **Optional** JSON array of self-declared exchange-contract version tokens, one per contract line this build can exchange, shape `<contract>@<line>` (e.g. `"pa.pas@2.0"`). Grammar: `^[a-z0-9]+(\.[a-z0-9]+)*@[0-9]+(\.[0-9]+)*$`; at most 16 tokens; each 3–48 bytes. The registrar admission-validates shape only — the grammar is deliberately **open**, so declaring a line the network does not yet speak registers fine; tokens are **self-asserted capability, not admission-verified identity** (contrast the operator-vouched `payerIds`). A current SDK or Smart Gateway build declares `pa.crd@2.0`, `pa.dtr@2.0`, `pa.pas@2.0` by default (shn-sdk v0.62.0 and gateways before v0.62.0 also declared `pa.pdex@2.1`; from shn-gateway v0.62.0 a gateway whose declared set names it refuses to boot, and from shn-sdk v0.63.0 the SDK refuses a set naming it); the lines the network's gateways can build or bridge are the discovery descriptor's `bridgedContractVersions` (§1a). It is **outside** the PoP signing payload, so advertising it never changes your `pop`, and this field is purely **additive** — it did not require a `wireProtocolVersion` bump. An originating Smart Gateway reads the recipient's declaration to choose each leg's contract line (version-matched routing, §8.6). |
| `requestFrames` | **Optional** JSON array of the sealed request-frame versions this holder accepts (today `"v1"`, `"v1op"`, from shn-sdk v1.8.0 `"v1opsub"`, from shn-sdk v1.11.0 `"cdexloc"` and `"v1cds"`, and from shn-sdk v1.20.0 `"v1hdr"` — see §6.3). **Self-declared**, with the same limits as `messageFrames` (at most 8 tokens, each `^[a-z0-9]{1,16}$`). A current SDK/gateway build stamps `"v1"` and `"v1op"` by default, like `messageFrames`. This SDK never stamps `"v1opsub"`: only a holder whose own system honors `operationSubpath` declares it (§6.3). From shn-gateway v1.8.0 a payer's Smart Gateway declares `"v1opsub"`, with the request frames it serves, in the capability declaration it makes at each start (§2.4); a provider's declares none of its own, until, from shn-gateway v1.12.0, a provider's Smart Gateway that takes the payer's attachment request (its participant sets `PROVIDER_CDEX_TASK_URL`) declares `"cdexloc"` there, with the request frames it serves, which replaces the set its registration carried. This SDK does not stamp `"cdexloc"`, `"v1cds"` or `"v1hdr"` either: only a provider's holder that frames `taskLocation` declares `"cdexloc"`, only a holder whose own system calls the CDS service `cdsService` names declares `"v1cds"`, and only a holder whose gateway reads a request's preferences on every leg and an answer's edit signal declares `"v1hdr"` (§6.3). From shn-gateway v1.19.0 a payer's and a provider's Smart Gateway each declares `"v1hdr"`, with the request frames it serves, in the capability declaration it makes at each start. Omitted ⇒ requests to you are sent bare. Outside the PoP signing payload. |
| `legs` | **Optional** JSON array of the request legs this holder takes as recipient, each named by its flat transaction type (`"cdex-attachment-submit"`, never a `pa.`-prefixed name). **Self-declared** by the system answering at `baseURL`: from shn-gateway v1.1.0, a Smart Gateway declares its own as it starts (`PUT /register/{id}/capabilities`, §2.4), and a registration the SDK builds leaves it absent. **Absent and empty differ.** Absent (or `null`) declares no list, the registration of a build older than this field; `[]` declares that the holder takes none. The Hub refuses a leg the network marks with the release that brings it (today `cdex-attachment-submit`, since 1.1.0, `cdex-attachment-request`, since 1.5.0, `cdex-task-status`, since 1.12.0, `cdex-task-subscribe` and `cdex-task-signal`, each since 1.13.0, `pas-subscription-subscribe`, `pas-subscription-signal` and `pas-subscription-notify`, each since 1.16.0, and `dtr-valueset-expand` and `dtr-questionnaire-error-log`, each since 1.19.0) to a recipient whose list lacks it, and to one that declares no list (§6.1). Every other leg is routed whatever the holder declares. On a rotation, absent `legs` keeps the legs held (§2.4). Each element must be a leg of the network, named once, whose row (§4.3) names the holder's `role` for its recipient: a payer declares no leg a provider answers, and the reverse. Outside the PoP signing payload. |
| `payerIds` | **Optional, `role=payer` only.** JSON array of `{ "system", "value" }` payer identifiers this holder is routed to for (§1a personas carry the matching `payerId`). **Operator-attested, never self-asserted**: on this admin-gated path the Trust operator attests them in the body; on the self-serve path (§2.3a) they must have been vouched at access-request approval before `/pop` forwards them here. Outside the PoP signing payload. Globally unique — a `(system, value)` already bound to another holder is refused (409 below). At admission the registrar checks only the role and this uniqueness; the entry-shape rules (count, both parts present, no whitespace or `\|`, no repeats) are applied by `PUT /register/{id}/payer-ids` and by the self-serve access request (§2.3a). Preserved across key rotation (§2.4); republished verbatim on `/holders` and projected into the participant directory (§1a). Identities acquired **after** admission are attested through `PUT /register/{id}/payer-ids` (§2.4) — same authority — so a payer never re-onboards to become routable on a new one. |
| `providerIds` | **Not accepted at registration.** A provider's organization NPIs are operator-attested through `PUT /register/{id}/provider-ids` (§2.4), each on the operator's recorded check; a registration carrying the field is refused (400 below). Served on `GET /holders` for `role=provider` only, and preserved across key rotation (§2.4). |
| `tokenClaims` | **Not accepted at registration** (from the network's deploy). The claims of the network's per-leg token the holder's system understands are declared by that system, at each start and, from shn-gateway v1.18.0, again while it runs (`PUT /register/{id}/capabilities`, §2.4); a registration carrying the field as a list, even `[]`, is refused (400 below). Served on `GET /holders` as declared while the declaration is younger than 24 hours, and kept across key rotation (§2.4). |
| `admission` | **Optional; the Accounts service's only** (from the network's deploy). How the holder was admitted, from a closed set: `"self-onboarded"`, a developer's own registration through the Accounts service, or `"provisioned"`, a gateway SHN runs for its own testing, registered by SHN's own machine user (hosted gateways are not offered to participants). Under the Trust operator's own key the registrar records `operator` whatever the body says. Absent or `null` under the Accounts service's key records none, and a holder with none recorded is unknown, never read as either. Recorded with the registration and shown on the operator's admin read; never served on `GET /holders`. Outside the PoP signing payload. |
| `pop` | Base64 Ed25519 **proof-of-possession** signature over the canonical registration payload, made with the private key for the `signPub` being registered (see below) |

**Proof-of-possession (`pop`).** In addition to the Trust admin gate, the
participant must prove control of the `signPub` private key it is registering. This
binds `id` ↔ key from moment zero, independently of who holds the admin credential.
The PoP is an Ed25519 signature over a **canonical signing payload**: the five
fields below, in this exact order, joined by single `\n` (newline, `0x0A`) bytes:

```
id
role
encPub
signPub
baseURL
```

i.e. the byte string `id + "\n" + role + "\n" + encPub + "\n" + signPub + "\n" + baseURL`,
where each field is its exact wire value (the base64 strings for `encPub`/`signPub`,
not the decoded bytes). Sign that byte string with the **`signPub` private key**, then
base64-standard-encode the 64-byte signature into `pop`. Because `role` is
enum-constrained, `encPub`/`signPub` are validated base64, and `id`/`baseURL` are
rejected if they contain control characters, no two distinct registration bodies can
share one signing payload.

Rejection cases:

| Condition | Status |
|---|---|
| Missing or invalid Trust admin credential (including a replayed `jti`) | 401 (`"missing or invalid Trust admin credential"`) |
| Body is not valid JSON | 400 (`"bad request body"`) |
| `id` or `baseURL` absent, or `role` not in the allowed set | 400 (`"id/baseURL required and role must be provider\|payer\|facility\|phg\|partner"`) |
| `messageFrames` breaks its limits | 400 (`"too many messageFrames"` or `"messageFrames token must match ^[a-z0-9]{1,16}$"`) |
| `contractVersions` breaks its limits | 400 (`"too many contractVersions"` or `"contractVersions token must match <contract>@<major.minor> (e.g. pa.pas@2.0)"`) |
| `requestFrames` breaks its limits | 400 (`"too many requestFrames"` or `"requestFrames token must match ^[a-z0-9]{1,16}$"`) |
| `legs` breaks its rules | 400 (`"legs: \"<name>\" is not a leg of the network"`, `"legs: \"<name>\" is a staged name; declare the leg's flat name"`, `"legs: \"<name>\" is declared twice"`, `"legs: \"<name>\" is answered by <roles>, and this holder is registered as <role>"` and `"legs: \"<name>\" is not a leg the network routes to a recipient"` (both from shn-gateway v1.5.0, the registrar's deploy), `"legs: more than the network has"` or `"legs: an element is longer than any leg's name"`) |
| `attachmentMaxBytes` carries a value: only the holder's system declares it (§2.4) | 400 (`"attachmentMaxBytes is declared by the holder's system (PUT /register/{id}/capabilities), not by a registration or rotation"`) |
| `cdsServices` present, even `null` or `[]`: only the holder's system declares its CDS service listing (§2.4) (from the network's deploy) | 400 (`"cdsServices is declared by the holder's system (PUT /register/{id}/capabilities), not by a registration or rotation"`) |
| `tokenClaims` present as a list, even `[]`: only the holder's system declares the token claims it understands (§2.4) (from the network's deploy) | 400 (`"tokenClaims are declared by the holder's system (PUT /register/{id}/capabilities), not by a registration or rotation"`) |
| `id` or `baseURL` contains a control character | 400 (`"id/baseURL must not contain control characters"`) |
| `baseURL` is not an acceptable public https URL (scheme, userinfo, private/unresolvable address) | 400 — body `{"error":"invalid baseURL: <reason>"}`; the `"invalid baseURL: "` prefix is the stable contract, the reason tail may evolve |
| `encPub` / `signPub` malformed (not valid base64 / wrong length) | 400 (`"malformed encPub/signPub"`) |
| `encPub` is a low-order X25519 key: all zero, or a point of small order, in any encoding (from shn-gateway v1.9.0, the network's deploy) | 400 (`"encPub is a low-order X25519 key (all zero, or a point of small order): anything sealed to it can be opened by anyone, so it cannot authenticate this holder; generate a new encryption key pair"`) |
| `pop` absent or malformed (not valid base64 / empty) | 400 (`"missing registration proof-of-possession"`) |
| `pop` does not verify against the submitted `signPub` | 401 (`"registration proof-of-possession failed"`) |
| `id` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| `payerIds` present on a non-`payer` role | 400 (`"payerIds are only valid for role=payer"`) |
| `admission` is `"operator"` under the Accounts service's key: only the Trust operator's own key records an operator registration (from the network's deploy) | 403 (`"only the Trust operator's own key records an operator admission; the Accounts service names self-onboarded or provisioned"`) |
| `admission` under the Accounts service's key is outside the set: any other string, `""` included, in any other letter case or padded (from the network's deploy) | 400 (`"admission must be self-onboarded or provisioned"`) |
| `providerIds` present at all, even `[]`: a provider's identifiers are attested only through `PUT /register/{id}/provider-ids` (§2.4) | 400 (`"providerIds are attested through PUT /register/{id}/provider-ids, never at registration"`) |
| `id` already dynamically registered, or a `payerIds` entry already bound to another holder | 409 (`"id or payer-id already registered"`) |
| `id` was registered before: its signing keys are kept, and a new holder under it would be authenticated as the old one | 409 (`"holder id has key history"`) |
| `signPub` is marked compromised, for this holder or any other | 409 (`"signing key is marked compromised"`) |
| Registrar store unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| Lifecycle audit append failed (the registration is rolled back, fail-closed) | 502 (`"registration audit failed"`) |

A 201 response means the holder is registered and will be visible to Hub and
Authorization Framework on their next poll.

**`GET /holders`** — public, no credential. Returns the **complete** holder
directory as a JSON array of the same shape as the `POST /register` body (with
`pop` empty): the founding holders from the manifest first, then every dynamically
registered holder. A store error returns 503 (`"store error"`), from the network's deploy (502 before). The Hub and Authorization Framework
poll this endpoint on a ~3-second interval to pick up new admissions. Each row
republishes the holder's `messageFrames` and `contractVersions` **verbatim** — the
feed is the same self-declared value the holder registered or last rotated, not
re-derived or re-validated beyond the admission-time shape check — its `legs` as the
registrar holds them (absent for a holder that declares none, `[]` for one that takes
none), its `attachmentMaxBytes` when its system declared one (§2.4), from the network's
deploy, its `cdsServicesDigest` when its system declared a CDS
service listing (§2.4: the row names the listing by its digest and never carries it; the
listing is served at `GET /holders/{id}/cds-services`, below), from the network's
deploy, its `tokenClaims` as its system declared them (§2.4: absent when it declared
none, or when that declaration is 24 hours old or more, `[]` when it declared that it
understands none), for payers,
the operator-attested `payerIds`, and, for providers, the operator-attested
`providerIds` (§2.4). A founding holder's row is its manifest record, with the
`requestFrames` its own system declared when it declared a set, and, from the network's
deploy, the `cdsServicesDigest` of the listing it declared when it
declared one and the `tokenClaims` it declared, served as a registered holder's are
(`PUT /register/{id}/capabilities`, §2.4).

**`GET /holders/{id}/cds-services`** — public, no credential, from the network's
deploy. Returns the CDS service listing holder `{id}`'s own system declared
(§2.4 `cdsServices`), a founding holder's included, as the registrar holds it: the
declared listing's compact form, byte for byte, as `application/json`, with
`ETag: "<digest>"` and `Cache-Control: no-cache`. The digest is the lowercase hex SHA-256
of those bytes, the `cdsServicesDigest` the holder's row on `GET /holders` carries. A
request whose `If-None-Match` names the current digest (as `"<digest>"` or
`W/"<digest>"`, or `*`) is answered `304` with no body; one naming only other digests is
answered `200` with the current listing. No such holder, a revoked or deregistered one
included, is `404` (`"no such holder"`); a holder for which the registrar holds no listing
is `404` (`"no CDS service listing"`); a store error is `503` (`"store error"`), from the network's deploy (`502` before). The feed
carries only the digest, so a reader fetches the listing when the digest it reads changes,
and keeps what it fetched only once the bytes are verified against that digest. A fetch
made after the holder declared again is answered with the listing held now, named by
another digest than the one the reader read on the feed.

From shn-sdk v1.11.0, the SDK decodes a row's `cdsServicesDigest` into
`Holder.CDSServicesDigest`: the lowercase hex SHA-256 of the CDS service listing the
holder's system declared (§2.4 `cdsServices`), in its compact form (`DigestCDSServices`
computes it); absent, the row names no listing. `FetchCDSServices` fetches the listing a
digest names, from `GET {registrar}/holders/{id}/cds-services`, and returns it only once
verified against that digest: the same bytes, in their compact form, and no `ETag`, strong
or weak, naming another digest. Anything else is `ErrCDSServicesIntegrity` and nothing is
returned; a `404` is `ErrNoCDSServices`. A fetch can fail so when the holder declared
again after the feed was read: read the feed again and fetch the digest it names now.

From shn-sdk v1.19.0, the SDK decodes a row's `tokenClaims` into
`Holder.TokenClaims`, absent (nil) and `[]` distinct, and `Holder.DeclaresTokenClaim`
reports whether the row declares a claim: a row without the field, from a registrar that
predates it or for a holder whose system declared none, declares no claim, and neither does
`[]`. `RegistryEntry.TokenClaims` and `RegistryEntry.DeclaresTokenClaim` carry the same,
for whoever fills a peer cache from the feed; the SDK does not fill one itself.

From shn-sdk v1.7.0, the SDK decodes a row's `providerIds` into `Holder.ProviderIDs`: the
organization identifiers a provider is operator-attested for, each a `{ "system", "value" }`
pair (`ProviderIdentifier`, the shape of `payerIds`). It also carries a
`RegistryEntry.ProviderIDs` field, for whoever fills a peer cache from the feed; the SDK does
not fill one itself. A row without the field reads as attested for none. A reader that knows only
`payerIds`, an SDK older than v1.7.0 among them, reads the row as before. The registrar
serves the field for a provider an operator has attested through
`PUT /register/{id}/provider-ids` (§2.4).

**Registry merge rule:** `registry = manifest base ∪ dynamic`. Dynamic holders are
appended; the **manifest base is immutable at runtime** (founding holders are never
overwritten or deleted by the poller). The parts of a founding holder's row that its
own system sets are its request frames and, from the network's deploy,
its `cdsServicesDigest` and its `tokenClaims` (§2.4): `GET /holders` serves what it
declared, which is what every peer reads, while the Hub and Authorization Framework, which
read none of them, keep the manifest's record. Dynamic holders can be **removed** via the
lifecycle endpoints in §2.4; on the next poll the Hub and Authorization Framework
converge to the registrar feed and drop the holder. A dynamic holder can also
**rotate its keys in place** via `PUT /register/{id}` (§2.4); the new keys converge
to the registry on the same poll cycle.

**What a partner does today:**

Partners do not receive a Trust admin key: `admin.sign` stays with the Trust
operator. A partner registers through the Accounts service (§2.3a), which
authenticates you, then makes the admin-gated `POST /register` on your behalf with
its own admin credential:

1. Sign in to the Accounts service (`shn login --accounts <url>`).
2. Generate X25519 and Ed25519 key pairs for your holder (`shn register` does this
   for you, or loads them from `-out`).
3. `shn register --accounts <url>` with your role, id and gateway `baseURL` (public
   https — see the baseURL requirements above); the Accounts service checks your
   request and forwards the registration body, with your `pop`, to `POST /register`.
4. Within ~3 seconds (one poll cycle), Hub and Authorization Framework will route to
   your `baseURL` and accept assertions signed by your `signPub`.

The direct, admin-signed `POST /register` above is the operator's path (and the
authoritative wire spec the Accounts service drives).

### 2.3a Self-serve registration via the Accounts service (preview environment)

Developers can register clients against the preview environment without obtaining a
Trust admin credential out of band. The **Accounts service** (`accounts.shn-preview.org`) is a Cognito-gated
developer-onboarding control plane that wraps `POST /register` on your behalf.

Use the `shn` CLI with the `--accounts` flag:

```sh
shn login --accounts https://accounts.shn-preview.org   # browser Cognito login, token cached
# No browser on this machine (SSH/CI)? Add --no-browser — the CLI prints a URL to
# open anywhere and you paste back the code it shows.
shn register --accounts https://accounts.shn-preview.org \
  --role provider --name acme --base-url https://acme.example -out ./keys
shn clients --accounts https://accounts.shn-preview.org  # list your clients
shn revoke <id> --accounts https://accounts.shn-preview.org
```

The `--accounts` path is the **Cognito-gated self-serve** path for preview-environment
onboarding. The admin-gated direct `POST /register` (§2.3) remains the canonical
operator/Trust path and the authoritative wire spec for all participants — the
Accounts service is an additive convenience layer over it.

**How the registration says you were admitted.** The Accounts service records, on your
client, which app client minted the sign-in that created it, and the registration it
sends names that as its `admission` (§2.3): `self-onboarded` for a developer's own
sign-in through the CLI app client (the `shn` CLI's), `provisioned` for SHN's own machine user registering a
gateway SHN runs for its own testing (hosted gateways are not offered to participants). It comes from the client as created, never from anything the
proof-of-possession step sends. A client created before the network recorded this, or
whose sign-in matched both app clients, registers with no admission: the holder's
admission stays unknown (from the network's deploy).

> **Note:** The full self-serve round-trip (login → register → list →
> revoke) is interactive (browser Cognito login) and is verified operator-side
> after each deploy.

**Payer identities on an access request.** A payer applicant declares the payer
identities it operates on its access request (the portal's request-access form, or
`POST /access-requests` on the Accounts service) as `payerIds`, an array of
`{ "system", "value" }`. Each is an identifier-system URI and a value, both present,
neither containing whitespace or `|`, with no identity twice and at most 16. For
example:

```
{ "payerIds": [ { "system": "urn:oid:2.16.840.1.113883.6.300", "value": "00001" } ] }
```

A request that breaks this is refused `400 invalid payerIds: …`, and the message
names the expected form. A declared identity is a claim, not authority: the
operator vouches it (correcting it with you if needed) when approving the request,
or later for an approved organization, and only a vouched identity passes the checks
below.

**Payer identities acquired after onboarding.** A payer client re-declares the
identities it is routed for with `PUT /clients/{id}/payer-ids` on the Accounts
service, authenticated as the client's owner:

```
PUT /clients/<client id>/payer-ids
Authorization: Bearer <developer token>

{ "payerIds": [ { "system": "…", "value": "…" } ] }
```

The set REPLACES the client's declared identities (an explicit `[]` withdraws them
all; an absent field is a `400`). Every identity in it must be one an operator
vouched for your organization — the same check `/pop` applies at registration,
so an unvouched one is refused
`403 payer-id <system>|<value> not authorized for this org` and nothing is
forwarded. Ask the operator to vouch it first. Accepted requests are forwarded to
the registrar's `PUT /register/{id}/payer-ids` (§2.4) under the Accounts service's
own admin credential; the registrar's refusals — notably `409` for an identity
another holder already holds — come back verbatim, and your client's
declared set is left as it was. From the network's deploy, verbatim includes the
registrar's `application/problem+json` Content-Type (§2.3). The client must be `active` and `role=payer`.

**Provider NPIs.** A provider is routed a payer's attachment-request Task by the
organization NPIs the network attests it for (`PUT /register/{id}/provider-ids`,
§2.4). A provider applicant may list them on its access request as `providerIds`, an
array of `{ "system", "value" }` in the NPI system only
(`http://hl7.org/fhir/sid/us-npi`), each a 10-digit NPI with a valid check digit,
none twice, at most 16. A request that breaks this is refused
`400 invalid providerIds: …`. Listing an NPI is a claim, never authority: it routes
nothing. Once your organization is approved, the operator looks each NPI up in the
NPPES registry, confirms that it names an organization, and vouches it for your
organization with the record of that check. An NPI already vouched for another
organization is not vouched for yours.

Your provider client then publishes a set of its vouched NPIs with
`PUT /clients/{id}/provider-ids` on the Accounts service, authenticated as the
client's owner:

```
PUT /clients/<client id>/provider-ids
Authorization: Bearer <developer token>

{ "providerIds": [ { "system": "http://hl7.org/fhir/sid/us-npi", "value": "1234567893" } ] }
```

The set REPLACES the client's published NPIs (an explicit `[]` withdraws them all;
an absent field is a `400`). Every NPI in it must be one an operator vouched for your
organization, or it is refused
`403 provider-id <system>|<value> is not granted to this org: an operator vouches it first`
and nothing is forwarded. Accepted requests are forwarded to the registrar's
`PUT /register/{id}/provider-ids` (§2.4), each with the record of the operator's
check, under the Accounts service's own admin credential. The registrar's refusals
come back verbatim, from the network's deploy with the registrar's
`application/problem+json` Content-Type (§2.3). The client must be `active` and `role=provider`. When the
operator withdraws a vouch, the NPI is withdrawn from your provider too. Changes to
one organization's NPIs run one at a time: a request that arrives while another is
in progress for too long is refused
`503 another change to this organization's provider NPIs is in progress: nothing was changed; retry`,
with `Retry-After`, and is safe to retry.

**Publishing against your read.** A publish may carry `If-Match` with the `generation`
your state read answered (below), quoted: `If-Match: "<generation>"`. The registrar
then checks it, under the holder's lock, as it applies the publish: if the set has
changed since your read, whatever changed it (another publish, an operator's change,
or a rolled-back removal that withholds the NPIs), nothing is published and the publish
is refused `412 the published set changed since your read: nothing was published; read it again`.
Read the state again and decide anew. An `If-Match` that isn't one quoted generation is
refused `400` before anything is read or sent. Without `If-Match`, the publish is made
against the set as it stands when the Accounts service reads it, as before: a change
that lands while it runs is refused
`409 the published set changed while this change ran: nothing was published; retry`.

`GET /clients/{id}/provider-ids`, authenticated the same way, reads your provider
client's state:

```json
{ "granted":   [ { "system": "http://hl7.org/fhir/sid/us-npi", "value": "1234567893" } ],
  "published": [],
  "withheld":  { "reason": "removal-rolled-back", "at": "2026-11-05T17:12:15Z", "removal": "revoked" },
  "generation": "41" }
```

- `granted`: the NPIs an operator vouched for your organization, the ones a publish
  may name.
- `published`: the NPIs the registrar publishes for the client now (`[]` for none).
- `withheld`: present only while the registrar withholds the client's NPIs after a
  rolled-back removal (§2.4); publish your granted NPIs again to clear it. Its
  `removal` says which removal the rollback undid: `revoked`, `revoked-compromised`,
  `deregistered`, or `unknown` when the registrar's mark does not say. The Accounts
  service republishes the NPIs on its own after `revoked` and `deregistered` only.
- `generation`: the published set's generation, read with `published` and `withheld`,
  an opaque string: send it back as `If-Match` to publish against this read. Absent
  when the registrar doesn't know the client.

It is refused as the `PUT` is (`404` unknown client, `403` another organization's
client, `400` not a provider). When the registrar can't be read, or its answer
doesn't say whether the NPIs are withheld or what their generation is, it's refused
`502 the registrar could not be read: nothing is known about the published set; retry`,
never answered with the state left out.

### 2.4 Credential lifecycle — revoke and deregister

A dynamically-registered holder can be removed two ways: the Trust operator can
**revoke** it, or the holder can **deregister itself** for a clean exit. Both are
restricted to dynamic holders — a founding holder from the manifest cannot be
removed at runtime (409).

**`POST /revoke`** — Trust-operated revocation.

Header: `X-Holder-Assertion: base64(json(assertion))` — a holder assertion (§3)
signed by the **Trust admin key** (`adminPub`) or the Accounts service's admin key
(`accountsAdminPub`), `audience` = `"registrar"`. Same gate as `POST /register`.

Body (JSON):

```json
{ "id": "external-payer" }
```

The holder's signing key is kept as a retired key, and the id cannot be
registered again (§2.3). With `"compromised": true` the Trust operator also
states that the key is compromised: it stops authenticating the holder's
records, apart from those the network had already sealed, and no holder may
register or rotate to it.

Rejection cases:

| Condition | Status |
|---|---|
| Missing or invalid Trust admin credential (including a replayed `jti`) | 401 (`"missing or invalid Trust admin credential"`) |
| Body is not valid JSON, or `id` absent | 400 (`"id required"`) |
| `id` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| Registrar store read or removal unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| No such (dynamic) holder | 404 (`"no such holder"`) |
| Lifecycle audit append failed (the removal is rolled back, fail-closed; a provider's identifiers are withheld, below) | 502 (`"lifecycle audit failed"`) |
| Success | 204 (No Content) |

**`DELETE /register/{id}`** — holder-initiated clean exit (RFC 7592 client
configuration DELETE).

Authenticated by the holder's **own** key, not the admin key: the
`X-Holder-Assertion` header must be a holder assertion (§3) signed by the
registered `signPub` of `{id}`, with `holderId == {id}` and `audience ==
"registrar"`. A holder may only deregister itself.

```
DELETE /register/external-payer
X-Holder-Assertion: base64(json(assertion))   // holderId="external-payer", audience="registrar", signed by external-payer's signPub
```

Rejection cases:

| Condition | Status |
|---|---|
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| Registrar store read unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| No such (dynamic) holder | 404 (`"no such holder"`) |
| Assertion missing, not signed by `{id}`'s `signPub`, `holderId != {id}`, or its `jti` already used | 403 (`"a holder may only deregister itself"`) |
| Registrar store removal unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| Lifecycle audit append failed (the removal is rolled back, fail-closed; a provider's identifiers are withheld, below) | 502 (`"lifecycle audit failed"`) |
| Success | 204 (No Content) |

Note: `{id}` existence is checked before authentication, so an unknown id returns
404 rather than 403. This is intentional and matches RFC 7592 semantics — the
`/holders` feed is already public, so the 404 leaks nothing new.

**A rolled-back removal withholds a provider's identifiers.** A revoke or a
deregistration whose lifecycle record cannot be appended is rolled back: the holder
comes back with its keys, its declaration and its test-participant mark. It does not
come back with its provider identifiers. The registrar captured them before the
removal, and an NPI grant may have been revoked since: one withdrawn from the holder
after the capture, or one revoked while the holder was out, when a revoke found no
holder to withdraw it from. So the restored holder publishes no NPI, and its set is
**withheld** until its next publish:
- the operator's view of the holder, `GET /admin/holders/{id}`, serves
  `providerIdsWithheld` (`reason`, today always `removal-rolled-back`, `at`,
  `providerIds`, the identifiers the removal took out, and `removal`, which removal the
  rollback undid: `revoked`, `revoked-compromised` or `deregistered`), so the set reads
  as a republish owed, not as a published empty set. A mark from before the registrar
  kept them has no `providerIds` and no `removal`. A compromised-key revoke rolled back
  over a mark already there makes it `revoked-compromised`. `GET /holders` never carries
  any of it;
- the withholding is audited as `provider-ids-withheld` (§2.5). If that record cannot
  be appended either, the mark in the registrar's store stands as its record;
- the next successful `PUT /register/{id}/provider-ids` clears it, an empty set
  included, and is audited as `provider-ids-attested`, not as a fence. A
  `POST /register/{id}/provider-ids/fence` does not clear it. The Accounts service
  checks that publish against the organization's grants as they stand: a publish that
  names a revoked NPI is refused whole, and nothing is bound.

The Accounts service republishes a withheld provider client's NPIs on its own, normally
within a minute: the set the mark keeps, less each NPI whose grant to the client's
organization does not stand at that moment, so an NPI revoked meanwhile, or granted
since to another organization, is never bound again, and less each NPI another holder
is bound to then; an empty set when none is left, which clears the mark. It publishes
as `PUT /clients/{id}/provider-ids` does, made against the set's generation, and leaves
a client whose publish it cannot complete for its next pass. It does not republish the
set of a rolled-back compromised-key revoke, nor of a mark that does not name its
removal: the Accounts service keeps those NPIs withheld from a key believed compromised
until someone acts. Nor does it republish a test participant's. A provider gateway SHN runs for its own
testing has its NPIs also republished by SHN's provisioning service from its record: the record's
NPIs the organization still holds a grant for, except, as the Accounts service, after
a compromised-key revoke or a removal the mark does not name: it publishes nothing for
that gateway then, and tells staff once, until a publish clears the mark.
A mark from before the registrar kept the set is the developer's to clear: read
`GET /clients/{id}/provider-ids` (§2.3a), and send `PUT /clients/{id}/provider-ids` to
the Accounts service again with the NPIs the organization holds a grant for. Until a
republish, a payer's gateway refuses a Task addressed to them (`routing`).

**`GET /register/{id}`** — a holder reads its own registration (RFC 7592
client-configuration read).

It answers what the registrar holds for the holder, with its request frames as the two
sets the registrar keeps (`PUT /register/{id}/capabilities` below): `requestFrames`, the
effective set `GET /holders` serves; `registeredRequestFrames`, the set its registration
or its last rotation carried; and `declaredRequestFrames`, the set its own system
declared, absent when it declared none of its own and `[]` when it declared that it
accepts none. A caller that keeps the registration's set current compares and writes
that set (a rotation), never the declared one. From the network's
deploy, it also carries `cdsServicesDigest`, the digest of the CDS service listing the
registrar holds for the holder, when it holds one (§2.4); never the listing itself. The
answer carries no keys, and is sent with `Cache-Control: no-store`.

Auth: holder-self, as for deregistration and rotation: the `X-Holder-Assertion` header
must be signed by `{id}`'s **current** `signPub`, with `holderId` == `{id}`, audience
`"registrar"`, unexpired, and its `jti` used once (§3.4). A holder reads only itself. A
revoked or deregistered holder is no longer registered and is answered 404, and a
retired key, whether superseded or compromised, no longer verifies.

```
GET /register/external-payer
X-Holder-Assertion: base64(json(assertion))   // holderId="external-payer", audience="registrar", signed by external-payer's current signPub
```

```json
{ "id": "external-payer", "role": "payer", "baseURL": "https://payer.example",
  "messageFrames": ["v1"], "contractVersions": ["pa.pas@2.2"],
  "requestFrames": ["v1", "v1op", "v1opsub"],
  "registeredRequestFrames": ["v1", "v1op"],
  "declaredRequestFrames": ["v1", "v1op", "v1opsub"] }
```

| Condition | Status |
|---|---|
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| Registrar store read unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| No such (dynamic) holder, including a revoked or deregistered one | 404 (`"no such holder"`) |
| Assertion missing, not signed by `{id}`'s current `signPub`, `holderId != {id}`, another audience, outside its validity, or its `jti` already used | 403 (`"a holder may only read its own registration"`) |
| Success | 200 |

As for deregistration, `{id}` existence is checked before authentication; the public
`/holders` feed already reveals it.

**`PUT /register/{id}`** — key-rotation (RFC 7592 client-configuration update).

A dynamically-registered holder can re-key itself in place, rotating **both** its
`encPub` and `signPub` without a deregister/re-register cycle. Like deregister, this
is authenticated by the holder's **current** key and is restricted to dynamic holders.

Auth: the `X-Holder-Assertion` header must be a holder assertion (§3) signed by the
holder's **current** registered `signPub`, with `holderId == {id}` and `audience ==
"registrar"`. The `jti` is consumed one-time-use, like the other holder-self
operations (§3.4). The current key authenticates the request; the new key proves
itself via the body PoP below.

Body: a full holder record (the same `holderDTO` shape as `POST /register`, §2.3),
carrying the **new** `encPub`/`signPub` and a fresh `pop`:

```
PUT /register/external-payer
X-Holder-Assertion: base64(json(assertion))   // holderId="external-payer", audience="registrar", signed by external-payer's CURRENT signPub
```

```json
{
  "id":      "external-payer",
  "role":    "payer",
  "encPub":  "<base64 X25519 32-byte public key — NEW>",
  "signPub": "<base64 Ed25519 32-byte public key — NEW>",
  "baseURL": "https://external-payer.example.com",
  "messageFrames": ["v1"],
  "contractVersions": ["pa.crd@2.0", "pa.dtr@2.0", "pa.pas@2.0"],
  "pop":     "<base64 Ed25519 signature over the canonical payload, by the NEW signPub private key>"
}
```

The `pop` is the same canonical proof-of-possession as registration (§2.3): an
Ed25519 signature over `id + "\n" + role + "\n" + encPub + "\n" + signPub + "\n" +
baseURL`, but here signed with the **new** `signPub`'s private key (proving the
rotator controls the key it is rotating to). **Re-key only:** `role` and `baseURL`
in the body MUST equal the existing record.

**The replaced signing key, for a rotation's overlap.** From shn-sdk v1.12.0, `shn rotate`
keeps the signing key it replaces, with the manifest naming the holder and never the
encryption key, in its key directory's `predecessor` subdirectory, readable and writable by
the owner alone, once the registrar accepts the new keys, replacing what an earlier rotation
kept there. Its output says to set the Smart Gateway's `IDENTITY_PREDECESSOR_DIR` to that
directory for the overlap window and to remove the directory once the window ends. From
shn-gateway v1.13.0 the gateway reads and checks that setting at start (shn-gateway
`docs/CONFIGURATION.md`); from that release a provider's gateway that takes a payer's
Subscription to its Tasks' changes (`cdex-task-subscribe`) verifies its notification credential
under it, and the other topic Subscription legs that use it are served from the release that
serves them. A rotation the registrar refuses keeps nothing, and one that cannot copy the key
aside (a key directory it cannot write) sends nothing. One the registrar accepted whose
replaced key cannot be kept still writes the new keys, and exits 3. Run one rotation of a key
directory at a time: two run at once on one directory can each remove the other's staging, and
leave neither replaced key kept.

**Rotation refreshes `messageFrames` from the submitted body** — unlike the
operator-attested fields, the capability declaration is a property of the *current*
build, so the registrar re-reads it from every rotate. **Include `messageFrames` on
every rotate**, or your advertised capability silently resets to legacy (no framing);
a codec-capable SDK/gateway build re-stamps it for you, so a library-driven rotate
carries it automatically — hand-built rotate bodies must not drop it.

**Rotation refreshes `contractVersions` the same way** — same rule as
`messageFrames`: it is a self-declared property of the *current* build, not an
operator-attested field, so the registrar re-reads it from every rotate rather than
carrying the prior value forward. **Include `contractVersions` on every rotate**
you submit by hand, or your advertised set silently clears. `shn rotate` re-declares
the set the registrar holds for you now, read from `/holders`, unless you pass
`--contract-versions`, and it refuses to rotate when it cannot read that set;
`shn register` declares its build's default unless you pass `--contract-versions`.
After you change your gateway's declared set, rotate with `--contract-versions` and
the new set: a rotate without it re-declares the old one. The registrar
admission-validates shape only (grammar `^[a-z0-9]+(\.[a-z0-9]+)*@[0-9]+(\.[0-9]+)*$`,
≤16 tokens, each 3–48 bytes) — same as at registration (§2.3) — and the tokens
remain outside the PoP signing payload, so rotating them never changes your `pop`.
This is additive: no `wireProtocolVersion` bump was needed to add it. An originating
Smart Gateway reads the declaration to choose each leg's contract line (§8.6).

**Rotation refreshes `requestFrames` the same way** — it is the current build's
self-declared request-frame set (§6.3), re-read from every rotate. A library-driven
rotate (`shn rotate`, `Identity.Registration`) carries the build's set, which is how a
holder registered with an earlier SDK comes to declare `"v1op"` (pass
`shn rotate --request-frames v1` while the Smart Gateway serving your base URL is older
than v0.44.0); a hand-built rotate body that omits `requestFrames` clears it, and
requests to you are then sent bare.

**Rotation replaces `legs` only when the body carries them.** A rotate body with a
`legs` list, `[]` included, replaces the legs held; one without `legs` says nothing
about them, and the registrar keeps them, so a rotation by a build that does not
declare legs never takes them from the system that declared them
(`PUT /register/{id}/capabilities` below). A rotation never changes the declared
`attachmentMaxBytes` — a rotation body may repeat the value held, and one carrying
another is refused `400` — nor, from the network's deploy, the declared `tokenClaims`: a
rotation body may repeat the claims held, as `GET /holders` serves them, and one carrying
others, `[]` where claims are held or claims where none are, is refused `400`. It keeps
the issue time of the last capabilities declaration.

**Rotation NEVER changes `payerIds`** — they are operator-attested, not
self-declared (§2.3), so a rotate body may omit them (every library-driven
rotate does) or repeat the set the registrar already holds, and the attested set is
carried forward untouched either way. A body carrying a *different* set is refused
`403` rather than silently dropped; the route that changes them is
`PUT /register/{id}/payer-ids` below.
The same holds for a provider's `providerIds`: the route that changes them is
`PUT /register/{id}/provider-ids` below.

**Re-declaring without new keys.** A `PUT /register/{id}` whose `encPub` and
`signPub` equal the registered keys is accepted the same way (the `pop` is signed
with the current key): it refreshes only the self-declared lists above. It is
audited as `redeclared` rather than `rotated` (§2.5).

Rejection cases (checks are ordered):

| Condition | Status |
|---|---|
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| Registrar store read unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| No such (dynamic) holder | 404 (`"no such holder"`) |
| Assertion missing, not signed by `{id}`'s **current** `signPub`, `holderId != {id}`, or its `jti` already used | 403 (`"a holder may only rotate itself"`) |
| Body is not valid JSON | 400 (`"bad request body"`) |
| `id` in body does not match `{id}` in the path | 400 (`"id in body must match path"`) |
| `id` or `baseURL` contains a control character | 400 (`"id/baseURL must not contain control characters"`) |
| `role` or `baseURL` differs from the existing record | 400 (`"rotation changes keys only; role/baseURL must match"`) |
| `payerIds` present and different from the attested set | 403 (`"payerIds are operator-attested; a holder cannot change its own payer identities"`) |
| `providerIds` present and different from the attested set (`[]` included) | 403 (`"providerIds are operator-attested; a holder cannot change its own provider identifiers"`) |
| `messageFrames`, `contractVersions`, `requestFrames` or `legs` breaks its limits | 400 (the same messages as `POST /register`, §2.3) |
| `attachmentMaxBytes` present and different from the value held | 400 (`"attachmentMaxBytes is declared by the holder's system (PUT /register/{id}/capabilities), not by a registration or rotation"`) |
| `cdsServices` present, even `null` or `[]`: a rotation keeps the CDS service listing the holder's system declared (§2.4) (from the network's deploy) | 400 (`"cdsServices is declared by the holder's system (PUT /register/{id}/capabilities), not by a registration or rotation"`) |
| `tokenClaims` present as a list and not the claims held, `[]` and none held distinct (from the network's deploy) | 400 (`"tokenClaims are declared by the holder's system (PUT /register/{id}/capabilities), not by a registration or rotation"`) |
| New `encPub` / `signPub` malformed (not valid base64 / wrong length) | 400 (`"malformed encPub/signPub"`) |
| New `encPub` is a low-order X25519 key (from shn-gateway v1.9.0, the network's deploy); the record held is unchanged | 400 (`"encPub is a low-order X25519 key (all zero, or a point of small order): anything sealed to it can be opened by anyone, so it cannot authenticate this holder; generate a new encryption key pair"`) |
| `pop` absent or malformed (not valid base64 / empty) | 400 (`"missing registration proof-of-possession"`) |
| `pop` does not verify against the **new** `signPub` | 401 (`"registration proof-of-possession failed"`) |
| New `signPub` is marked compromised, for this holder or any other | 409 (`"signing key is marked compromised"`) |
| Registrar store update unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| Lifecycle audit append failed (keys rolled back, fail-closed) | 502 (`"lifecycle audit failed"`) |
| Success | 200 (OK) |

**`PUT /register/{id}/payer-ids`** — operator-attested payer-identity update.

A payer acquires identities after it is admitted: an EHR assigns it a payer id, it
merges, it opens a line of business. This route REPLACES the holder's attested set
without re-admission, under the same authority as `POST /register` — it is
admission's attestation applied later, never a self-declaration. It also applies
the entry-shape rules in the table below, which admission does not check today
(§2.3).

Auth: the `X-Holder-Assertion` header must be a **Trust admin** assertion, exactly as
for `POST /register` (§2.3): `audience` `"registrar"`, with the `jti` consumed
one-time-use (§3.4). A holder's own assertion is refused `401`: a holder
declares its capabilities, never the identities the network routes to it.
Participants reach this through their own front door instead — the accounts service's
`PUT /clients/{id}/payer-ids` (§2.3a), which checks the identities against the ones an
operator vouched for that org and then makes this call server-side. A gateway SHN runs
for its own testing gets it from SHN's provisioning service, which publishes the
difference when its `payerIds` change.

```
PUT /register/external-payer/payer-ids
X-Holder-Assertion: base64(json(assertion))   // Trust admin, audience="registrar"
```

```json
{ "payerIds": [ { "system": "urn:oid:2.16.840.1.113883.6.300", "value": "00078" },
                { "system": "http://ehr.example.org/payer-id", "value": "204" } ] }
```

The set is a REPLACE, not a union: an identity the body omits is withdrawn, and an
explicit `[]` withdraws all of them. An **absent** `payerIds` field is a malformed
request, not "leave them alone" — re-declaring capabilities is `PUT /register/{id}`.
A withdrawn `(system, value)` is immediately free for the holder that actually holds
it. Success is 200, and `GET /holders` (and the operator payer-id view) carries the
new set at once; the Hub and Authorization Framework see it on their next poll.

Rejection cases (checks are ordered):

| Condition | Status |
|---|---|
| Missing or invalid Trust admin credential (including a holder's own assertion, or a replayed `jti`) | 401 (`"missing or invalid Trust admin credential"`) |
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| Body is not valid JSON | 400 (`"bad request body"`) |
| `payerIds` absent | 400 (`"payerIds required (an empty array withdraws every identity)"`) |
| More than 16 entries | 400 (`"too many payerIds"`) |
| An entry missing `system` or `value` | 400 (`"payerIds entries require both system and value"`) |
| An entry's `system`/`value` contains whitespace or `\|` (FHIR's reserved token delimiter — the same rule the self-serve path applies, §2.3a) | 400 (`"payerId system/value must not contain whitespace or '\|'"`) |
| The same entry twice | 400 (`"payerIds entries must be distinct"`) |
| Registrar store read unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| No such (dynamic) holder | 404 (`"no such holder"`) |
| The holder's role is not `payer` | 400 (`"payerIds are only valid for role=payer"`) |
| A `(system, value)` is already bound to ANOTHER holder — ambiguity is refused, never resolved | 409 (`"payer-id already registered to another holder"`) |
| Registrar store write unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| Lifecycle audit append failed (the set is rolled back, fail-closed) | 502 (`"lifecycle audit failed"`) |
| Success | 200 (OK) |

The transition is audited as `payer-ids-attested` (§2.5), with the admin key's label
in `scope` — so the record says which authority attested the change.

**`PUT /register/{id}/provider-ids`** — operator-attested provider identifiers.

A provider's identifiers are the organization NPIs (`http://hl7.org/fhir/sid/us-npi`)
an operator has attested it for: the NPI system only, an NPI of an organization (an
NPPES Type 2 entity) only, each bound to one holder. They are attested here and
nowhere else: never at registration, never by the holder's own key. This route
REPLACES the provider's attested set under the same Trust admin authority as
`PUT /register/{id}/payer-ids`, and each identifier stands only on the operator's
recorded check of it, which the registrar keeps with the attestation (the operator's
provider-id view, `GET /admin/provider-ids`) and never serves on `GET /holders`.

An NPI's digits do not say whether it was issued to an organization or to a person.
The registrar checks the NPI's form only (10 digits whose last is the check digit
over the other nine with the `80840` prefix). That the NPI names an organization is
the operator's statement, made in the recorded check (`entityType`), after looking the
NPI up in the NPPES registry.

Auth: a **Trust admin** assertion, as for `PUT /register/{id}/payer-ids`. A holder's
own assertion is refused `401`. Participants reach this through the Accounts
service's `PUT /clients/{id}/provider-ids` (§2.3a), which checks each NPI against the
ones an operator vouched for that organization and forwards the record of each check
with it.

```
PUT /register/acme-provider/provider-ids
X-Holder-Assertion: base64(json(assertion))   // Trust admin, audience="registrar"
If-Match: "41"                                // the set's generation (below)
```

```json
{ "providerIds": [ { "system": "http://hl7.org/fhir/sid/us-npi", "value": "1234567893",
                     "evidence": { "method": "nppes-manual", "entityType": "organization",
                                   "name": "Acme Medical Group",
                                   "checkedAt": "2026-11-04T15:00:00Z" } } ] }
```

Each entry's `evidence` is the record of the operator's check: `method` (`nppes-manual`,
the operator's own NPPES lookup), `entityType` (`organization`, as the registry lists
the NPI), `name` (the organization's name as the registry lists it, at most 200
bytes, without control characters) and `checkedAt` (when the check was made, not
after the attestation). The check is made through one verification step: a check that
does not vouch the identifier, or that cannot be made, leaves the attested set as it
was.

The set is a REPLACE: an identifier the body omits is withdrawn, and `[]` withdraws
all of them. An **absent** `providerIds` field is a malformed request. Success is 200,
and `GET /holders` carries the new set at once.

**The precondition.** Each holder's attested set has a generation. Every change moves
it, a fence's included (below), and no generation is ever given twice. The operator's
view of the holder, `GET /admin/holders/{id}`, serves it as `providerIdsGeneration`,
read in one snapshot with `providerIds`, and a successful update answers the new one
as its `ETag`. Send it back as `If-Match: "<generation>"`. An update made against a
generation the set has since moved past is refused `412`, with nothing changed, so an
update computed before another change, one that arrives late included, cannot apply.
`If-Match` must be one strong, quoted generation: `*`, a list, a weak tag or an
unquoted value is refused `400`, and an update without `If-Match` is refused `428`,
with nothing changed. A founding holder has no generation, and
its update is refused `409` as before.

An update that changes nothing, the same identifiers on the same evidence, is a fence:
it moves the generation and is audited as `provider-ids-fenced`. An attestation is
added to the record only for an identifier new to the set or on new evidence. One
re-sent on the same evidence keeps the attestation that made it.

Rejection cases (checks are ordered):

| Condition | Status |
|---|---|
| Missing or invalid Trust admin credential (including a holder's own assertion, or a replayed `jti`) | 401 (`"missing or invalid Trust admin credential"`) |
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| `If-Match` is not one strong, quoted generation (`*`, a list, a weak tag, unquoted) | 400 (`"If-Match must be one generation, quoted, as GET /admin/holders/{id} serves it in providerIdsGeneration: If-Match: \"<generation>\""`) |
| No `If-Match` | 428 (`"If-Match is required: the generation, quoted, as GET /admin/holders/{id} serves it in providerIdsGeneration"`) |
| Body is not valid JSON | 400 (`"bad request body"`) |
| `providerIds` absent | 400 (`"providerIds required (an empty array withdraws every identifier)"`) |
| More than 16 entries | 400 (`"too many providerIds"`) |
| An entry's `system` is not exactly `http://hl7.org/fhir/sid/us-npi` (a TIN, or any other system) | 400 (`"providerIds admit only the NPI system (http://hl7.org/fhir/sid/us-npi)"`) |
| An entry's `value` is not 10 digits with a valid check digit | 400 (`"providerIds value must be a 10-digit NPI with a valid check digit"`) |
| The same entry twice | 400 (`"providerIds entries must be distinct"`) |
| An entry without `evidence` | 400 (`"providerIds[<n>].evidence is required: the recorded check that vouches it"`) |
| A `test-attestation` entry under any admin credential but a Trust operator's (the Accounts service's included) | 403 (`"providerIds[<n>] is a test attestation, made by a Trust operator only"`) |
| Registrar store read unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| No such (dynamic) holder | 404 (`"no such holder"`) |
| The holder's role is not `provider` | 400 (`"providerIds are only valid for role=provider"`) |
| An identifier is already bound to a founding holder | 409 (`"provider-id already registered to another holder"`) |
| The check could not be made | 502 (`"provider identifier verification failed"`) |
| The check does not vouch an entry (its `evidence` is incomplete, names another method or entity type, or was made after now) | 400 (`"providerIds[<n>] is not vouched: <reason>"`), the reason naming the `evidence` field |
| `If-Match` names a generation the set has moved past (nothing is changed) | 412 (`"the holder's provider identifiers changed since that generation: read them again (GET /admin/holders/{id}) and retry"`) |
| An identifier is already bound to ANOTHER dynamic holder | 409 (`"provider-id already registered to another holder"`) |
| Registrar store write unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| Lifecycle audit append failed (nothing is changed, fail-closed) | 502 (`"lifecycle audit failed"`) |
| Success | 200 (OK), with `ETag: "<generation>"` |

The transition is audited as `provider-ids-attested`, or `provider-ids-fenced` for a
fence (§2.5), with the admin key's label in `scope`.

**Test attestations (a test participant's documentation-example NPI).** A test
participant is a reference participant the network runs to prove its own routes. It
has no NPPES record to check, so a second evidence method, `"method": "test-attestation"`,
admits one documentation-example NPI for it, recorded as exactly that and never as an
NPPES check. A test attestation stands only when all three hold:
- the registrar admits test attestations, by its own configuration
  (`REGISTRAR_TEST_ATTESTATIONS`). Production's registrar never does;
- the holder carries the operator's test-participant mark (below);
- the NPI is a published documentation example: today only `1234567893`, the
  organization NPI of the CDex IG's example Tasks.

Only a Trust operator makes a test attestation: under any other admin credential, the
Accounts service's included, an entry with this method is refused `403` and nothing
changes. The Accounts service forwards NPPES checks only.

The record still names the example organization (`entityType` `organization`, `name`)
and when the statement was made (`checkedAt`). Each missing condition is a `400`
(`providerIds[<n>] is not vouched: <reason>`), and any other NPI never takes this path.
A mark that cannot be read is a `502` (`provider identifier verification failed`), and
the attestation does not stand. A mark cleared while the attestation is being made
refuses it too: `400` (`a test attestation is not vouched: the holder is not marked a
test participant`).
`GET /holders` serves a test-attested NPI as any attested one. The operator's
provider-id view shows its method.

**`POST /register/{id}/provider-ids/fence`** — a fence of a provider's identifiers.

It moves the holder's provider-identifier generation and nothing else: no identifier is
bound or withdrawn, and nothing is added to the attestation record. An update computed
against the generation before it is then refused `412`. The Accounts service fences
each of an organization's provider clients when an operator revokes one of its NPI
grants, so an update an earlier change left in flight cannot bind the revoked NPI
afterwards. Auth: a **Trust admin** assertion, the Accounts service's included, since a
fence changes no binding. `If-Match` is required. There is no body.

```
POST /register/acme-provider/provider-ids/fence
X-Holder-Assertion: base64(json(assertion))   // Trust admin, audience="registrar"
If-Match: "41"
```

| Condition | Status |
|---|---|
| Missing or invalid Trust admin credential (including a holder's own assertion) | 401 (`"missing or invalid Trust admin credential"`) |
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| `If-Match` is not one strong, quoted generation | 400 (`"If-Match must be one generation, quoted, as GET /admin/holders/{id} serves it in providerIdsGeneration: If-Match: \"<generation>\""`) |
| No `If-Match` | 428 (`"If-Match is required: the generation, quoted, as GET /admin/holders/{id} serves it in providerIdsGeneration"`) |
| Registrar store unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| No such (dynamic) holder | 404 (`"no such holder"`) |
| `If-Match` names a generation the set has moved past (nothing is changed) | 412 (`"the holder's provider identifiers changed since that generation: read them again (GET /admin/holders/{id}) and retry"`) |
| Lifecycle audit append failed (nothing is changed, fail-closed) | 502 (`"lifecycle audit failed"`) |
| Success | 200 (OK), with `ETag: "<generation>"` |

The transition is audited as `provider-ids-fenced` (§2.5), with the admin key's label
in `scope`.

**`PUT /register/{id}/test-participant`** — the operator's test-participant mark.

The mark is an operator attribute of a dynamic holder: it makes the holder eligible for
a test attestation and nothing else. Nothing else the network does reads it, and it
never appears on `GET /holders`. The operator's view of the holder
(`GET /admin/holders/{id}`) shows it as `testParticipant` (`setBy`, `setAt`). Body:
`{"testParticipant": true}` marks the holder, and `false` clears the mark. Auth: a
**Trust operator**'s admin assertion. Any other admin credential, the Accounts service's
included, is refused `403`, a holder's own assertion is refused `401`, and registration
never sets the mark. A key rotation keeps it, and it is dropped with the holder.

| Condition | Status |
|---|---|
| Missing or invalid Trust admin credential (including a holder's own assertion) | 401 (`"missing or invalid Trust admin credential"`) |
| An admin credential other than a Trust operator's | 403 (`"the test-participant mark is set by a Trust operator only"`) |
| The registrar admits no test attestations | 409 (`"this registrar takes no test attestations"`) |
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| Body is not valid JSON, or `testParticipant` is not a boolean | 400 (`"bad request body"`) |
| `testParticipant` absent | 400 (`"testParticipant required (true marks the holder, false clears the mark)"`) |
| No such (dynamic) holder | 404 (`"no such holder"`) |
| Clearing the mark while the holder is bound to a test-attested NPI (withdraw the NPI first) | 409 (`"the holder is bound to a test-attested identifier: withdraw it (PUT /register/{id}/provider-ids) before clearing the mark"`) |
| Lifecycle audit append failed (nothing is changed, fail-closed) | 502 (`"lifecycle audit failed"`) |
| Success | 200 (OK) |

The transition is audited as `test-participant-marked` or `test-participant-unmarked`
(§2.5), with the admin key's label in `scope`.

**`PUT /register/{id}/capabilities`** — a holder's own declaration of its capabilities.

What a holder can take is a property of the system answering at its base URL, which
can be newer or older than the build that registered it. That system declares it
itself, each time it starts (from shn-gateway v1.18.0, and again every 6 hours while it
runs) — from shn-gateway v1.1.0, a Smart Gateway from its
catalog and its own settings; from shn-sdk v1.1.0, an SDK `Responder` from the
handlers it has (`Identity.DeclareCapabilities`):

- `legs` — **required**: the legs it takes as recipient (§2.3 `legs`). `[]` declares
  that it takes none; no declaration makes the list absent again.
- `attachmentMaxBytes` — **optional**: the largest single inline attachment (file), in
  bytes after base64 decoding, the holder's system accepts in one documentation
  submission. Each FHIR Attachment with inline `data` counts on its own; an attachment
  by `url` is not measured. A whole number from 1 to 9007199254740991. Absent means
  the holder declares none. Stored and served exactly as declared.
- `requestFrames` — **optional**, from shn-sdk v1.8.0
  (`CapabilityDeclaration.RequestFrames`): the sealed request-frame versions the
  holder's running system accepts (§2.3 `requestFrames`), its full set, each token
  matching `^[a-z0-9]{1,16}$`, at most 8, each named once. Absent leaves the holder
  no declared set, so its registration's set is its own again (below); `[]` declares
  that the system accepts none. A registrar that predates the field ignores it.
- `tokenClaims` — **optional**, from shn-sdk v1.19.0
  (`CapabilityDeclaration.TokenClaims`): the claims of the network's per-leg token (§4.2)
  the holder's running system understands, beyond those every release knows, as its full
  set, each token matching `^[a-z0-9]{1,16}$`, at most 8, each named once; `DeclareCapabilities`
  refuses a set that breaks these rules before anything is sent. A release that does not
  know a claim cannot verify a token that carries it (§4.4), so the network reads this
  declaration to add a claim to a token only where the holders it concerns declare it; it
  adds none today. A release that understands the `custodian` claim declares `"custodian"`:
  the SDK's `SupportedTokenClaims` lists the claims it understands (`TokenClaimCustodian`).
  From shn-gateway v1.18.0 a Smart Gateway declares the claims its SDK understands, so
  `"custodian"`, and declares its capabilities again every 6 hours while it runs, each wait
  moved by up to a tenth either way: a gateway re-declares while it runs.
  **A declared claim lapses unless the running system renews it** (from the network's
  deploy). `GET /holders` serves a holder's declared claims only while the declaration that
  holds them is younger than 24 hours, by the registrar's own clock against the
  declaration's issue time (the assertion's `issuedAt`), and serves an older declaration's claims
  as none, the key absent; the network reads the feed, so it reads them as none too from its
  next read of it, within seconds. While it cannot reach the registrar it keeps the feed it
  last read, lapsed claims included, until a read succeeds. A
  renewal is the same declaration at a newer issue time, taken as any declaration is, and it
  restarts the 24 hours: a running gateway's renewals keep its claims, and one missed renewal
  does not lapse them. A system that declares claims itself, through `DeclareCapabilities`,
  declares again well within every 24 hours to keep them. A system rolled back to a release that never declares stops renewing,
  so its claims lapse within 24 hours, without a Trust operator's clear. The registrar keeps
  the claims and their issue time; the operator view (`GET /admin/holders/{id}`) shows the
  claims as declared, with `tokenClaimsDeclaredAt`, `tokenClaimsAgeSeconds` and
  `tokenClaimsLapsed` (true once the age is 24 hours or more). A declaration refused `409` as
  not newer than the one held can clear them (the `409` row below). While a holder's
  instances run different releases at once, as during a rolling deploy, the last declaration
  taken stands, so a token can reach an instance whose release cannot verify a claim
  another instance declared; this lasts only for the roll, since each instance declares at
  its start.
  Absent declares none, and the holder then has none declared: a system rolled back to a
  release that does not send `tokenClaims` clears, at its first start, the claims a later
  release declared. `[]` declares that the system understands none; neither declares a
  claim. A registrar that predates the field ignores it, so the holder has none declared,
  and the claims `DeclareCapabilities` returns are then nil whatever was sent. From the
  network's deploy, the registrar holds the set as declared and serves it in the holder's
  row (`tokenClaims`, §2.3) until it lapses (above); there is no registration's set beside it. A holder reads its
  own declared claims there, on `GET /holders`: its own read of its registration
  (`GET /register/{id}`) does not return them. A Trust operator can clear them (below).
- `cdsServices` — **optional**, from shn-sdk v1.11.0
  (`CapabilityDeclaration.CDSServices`): the CDS Hooks service listing the holder's own
  system serves, the `services` array of its `GET {CDS base}/cds-services`, as that system
  wrote it: the listing is compacted, never decoded and written again, so every entry's
  members, their order and their values, number spellings and `\u` escapes included, are
  kept, and only insignificant whitespace is removed. A JSON array, at most 64 KiB
  compacted, of objects that each name a non-empty string `id` and `hook`, each id once.
  A listing in which one object names a member twice, at any depth, or that is not valid
  UTF-8, cannot be read unambiguously, and `DeclareCapabilities` refuses it before anything
  is sent, as it does a listing that breaks the rules above. Member names are case-sensitive, as
  JSON specifies: `"ID"` is not `"id"`, so a reader of a listing reads it so, never folding
  case (a Go struct-tag decode folds it). Absent declares none, and `[]` declares a
  listing with no services. A registrar that predates the field ignores it, within its own
  limit on the size of a whole declaration body. From the network's
  deploy, the registrar holds the listing as declared, compacted as above, refuses one that
  breaks these rules (below), and reads each entry's `id` and `hook` by their exact names,
  so an entry that names its id or hook only in another case (`"ID"`, `"HOOK"`) names none
  and is refused; it serves the listing at `GET /holders/{id}/cds-services` and names it
  by its digest in the holder's row (`cdsServicesDigest`, §2.3). Absent, the registrar
  holds none for the holder. From shn-gateway v1.11.0 a payer's Smart Gateway reads its
  own payer's listing case-sensitively too (§7a.4, Hooks and services).

**Request frames: the declared set and the registration's.** The registrar keeps the
set a holder's own system declares apart from the set its registration carried
(`POST /register`, rotation), and serves one effective set everywhere it serves a
holder's `requestFrames` (`GET /holders`, the Hub's feed, every peer): the declared set
when the holder's system declared one, `[]` included, else the registration's. `GET
/holders` omits an empty set, which a peer reads as one that accepts no request frame
(§2.3). A
declaration with `requestFrames` sets the declared set; one without them leaves the
holder with no declared set, so the registration's set is its own again, as for a
holder that never declared. A registration or rotation writes only the registration's
set, so it never undoes a declaration. A gateway declares at each start (from shn-gateway
v1.18.0, and again every 6 hours while it runs), and a release
that does not send `requestFrames` declares none of its own, so a system rolled back to
such a release gives back, at its first start, any set a later release declared. The
operator view (`GET /admin/holders/{id}`) shows both sets, as `registeredRequestFrames`
and `declaredRequestFrames` (absent when none is declared, `[]` when it declares none),
and so does the holder's own read of its registration (`GET /register/{id}` above).

**A founding holder** declares its request frames the same way: what its running
system accepts can differ from the set the manifest stamps for the network's build,
and only that system can say. For a founding holder, `requestFrames` is applied, and,
from the network's deploy, `cdsServices` and `tokenClaims` too, as its own system's
listing and claims, which the manifest does not state; nothing else the declaration states is.
The declaration's `legs` and `attachmentMaxBytes` are checked as for any holder and
answered with the manifest's values, which stand: a gateway declares the legs its
settings take, which can be fewer than the legs the manifest gives its role, and
nothing narrows them. A declaration that states any other field of the holder's record
(`id`, `role`, `encPub`, `signPub`, `baseURL`, `payerIds`, `providerIds`,
`messageFrames`, `contractVersions`, `cdsServicesDigest` (from the network's deploy), `pop`)
is refused `409`: the record is manifest-authoritative. The declared set is kept, served and given back exactly as a
dynamic holder's is, and moves only forward, as below: a declaration without a token
removes it, and one without `requestFrames`, as every gateway before shn-gateway v1.8.0
sends, gives the manifest's set back. The operator view shows both sets once the
holder's system has declared one. The assertion is verified against the manifest's
`signPub` for `{id}`.

The declaration REPLACES `legs` and `attachmentMaxBytes`, whatever set them before, and,
as above, the declared request frames, and, from the network's
deploy, the CDS service listing and the token claims: one without `attachmentMaxBytes`
declares no limit, one without `cdsServices` leaves the holder no listing, and one without
`tokenClaims` leaves it none declared. The parts of one declaration are held together: an
undone declaration (its record not appended) gives back the one before it, and an undone
revocation or deregistration gives back the declaration it took out, whole.
A registration never carries the limit, the listing or the token claims, and a rotation
keeps the limit, the listing, the token claims and, unless its body carries a list, the legs: what a rotation does not state stays as the holder's system declared it, because clearing it
would read as a holder that declares nothing.

Auth: holder-self, as for rotation: the `X-Holder-Assertion` header must be signed by
`{id}`'s **current** `signPub`, with `holderId` == `{id}`, audience `"registrar"` and
its `jti` used once (§3.4), and it must be **body-bound**: its `bh` (§3.1) is the
SHA-256 of the exact body sent.

```
PUT /register/external-payer/capabilities
X-Holder-Assertion: base64(json(assertion))   // holder-self, audience="registrar", bh = hex(sha256(body))
```

```json
{ "legs": ["cdex-attachment-submit", "coverage-eligibility"], "attachmentMaxBytes": 20971520 }
```

**A declaration only moves forward.** The registrar keeps the `issuedAt` of the
assertion that carried the declaration it holds, and accepts a declaration only when
its assertion was issued strictly later. One delivered late, or under an assertion issued
no later than the one held, is refused `409` and cannot undo a newer one; the same
assertion sent again is refused `403` as a used `jti` (§3.4); the same declaration under a
later assertion is accepted and moves the issue time held, which is what a gateway's
renewal sends from shn-gateway v1.18.0. Until the holder's
system first declares, any declaration is newer; a rotation keeps the issue time of
the declaration accepted before it.

Success is 200 with what the registrar stored, the legs sorted (for a founding holder,
the manifest's legs and limit with the declared request frames):
`{"legs":[...],"attachmentMaxBytes":N,"requestFrames":[...]}`, without
`attachmentMaxBytes` when none was declared, and without `requestFrames` when the
declaration carried none (`[]` is answered as `[]`). From the network's
deploy, the answer also carries `cdsServicesDigest`, the digest of the CDS
service listing the registrar holds for the holder (a founding holder's included), when it
holds one; it never carries the listing itself. `GET /holders` carries it at once, and the Hub sees it on its next poll
(§2.3). From shn-sdk v1.11.0, when the answer names a CDS service listing by its digest
(`cdsServicesDigest`, `CapabilityDeclaration.CDSServicesDigest`), `DeclareCapabilities`
requires it to be the digest of the listing declared, and refuses a malformed one or one
named when none was declared; an answer that names none is returned as it is. From the
network's deploy, the answer also carries `tokenClaims` as stored, without them when the
declaration carried none (`[]` is answered as `[]`); from shn-sdk v1.19.0,
`DeclareCapabilities` returns them as `TokenClaims`.

Rejection cases (checks are ordered):

| Condition | Status |
|---|---|
| Body over 128 KiB, from the network's deploy (over 64 KiB before), refused on message integrity: the registrar does not read it | 413 (`"capabilities declaration too large"`) |
| Registrar store read unavailable (a dynamic holder) | 503 (`"store error"`), from the network's deploy (502 before) |
| No such holder | 404 (`"no such holder"`) |
| Assertion missing, not signed by `{id}`'s **current** `signPub` (a founding holder's: the manifest's), `holderId != {id}`, for another audience, expired, its `jti` already used, or not bound to this exact body | 403 (`"a holder may only declare its own capabilities, in the body its assertion binds"`) |
| Body is not valid JSON | 400 (`"bad request body"`) |
| A founding holder's declaration states a field of its record other than `legs`, `attachmentMaxBytes`, `requestFrames`, `tokenClaims` and `cdsServices` (an earlier deploy's registrar ignores `cdsServices` and `tokenClaims`) | 409 (`"founding holder, manifest-authoritative"`) |
| `legs` absent or `null` | 400 (`"legs required (an empty array declares it takes none)"`) |
| `legs` breaks its rules | 400 (the `legs:` messages of `POST /register`, §2.3) |
| `attachmentMaxBytes` is `null` | 400 (`"attachmentMaxBytes: null is not a size; omit it to declare none"`) |
| `attachmentMaxBytes` is not a whole number (a fraction, an exponent, a string) | 400 (`"attachmentMaxBytes: must be a whole number of bytes"`) |
| `attachmentMaxBytes` below 1 | 400 (`"attachmentMaxBytes: must be at least 1"`) |
| `attachmentMaxBytes` above 9007199254740991 | 400 (`"attachmentMaxBytes: must be at most 9007199254740991"`) |
| `requestFrames` is `null` | 400 (`"requestFrames: null is not a set; omit it to declare none of its own, or send [] to declare it accepts none"`) |
| `requestFrames` is not a list of strings | 400 (`"requestFrames: must be a list of tokens"`) |
| `requestFrames` has more than 8 tokens | 400 (`"too many requestFrames"`) |
| A `requestFrames` token does not match `^[a-z0-9]{1,16}$` | 400 (`"requestFrames token must match ^[a-z0-9]{1,16}$"`) |
| A `requestFrames` token is named twice | 400 (`"requestFrames: \"<token>\" is named twice"`) |
| `tokenClaims` is `null` (from the network's deploy, as each `tokenClaims` row; its refusal `type` ends `invalid-token-claims`) | 400 (`"tokenClaims: null is not a set; omit it to declare none, or send [] to declare it understands none"`) |
| `tokenClaims` is not a list of strings | 400 (`"tokenClaims: must be a list of tokens"`) |
| `tokenClaims` has more than 8 tokens | 400 (`"too many tokenClaims"`) |
| A `tokenClaims` token does not match `^[a-z0-9]{1,16}$` | 400 (`"tokenClaims token must match ^[a-z0-9]{1,16}$"`) |
| A `tokenClaims` token is named twice | 400 (`"tokenClaims: \"<token>\" is named twice"`) |
| The body names `cdsServices` more than once, in any letter case, so it names no one listing (from the network's deploy), refused on message integrity | 400 (`"cdsServices: the declaration names it more than once, so it names no one listing"`) |
| `cdsServices` breaks its rules (§2.4 `cdsServices`; from the network's deploy), refused on message integrity; `<i>` counts entries from 0 | 400, in this order: not valid UTF-8 (`"cdsServices: not valid UTF-8, so it cannot be read unambiguously"`); `null` (`"cdsServices: null is not a listing; omit it to declare none, or send [] to declare a listing with no services"`); over 64 KiB compacted (`"cdsServices: <n> bytes compacted, more than 65536"`); not an array (`"cdsServices: not a JSON array"`); one object names a member twice, at any depth, two spellings of one name (a `\u` escape and its character) included (`"cdsServices: an object names the member \"<name>\" twice, so it cannot be read unambiguously"`); an entry that is neither an object nor `null`, anywhere in the array (`"cdsServices: an entry is not an object"`). Then entry by entry, from entry 0, the first entry that breaks a rule is refused, its rules checked in this order: a `null` entry (`"cdsServices: entry <i> is not an object"`); no `id` or no `hook` that is a non-empty string, the member named exactly (`"ID"` is not `"id"`) (`"cdsServices: entry <i> names no id (a non-empty string)"`, then `"cdsServices: entry <i> names no hook (a non-empty string)"`); an id an earlier entry names (`"cdsServices: entry <i> names an id an earlier entry names"`). (A value that is not JSON is refused as a body that is not valid JSON, above.) |
| The assertion was issued at or before the one that carried the declaration held (from the network's deploy, it can clear the held token claims, below) | 409 (`"a newer or the same capabilities declaration is already stored"`) |
| Registrar store write unavailable | 503 (`"store error"`), from the network's deploy (502 before) |
| Lifecycle audit append failed (the declaration is undone, fail-closed) | 502 (`"lifecycle audit failed"`) |
| Success | 200 (OK) |

The declaration is audited as `redeclared` (§2.5).

**A refused older declaration clears token claims it does not state** (from the network's
deploy). A declaration refused `409` because its assertion was issued at or before the one
that carried the declaration held clears the held token claims when its own `tokenClaims`
are not them, compared as sets, absent and `[]` alike declaring none. It is signed by the
holder's own key, so the holder's running system is not the one that declared the held
claims, and claims that are unknown are not declared. The clear is recorded as
`token-claims-cleared`, with `scope` `older-declaration-with-other-claims` (§2.5), and kept
only once the record is appended, under the holder's lock; the refusal is answered `409`
either way, and the declaration's other parts stay as held. One that states the held claims,
as a lagging instance renewing does, keeps them; a holder with none held has none to clear;
and a declaration refused before this, for a replayed or invalid assertion or a body that
breaks a rule above, clears nothing. The registrar remembers the assertions it has taken only
for a while (in memory, about an hour), so an older declaration replayed within its
assertion's lifetime once the registrar no longer remembers it, as after a restart, is refused
`409`, not `403`, and clears the held claims when it states others; the
clear is recorded the same way, and it only stops the network naming the holder as a
custodian until the holder's next declaration. The next declaration taken states the claims
again. A founding holder's declared claims are cleared the same way.

**A Trust operator's clear of the declared request frames.** `DELETE
/admin/holders/{id}/declared-request-frames`, with the Trust operator's admin
credential, removes the set a holder's own system declared, so the registration's set is
its own again. It is the remedy for a stale declared set the holder's system cannot
replace itself: its declarations are refused `409` because its clock is behind the issue
time of the one held, or it runs a release that does not declare its capabilities at
all. A holder with no declared set is answered `204` too, and the clear is recorded
either way. The registrar holds a lock on the holder while the lifecycle record is
appended, so no declaration lands between the clear and its record, and keeps the clear
only once the record is appended.

| Condition | Status |
|---|---|
| No valid Trust admin credential | 401 (`"missing or invalid Trust admin credential"`) |
| A Trust admin credential other than the operator's (the Accounts service's) | 403 (`"a declared set is cleared by a Trust operator only"`) |
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| No such (dynamic) holder | 404 (`"no such holder"`) |
| Lifecycle audit append failed (the clear is not kept) | 502 (`"lifecycle audit failed"`) |
| Registrar store unavailable, before the record or after it (a retry records again) | 503 (`"store error"`), from the network's deploy (502 before) |
| Success | 204 (No Content) |

The clear is audited as `request-frames-cleared`, naming the credential's label (§2.5).

**A Trust operator's clear of the declared token claims** (from the network's deploy).
`DELETE /admin/holders/{id}/declared-token-claims`, with the Trust operator's admin
credential, removes the token claims a holder's own system declared, so it has none
declared. It is the remedy for stale claims the holder's system cannot replace itself: its
declarations are refused `409` because its clock is behind the issue time of the one held,
or it was rolled back to a release that does not declare its capabilities at all. From the
network's deploy, the network closes both without it (a refused older declaration that
states other claims clears them, and claims not renewed lapse within 24 hours, above), and
the clear stays for a Trust operator who would not wait. It
answers, locks and records as the clear of the declared request frames above does: a holder
with no declared claims is answered `204` too, the clear is recorded either way, and it is
kept only once the record is appended. A declaration after it declares the claims again.
From the network's deploy, it clears a founding holder's too: a founding holder's token
claims are its own system's declaration, never the manifest's, so the clear removes them and
nothing else, its record staying the manifest's and its declared request frames and CDS
service listing its own (until then, a founding holder was refused `409`). The clear of the
declared request frames still refuses a founding holder.

| Condition | Status |
|---|---|
| No valid Trust admin credential | 401 (`"missing or invalid Trust admin credential"`) |
| A Trust admin credential other than the operator's (the Accounts service's) | 403 (`"declared token claims are cleared by a Trust operator only"`) |
| `{id}` is neither a founding nor a registered holder | 404 (`"no such holder"`) |
| Lifecycle audit append failed (the clear is not kept) | 502 (`"lifecycle audit failed"`) |
| Registrar store unavailable, before the record or after it (a retry records again) | 503 (`"store error"`) |
| Success | 204 (No Content) |

The clear is audited as `token-claims-cleared`, naming the credential's label (§2.5).

**`PUT /register/{id}/lease`** — a holder's own renewal of its registration (from the
network's deploy): proof, by the holder's current key, that it is alive.

Header: `X-Holder-Assertion: base64(json(assertion))` — a holder assertion (§3) for
`{id}`, signed with the holder's **own current** `signPub`, `audience` = `"registrar"`,
unexpired and used once, as for `PUT /register/{id}`. No body. Neither admin key
renews a holder: they admit and revoke one, and only the holder can attest that it is
alive. A holder whose signing key is lost cannot renew.

A 200 answers when the holder's lease lapses:

```json
{ "leaseExpiresAt": null }
```

`leaseExpiresAt` is always present. `null` says no lease runs: nothing lapses, and the
holder has nothing more to do. Today no lease runs for any holder, so every renewal
answers `null`. A time (RFC 3339, UTC) is when the registration stops being listed on
`GET /holders` unless the holder renews before it.

| Condition | Status |
|---|---|
| `{id}` is a founding holder from the manifest | 409 (`"founding holder, manifest-authoritative"`) |
| No such (dynamic) holder, a revoked or deregistered one included | 404 (`"no such holder"`) |
| The assertion is absent, malformed, expired, for another audience or another holder, signed with a key other than the holder's current one (its retired or compromised keys included, or either admin key), or a replayed `jti` | 403 (`"a holder may only renew itself"`) |
| Registrar store unavailable | 503 (`"store error"`) |
| Lifecycle audit append failed | 502 (`"lifecycle audit failed"`) |
| Success | 200 (OK) |

As for `DELETE`, the `404` before authentication reveals only what `GET /holders`
already serves. A renewal is audited as `renewed`, holder-self (§2.5); a refused one
records nothing.

**Renewing from the SDK.** From shn-sdk v1.18.0, `Identity.RenewLease`
sends the renewal, and `shn renew <id> --registrar <url> -out <keys>` sends it from the
CLI. Each signs at the identity's clock, follows no redirect, and reads the registrar's
answer as one of three outcomes:
- renewed: a `200` it can read, with the lease's expiry or none;
- refused: the registrar's own refusal, a `403` whose problem `type` ends `not-self` or a
  `409` whose `type` ends `founding-holder` (above). Renewing again with the same keys and
  clock is refused the same way;
- unknown: no answer, a redirect, a `404` or `405`, a `5xx`, a `403` or `409` without
  that `type` (from something in front of the registrar), any other status, or a `200` it
  cannot read. A registrar from before the renewal answers `404` or `405`, so neither is
  read as the holder being gone.

An unknown renewal may or may not have been recorded, and renewing again is safe.
`Identity.RenewLease` returns an error for every outcome but renewed. `shn renew` reads
the keys in `-out` and writes nothing. It exits `0` when renewed, `3` when unknown, and
`1` when refused or when the keys cannot be read, in which case it sends nothing; it
says which.

**Operational note — propagation window.** A rotation's 200 (`PUT /register/{id}`) only updates the registrar feed.
The new keys propagate to the Hub and the Authorization Framework on their next
converge poll (~one ~3-second interval, §2.3). Rotate during a quiet moment, and on
the holder side:

- **Keep the old `encPub` private key loaded for ~one poll interval** so you can
  still decrypt envelopes a counterparty addressed to the now-stale `encPub` before
  it observed the new one. The payload-blind network never holds your enc private
  key, so this overlap is entirely a holder-operational responsibility.
- **Tolerate/retry transient assertion-auth blips** until the new `signPub`
  propagates — an in-flight leg may be briefly rejected mid-convergence.

**Propagation.** Revocation and deregistration are **not** push events. The
removed holder disappears from `GET /holders`, and on their next converge-to-feed
poll (~3-second cycle) the Hub and Authorization Framework drop it from their
registries. After convergence, the holder's next leg fails authority: the Hub
cannot resolve its `baseURL`, and the Authorization Framework will not mint or
verify tokens for an unknown holder. There is no standing token to revoke
separately (§4 tokens are per-leg, per-operation — see the concept mapping in
§3a).

### 2.5 Auditing

Every lifecycle transition — `registered`, `revoked`, `deregistered`, `rotated` (new keys),
`redeclared` (a `PUT /register/{id}` that kept both keys, or a `PUT /register/{id}/capabilities`, §2.4), `payer-ids-attested`
(a `PUT /register/{id}/payer-ids`, §2.4), `provider-ids-attested` (a `PUT /register/{id}/provider-ids`, §2.4),
`provider-ids-fenced` (a fence: a `PUT /register/{id}/provider-ids` that changes nothing, or a `POST /register/{id}/provider-ids/fence`, §2.4),
`provider-ids-withheld` (a rolled-back removal restored a provider without its identifiers, §2.4),
`test-participant-marked` and `test-participant-unmarked` (a `PUT /register/{id}/test-participant`, §2.4),
`request-frames-cleared` (a Trust operator's `DELETE /admin/holders/{id}/declared-request-frames`, §2.4),
`token-claims-cleared` (from the network's deploy, a Trust operator's `DELETE /admin/holders/{id}/declared-token-claims`, or the registrar's own clear when it refuses an older declaration that states other claims, with `scope` `older-declaration-with-other-claims`, §2.4),
`renewed` (a holder's own `PUT /register/{id}/lease`, §2.4) — is signed
by the registrar with its own signing key (public key = the manifest `registrarPub`,
which the Audit Plane trusts as a signer; distinct from `auditSignPub`, the key the
Hub signs routing records with) and appended to the canonical audit chain. A transition
that cannot be recorded does **not** stand: a failed audit append rolls the change
back and returns 502 (fail-closed). Lifecycle audit records carry no patient
subject — they are fabric events.

#### 2.5.1 Signed checkpoints (tail-truncation detection)

The hash-chain + per-record signature prove no record was reordered or
content-tampered, but say nothing about *how many* records there should be — a
store or relay could drop the tail (or roll back to an older state) and the chain
that remains still verifies. The signed **checkpoint** closes that gap by pinning
the head.

- **`audit-checkpoint` trust key.** A dedicated head-attestation key, public half
  published in the manifest as `auditCheckpointPub` (distinct from the record
  signer's `auditSignPub`). It is held **only** by the Audit Plane. It attests the
  chain *head*, not record content — the audit task still cannot forge a record
  (records are signed by the Hub, the Authorization Framework, the Registrar and the
  other authorized signers); it gains only the power to attest "the chain is this
  long, ending here."
- **`Checkpoint` artifact** `(seq, headHash, timestamp, generation, sealRoot, signatures[])` — a
  signed high-water mark over the chain head, tagged with the store's **chain-generation
  id** (an opaque generation id — a UUID on the Postgres path — minted once per chain
  lifetime in `audit_chain_meta`, rotated only by a
  reset; `omitempty` so legacy checkpoints with no generation still verify byte-identically)
  and, when the chain is sealed, the `sealRoot` of the latest durable seal (also
  `omitempty`, and part of the signed content).
  Its `signatures` slot is the **same additive
  FROST/external-witness seam as `Record.signatures`**: `Signatures[0]` is today's
  mandatory single `audit-checkpoint` signature, and the slot is **excluded from the
  signed content**, so cosigners may append entries later without changing what
  `Signatures[0]` attests.
- **`/verify` head assertion (reset-aware).** Beyond the
  chain-integrity and per-record signature checks, `/verify` asserts the chain head
  matches the latest persisted signed checkpoint **within the same chain generation**
  (detecting tail-truncation / rollback, including infrastructure-level backup-restore)
  and reports `generation`, `anchoredSeq` and `lag` (`headSeq − anchoredSeq`, `0`
  when fully anchored) on **both** the green and red response, plus `headSeq` once
  the chain head could be read. `/verify` goes **red** (`ok:false`, HTTP 500) when a
  **same-generation** head fails to match the checkpoint, the checkpoint's signature
  fails to verify, **or the anchor is unreachable** — the strongest check is never
  skipped — and also when the store cannot report its chain generation, when the
  audit buffer's dead-letter depth cannot be read or any record is dead-lettered,
  when the latest full walk of this generation found a fault, or when no green full
  walk of this generation exists yet or the last one is older than the staleness
  bound (`verifyMode` `"pending"`, or `"served"` with `walkStalenessS` and
  `stalenessBoundS`). A
  **validly-signed** checkpoint whose generation differs from the store's own
  re-anchors synchronously instead of going red — this is what lets a legitimate chain
  reset (e.g. a demo/smoke reset) re-anchor without manual S3 surgery; a signature
  failure is always red, never treated as a reset.
- **Anchor.** The durable home for the checkpoint. In cloud it is a **versioned S3
  object** (`AUDIT_CHECKPOINT_S3_BUCKET` / `AUDIT_CHECKPOINT_S3_KEY` env; key defaults
  to `audit/checkpoint.json`); local/dev uses an **in-memory anchor** (restart-gap
  coverage is cloud-only, since stale restores are a cloud phenomenon). The S3
  **version history is the audit-of-the-audit / external-witness seam**, and also
  the forensic trail for chain-generation transitions: each
  generation's final anchor deliberately lingers (never deleted) so an
  out-of-band-DDL-as-reset can be correlated after the fact.
- **Stated residual.** Records newer than the last persisted checkpoint are
  truncatable-undetected within the flush/lag window — inherent to checkpointing; the
  window is the tuning knob (and is reported as `lag`). **Threat boundary:**
  this detects truncation by the **store or relay**. Truncation by a **fully
  compromised Audit Plane** (which holds the `audit-checkpoint` key and so could
  re-sign a shorter chain) is not addressed by this checkpoint mechanism — it is the seam a future control
plugs into (FROST multi-party / external witness over the same `signatures[]` slot).
  A DDL-capable truncation that masquerades as a legitimate reset by minting a fresh
  chain generation — an **unauthenticated generation declaration** — is mitigated by the versioned per-generation anchors above plus a live
  `/verify` probe (steady-state and post-reset) run in the deploy pipeline.

#### 2.5.2 Record versions

The network's own writers (the Hub, the Authorization Framework, the Registrar and
Accounts) write each audit record at version 1 or version 2. A network moves its writers
to version 2 only once its Audit Plane admits version 2 records, so its chain can hold
records of both versions. What a holder reading its own audit records (§5.1) sees change
in a version 2 record:

- **`version`** is `2` (absent at version 1).
- **`transactionType`** names an exchange leg by its workstream-prefixed name,
  `pa.pas-claim` for `pas-claim`, `fqs.federated-query` for `federated-query` and so on
  (the §4.3 legs); a version 1 record names it flat. A decision (`authz-decision:<op>`),
  lifecycle or grant record's type is the same at both versions.
- **`correlationId`** is on every exchange and decision record: the `correlationId` the
  leg's token was minted for (the leg's id), the Hub's `denied` record of a payload that
  does not match its token included. It is kept as sent when it is at most 64 letters,
  digits, `.`, `_` and `-`, or already `sha256:` and 64 lowercase hex digits; otherwise it
  is `sha256:` and the hex SHA-256 digest of it. It is absent at version 1, and on
  lifecycle and grant records.
- **`involvement`** is `request-named`, `responder-held` or `responder-derived`; version 1
  says `payer-held` and `payer-derived` for the last two. From shn-sdk v1.11.0 the SDK also
  names `requester-held` and `requester-derived`, version 2 only: a requester's own binding
  of the patient an answer discloses, on a leg whose request names no patient.

Every other member, and how each record is signed and chained, is the same at both
versions.

**Version 3.** From shn-sdk v1.16.0, and from the network's Audit Plane deploy that
accepts it, an audit record may be version 3: version 2 plus one signed member,
`involved`, which says whether the gateway that sent the list of the other patients a
leg involves stated that list complete. The Hub is its only writer. It writes version 3 where the network has turned it
on, the preview network first; elsewhere every record stays version 1 or 2, byte for byte.
In a version 3 record:

- **`version`** is `3`. A record is version 3 exactly when it carries `involved`. The
  Audit Plane refuses a version 3 record without it, and a version 1 or 2 record with
  it, `400` `invalid record structure`, before it checks the signature; it refuses any
  other `version` the same way.
- **`involved`** follows `gateway`, the last signed member. It is on the Hub's record of a
  leg that takes the involved list (§5.1), under the leg token's own patient, and on no
  other record: a record that carries `involved` and whose `involvement` is set (another
  patient's) or whose `subjectPCI` is empty (no patient's) is refused `400` `invalid
  record structure`. Its members, in this order:
  - `completeness`: `complete`, `incomplete` or `unknown`, always present;
  - `omitted`: a list of `{"reason", "count"}`, sorted by `reason`, each reason once and
    each `count` at least 1. It is `[]` unless `completeness` is `incomplete`, and not
    empty when it is. An absent or null `omitted` is accepted and read as `[]`: the Audit
    Plane checks it, chains it and verifies its signature as an empty list, as with the
    `module` and `gateway` lists. A reason is either why the sending gateway left
    patients out of its list (`authorization-failed`, `authorization-refused`, `budget`,
    `involvement-not-carried`, `overflow`, `request-unreadable`,
    `system-of-record-unavailable`, `unknown-member`), or one of the Hub's own two, which
    a gateway never sends:
    - `unverified` counts entries of the list, not patients: each entry that fails the
      Hub's checks of §5.1, other than one that verifies but names a patient already
      covered (the leg's own, or an earlier entry's), which leaves no one out; and every
      entry of a list of more than 16, which the Hub rejects unread, so some may repeat a
      patient. Such an entry arises only on an answer's list: a request with one is
      refused (§5.1). From the network's deploy, it also counts the entries a sending
      gateway's summary that verifies lists beyond those that arrived (the "Involved
      summary" rules of §5.1), on a request or an answer. A list the Hub cannot read at all (one that does not decode as a
      list, or is over the envelope metadata's size bound) makes the list `unknown`, not
      `incomplete`, since nothing says how many it named.
    - `unrecognized` counts patients the sending gateway reported leaving out under a
      reason the Hub does not know. The record keeps the count but not which reason it was, and
      the list reads `incomplete`; the Hub's own counter is how the network sees that
      drift.

  The Audit Plane refuses an `involved` outside these sets `400` `invalid involved`.
- **Only the Hub writes it.** At version 3 the only record class is the Hub's exchange
  record: a version 3 record of any other type is refused `400` `unknown record class`,
  and one another key signed `403` `signer not bound to record class`.

From shn-sdk v1.16.0, `shnsdk.AuditRecord` carries `Involved` and `SignableContent` signs
it; `ValidInvolved` checks it against the sets above, `AuditInvolvedOmitReasons`
lists the reasons, and `AuditInvolvedUnverified` and `AuditInvolvedUnrecognized` name
the Hub's own two. A verifier calls `AuditRecordVersionSupported` first, so that a
record of a version it does not read is reported as unsupported. An SDK before v1.16.0
drops `involved` when it decodes a version 3 record, so the record does not verify;
verifying version 3 records needs shn-sdk v1.16.0 or later.

---

## 3. Holder assertion

Before calling either the Authorization Framework or the Hub, a holder must prove
its identity by presenting a signed **holder assertion**. This is transport
authentication — distinct from per-operation authority (§4).

### 3.1 Assertion fields

```go
type Assertion struct {
    HolderID string    `json:"holderId"`
    Audience string    `json:"audience"`
    IssuedAt time.Time `json:"issuedAt"`
    Expiry   time.Time `json:"expiry"`
    JTI      string    `json:"jti"`
    BodyHash string    `json:"bh,omitempty"`
    Method   string    `json:"htm,omitempty"`
    Path     string    `json:"htu,omitempty"`
    Sig      []byte    `json:"sig"`
}
```

**Signing payload — the exact bytes `sig` covers.** `sig` is an Ed25519 signature
(64 bytes, std-base64 in the JSON) over the assertion encoded as **compact JSON**
— no whitespace between tokens — built by these rules:

- Members appear in exactly this order: `holderId`, `audience`, `issuedAt`,
  `expiry`, `jti`, `bh`, `htm`, `htu`, `sig`.
- `sig` is **present with the value `null`**: the payload ends `,"sig":null}`. It
  is not omitted and not an empty string.
- `bh` appears only when the assertion is body-bound (below); otherwise the member
  is **absent** — never `"bh":""` or `"bh":null`. The same holds for `htm` and
  `htu`, which appear only when the assertion is route-bound (below).
- `issuedAt` and `expiry` are RFC 3339 timestamps in UTC with the `Z` suffix,
  in the header you send as well as in the signed bytes (a verifier re-encodes the
  header's own timestamps, so a header written with an offset is verified against
  bytes with that offset).
  Fractional seconds appear only when non-zero, without trailing zeros
  (`"2026-06-06T13:55:00Z"`, `"2026-06-06T13:55:00.5Z"`; never
  `"2026-06-06T13:55:00.000Z"` or `"2026-06-06T13:55:00+00:00"`).
- Strings use standard JSON escaping, with `<`, `>` and `&` written as `\u003c`,
  `\u003e` and `\u0026`, and U+2028 and U+2029 as `\u2028` and `\u2029`
  (identifiers without those characters are unaffected).

Verifiers do **not** check the bytes you sent. They decode the
`X-Holder-Assertion` JSON, re-encode it by the rules above, and verify `sig` over
the result. Whitespace, member order and unknown members in the header itself
therefore do not matter, but the bytes you sign must be exactly this canonical
form: any other encoding of the same values is a different message and fails
verification. Section 3.5 has a worked example with the exact signed bytes.

**`jti` — unique per-assertion id (REQUIRED).** Every assertion carries a `jti`: a
unique identifier, stamped before signing so the signature covers it. The network's own assertion-issuing logic generates a random 16-byte `jti` (base64url, unpadded);
a direct-integration participant minting assertions by hand must do the same. An
assertion **without** a `jti` fails verification like any other invalid assertion:
`401 {"error":"unauthorized"}` from `POST /authorize`, `401 {"error":"assertion
verification failed"}` from the Hub's `POST /route`, and the registrar's own
`401`/`403` (§2.3, §2.4). This is the SMART `private_key_jwt` `jti` claim.

**`bh` — body-binding hash (OPTIONAL).** An assertion may additionally carry `bh`:
hex(sha256(request body)), stamped before signing so the signature covers it. A
body-bound verifier recomputes the hash from the body it received and rejects on
mismatch — a captured assertion cannot be replayed against a different body. An
assertion without body binding **omits the field entirely**; an omitted `bh`
contributes nothing to the signing payload, so the field-set above signs
byte-identically whether or not an integration ever uses body binding, and a
verifier that is not body-bound does not inspect it. The registrar, Authorization
Framework and Hub endpoints in this document are not body-bound, apart from the
registrar's `PUT /register/{id}/capabilities` (§2.4); the Global Person Consent service's
`POST /check` is (each refuses a missing or mismatched `bh`). `POST /check` also binds its
caller: a facility's check is verified under the key the registry holds for the holder its
assertion names, and is answered only about that facility's own records (`custodian` is its
own holder id); see the 2026-12-02 changelog entry (§9).

**`htm`, `htu` — route binding (OPTIONAL, registrar audience).** A
`registrar`-audience assertion may name the one route it authorizes: `htm` is the
request's HTTP method as sent (`PUT`; a `HEAD` is not a `GET`) and `htu` its path as
sent, percent-encoding included, with no scheme, host or query
(`/register/acme-provider/lease`; for the id `acme provider/1`,
`/register/acme%20provider%2F1`). Encode every character a path must encode: a path
sent with one left unencoded is compared in its encoded form. Both are stamped
before signing, so the signature covers them; §3.5 has a worked example. The path is the route's own, not a URL,
because a holder reaches the registrar at more than one address, and its
`audience` already names the registrar. The registrar checks them on every route
that takes a holder-self or Trust-admin assertion (§2.3, §2.4):
- an assertion naming both is admitted only on exactly that method and path. One
  captured on its way to one route cannot be spent at another: a renewal is not a
  deregistration, and an admission of one holder is not the revocation of another;
- an assertion naming only one of the two is refused;
- an assertion naming neither is admitted as before, unless the registrar
  requires route binding, which it does not (a setting per kind of assertion, off).

A route-binding refusal is the registrar's `403` on a holder-self route and `401`
on a Trust-admin route, its problem `type` ending `route-binding` and its `error`
`"the assertion's route binding (htm, htu) does not admit this request"`; its
primitive is authentication. The registrar checks the binding after the signature
and before it uses the `jti`, so an assertion refused at another route is still
admitted once at its own. No other verifier reads `htm` or `htu`. A verifier
that does not know them drops them when it decodes the assertion, so their
signature fails: send them only to a registrar that admits them (the changelog
records when each environment does). The SDK and the network's own issuers do
not send them yet.

Verifier-enforced bounds:

| Bound | Value |
|---|---|
| Maximum assertion lifetime (`Expiry − IssuedAt`) | 1 hour |
| Maximum future clock skew on `issuedAt` | 5 minutes |

**Time-source prerequisite:** holders and the Hub/Authorization Framework must
share a disciplined time source (NTP). The skew window absorbs only small drift;
an unsynchronised clock will cause assertion rejection.

### 3.2 Wire encoding

Encode the assertion as JSON, then base64-standard-encode it:

```
X-Holder-Assertion: base64(json(assertion))
```

### 3.3 Audience values

| Target | `audience` value |
|---|---|
| Authorization Framework (`POST /authorize`) | `"authz"` |
| Hub (`POST /route`) | `"hub"` |
| Registrar (`POST /register`, `POST /revoke`, `PUT /register/{id}/payer-ids`) | `"registrar"` (Trust admin key) |
| Registrar (`DELETE /register/{id}`, `GET /register/{id}`, `PUT /register/{id}`, `PUT /register/{id}/lease`) | `"registrar"` (the holder's **own** current `signPub`) |
| A provider gateway's `/scenario` routes, from shn-gateway v0.63.0 | `"scenario:<the gateway's holder id>"` (a `/scenario` caller's own key, §3.4a) |

The verifier rejects an assertion whose `audience` does not match what it expects.

### 3.4 One-time-use

Verifiers that **consume** an assertion to take a privileged action enforce
one-time-use on its `jti`: a `jti` already seen within the assertion window
(`MaxAssertionTTL`, 1 hour) is rejected as a replay. So a captured assertion cannot
be replayed to drive a second action within its lifetime. The consuming verifiers
are:

- the **Authorization Framework** `POST /authorize` (an assertion mints one token,
  not many),
- the **Registrar** `POST /register`, `POST /revoke`, `PUT /register/{id}/payer-ids`,
  `DELETE /register/{id}`, `GET /register/{id}`, `PUT /register/{id}`,
  `PUT /register/{id}/lease` (each gated
  action, the holder's own read included, consumes its assertion once), and
- the **Hub** `POST /route` (a request whose assertion verifies, and whose envelope the
  Hub then reads, names that holder as its sender and carries its authority frame and
  correlation id, consumes it, even if the Hub then refuses the leg; a reused one is
  refused `409 {"error":"replay detected"}`, beside the per-envelope guard, §5.1). The
  Hub verifies the assertion before it reads the request body: a request whose assertion
  does not verify is refused `401`, and the Hub neither buffers nor decodes its body,
  whatever it is; and one refused for its body (unreadable, over the limit, not an
  envelope, missing its frame or correlation id, or sent by another holder) does not
  consume its assertion.

Generate a fresh `jti` per assertion regardless of target.

**Never send an assertion through a redirect.** One-time use does not protect an
assertion that a redirect carries away. A client that follows a redirect re-sends the
header to the host the redirect names, and that host can spend it once, before it
expires, on any route that accepts it. Send every request that carries an assertion
without following redirects, and read a `3xx` as a failure. From shn-sdk v1.18.0,
every SDK call that carries one does so whatever `*http.Client` it is
given:
- `Identity.Authorize`, `Identity.DeclareCapabilities` and `Identity.RenewLease`;
- the originators' Hub sends;
- `PostRaw` and `PostJSON`, which answer a `3xx` as a `*StatusError` with its status
  (a client whose transport itself refuses a redirect answers that transport's error);
- the `shn` CLI's `register`, `rotate`, `renew` and `send-test`.

From shn-gateway v1.10.0, a Smart Gateway's clients for the network's services refuse
every redirect.

### 3.4a `/scenario` caller assertions

From shn-gateway v0.63.0, a provider gateway's `/scenario` routes, its operator surface
that the network never calls, authenticate their caller when the gateway names its callers
(`SCENARIO_CALLERS_FILE`): a request is admitted only with a caller's `X-Holder-Assertion`,
encoded as in §3.2. Its `holderId` is the caller's label, as the callers file names it. Its
`audience` is `"scenario:"` followed by the called gateway's holder id. Its `issuedAt` and
`expiry` are at most one minute apart, and it is issued no more than 30 seconds ahead of the
gateway's clock. Its `jti` is fresh per request, and the gateway admits each once, across
its replicas. Its `bh` is `hex(sha256(METHOD SP request-target LF body))`: the method, one
space, the path and raw query exactly as sent, one line feed, and the body bytes exactly as
sent (empty for none). Its `sig` is by the caller's own Ed25519 key, never a participant's
holder key.

From shn-gateway v0.63.0, the callers file is a JSON array, `[{"label":"<label>",
"public_key":"<base64 Ed25519 public key>"}]`, and a caller's key file is the base64 of its
64-byte Ed25519 private key. From shn-sdk v0.63.0, `shn scenario-key` writes both,
`shn scenario-sign` prints the header for one request, and `shn send-test --scenario-key`
signs its scenarios.

From shn-sdk v0.63.0 and shn-gateway v0.63.0, this wire format is the contract, not either
implementation: shn-gateway's `scenarioauth` package and the `shn` CLI each implement it,
and what the `shn` CLI signs is tested against `scenarioauth`'s own check.

### 3.5 Construction sequence

1. Set `holderId` to your registered `Holder.ID`.
2. Set `audience` to the appropriate value for the target (see §3.3).
3. Set `issuedAt` to current UTC time; `expiry` to `issuedAt + TTL` (≤ 1 hour).
4. Set `jti` to a fresh unique value (e.g. 16 random bytes, base64url-unpadded).
5. Encode the signing payload (§3.1: compact JSON, fixed member order,
   `"sig":null`, `jti` populated), sign those bytes with your Ed25519 private key,
   and set `sig` to the resulting 64-byte signature.
6. Marshal the complete assertion (including `jti` and `sig`) to JSON.
7. Base64-standard-encode and send as `X-Holder-Assertion`.

#### Worked example

The example signs with a published test key — never use it for a real holder. Its
32-byte Ed25519 seed is the SHA-256 digest of the ASCII seed phrase, so any
Ed25519 library can rebuild it; `signPub` is the matching public key (std-base64):

<!-- signing-vector: assertion-key -->
```text
seed phrase: shn participant protocol example holder key
signPub: LeZOjdxnBAZhMsys3p0Us3NSbT4Jfu2SqT8EDXiw5wc=
```

The assertion holder `acme-provider` sends to the Hub (pre-base64; the layout of
the header JSON is free, §3.1):

<!-- signing-vector: assertion -->
```json
{
  "holderId": "acme-provider",
  "audience": "hub",
  "issuedAt": "2026-06-06T13:55:00Z",
  "expiry":   "2026-06-06T14:00:00Z",
  "jti":      "Yk3pQ1f8r2N5vXzA7bQwLg",
  "sig":      "WTu1DPLbvVpp3+7bUKvuVNL3CQwkTb/Ofvd/m+AQJmoeDGnRQtJ59RGuEN3JhQwrRMuQiNVynJDF7O4WjkfUAg=="
}
```

The exact bytes signed — one line, no trailing newline. Ed25519 signing is
deterministic, so signing them with the key above yields exactly the `sig` shown:

<!-- signing-vector: assertion-signed -->
```text
{"holderId":"acme-provider","audience":"hub","issuedAt":"2026-06-06T13:55:00Z","expiry":"2026-06-06T14:00:00Z","jti":"Yk3pQ1f8r2N5vXzA7bQwLg","sig":null}
```

The same assertion made body-bound to the 2-byte request body `{}` carries
`bh` = hex(sha256(`{}`)), placed between `jti` and `sig`. The bytes signed are:

<!-- signing-vector: assertion-bh-signed -->
```text
{"holderId":"acme-provider","audience":"hub","issuedAt":"2026-06-06T13:55:00Z","expiry":"2026-06-06T14:00:00Z","jti":"Yk3pQ1f8r2N5vXzA7bQwLg","bh":"44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","sig":null}
```

The same assertion addressed to the registrar and route-bound to `PUT
/register/acme-provider/lease` carries `audience` `registrar`, `htm` `PUT` and `htu`
`/register/acme-provider/lease`, placed between `jti` and `sig`. The bytes signed are:

<!-- signing-vector: assertion-route-signed -->
```text
{"holderId":"acme-provider","audience":"registrar","issuedAt":"2026-06-06T13:55:00Z","expiry":"2026-06-06T14:00:00Z","jti":"Yk3pQ1f8r2N5vXzA7bQwLg","htm":"PUT","htu":"/register/acme-provider/lease","sig":null}
```

---

## 3a. SHN ↔ OAuth/SMART concept mapping

The network's credentialing contract maps onto familiar OAuth 2.0 / SMART
building blocks. The shapes are recognizable; the trust posture is deliberately
narrower (no standing bearer token).

| SHN network construct | OAuth / SMART analogue |
|---|---|
| Holder registration (`POST /register`, §2.3) | OAuth 2.0 Dynamic Client Registration (RFC 7591) — the registration body is the client-metadata shape |
| Registration proof-of-possession (`pop`, §2.3) | A software-statement-style self-attestation of key control — but a bare Ed25519 PoP over the canonical payload, **not** a UDAP X.509 software statement |
| Holder assertion (§3) | SMART asymmetric ("private_key_jwt") client authentication (RFC 7521 / RFC 7523): a short-lived, key-signed assertion with `aud`, `exp`, and a one-time-use `jti` |
| Per-operation `authz` token (§4) | **NOT** an OAuth bearer access token. It is a **sender-constrained, per-operation** grant — a strict **superset** of SMART system scopes: bound to one operation, one frame, one correlation, one subject PCI, one holder, and one payload (the ciphertext's hash) (no standing blanket capability that can be lifted or replayed across operations) |
| Lifecycle — deregister (`DELETE /register/{id}`, §2.4) | RFC 7592 client-configuration DELETE |
| Lifecycle — key-rotation (`PUT /register/{id}`, §2.4) | RFC 7592 client-configuration UPDATE (re-key) |
| Lifecycle — a holder's read of its own registration (`GET /register/{id}`, §2.4) | RFC 7592 client-configuration READ |
| Lifecycle — revoke (`POST /revoke`, §2.4) | Trust-operated client revocation (no self-serve OAuth token revocation; see §9) |

Because authority is minted per leg and never standing, there is no long-lived
bearer credential to steal, revoke, or introspect — removing the holder's
registration (§2.4) stops all future per-operation authority at the source.

---

## 4. Authority flow

Every network operation requires a scope-bound **authorization token** minted by
the Authorization Framework. Tokens are per-leg: one token authorizes one envelope
in one direction for one correlation.

### 4.1 Request — `POST {authz}/authorize`

**Header:** `X-Holder-Assertion: <assertion for audience "authz">`

**Body (JSON):**

```json
{
  "frame":         "provider-tpo",
  "operation":     "eligibility-inquiry",
  "subjectPCI":    "pci:a1b2c3d4e5f6...",
  "correlationId": "8f3d...",
  "custodian":     "",
  "payloadHash":   "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
}
```

| Field | Required | Notes |
|---|---|---|
| `frame` | Yes | Authority frame; see §4.3 |
| `operation` | Yes | Operation string; see §4.3 |
| `subjectPCI` | Yes; from shn-gateway v1.10.0, the network's deploy, not on a leg whose request names no patient (below) | Must start with `"pci:"` — the network's opaque patient identifier |
| `correlationId` | Yes | Must be non-empty; binds the minted token to one leg |
| `custodian` | For `federated-query-submit` only | The facility holder ID; used to resolve patient consent at the Global Person Consent service |
| `payloadHash` | Yes (every operation rides an envelope) | `sha256hex` (64 lowercase hex) of the envelope **ciphertext**. **Seal the payload FIRST, then authorize** against the ciphertext (seal-then-authorize) so the minted token binds THIS payload |
| `involvement` | Only for an involved patient's token | Asks for a token for **another patient this leg involves**, carried in the envelope's `involved` (§5.1): `request-named` (another patient your request names), or, on a payer's answer, `payer-held` / `payer-derived` (your own binding of the member the request names, when it differs from the leg token's patient, from a member your records hold or one they do not). While the network moves to wire protocol 2.0.0 it also accepts their neutral names, `responder-held` / `responder-derived`, and the token carries the value as you state it. Every other field is the leg's own, with `subjectPCI` that patient. The decision is recorded with the value, so a refused one still appears in that patient's record: a version 1 record says `payer-held` / `payer-derived`, a version 2 record `responder-held` / `responder-derived`, whichever you stated (§2.5.2). The requester-side values the SDK names from v1.11.0, `requester-held` and `requester-derived`, are refused `400` by earlier deploys; from the network's deploy they are minted only for a requester's binding of the patient an answer disclosed, on a leg whose request names no patient (§6.1c): for that leg's response operation, in the response's frame and bound to the answer's payload, with `responseToken` that answer's own token, and the decision is recorded at version 2 only. Absent for the leg's own token |
| `responseToken` | From the network's deploy: with a requester-side `involvement`, and only then | The answer's own token, as the answer envelope's `authzToken` carried it. A requester's gateway sends it from shn-gateway v1.12.0. The Framework mints a requester-side token only when it verifies: unexpired, for the same frame, operation, correlation and payload hash, naming a patient, and no involved token itself; on any other leg, for a role the leg's request side does not admit, or without one that verifies, it answers `403`, and the decision is recorded. Sent with no requester-side `involvement`, it is refused `400` |

**Rejection cases** (in the order they are checked):

- From the network's deploy, an Authorization Framework instance that has not read the
  registrar's feed once since it started → 503 `{"error":"registry not yet loaded"}` with
  `Retry-After: 3`, `X-SHN-Delivered: no` and `Connection: close`, before anything else is read. It is a refusal on authentication: the
  instance cannot yet tell a registered holder from a stranger, so it answers neither way.
  An instance is unready only until that first read, normally its first few seconds after
  it starts, unless the registrar cannot answer: retry after the wait. `GET /pubkey` is
  served throughout. `X-SHN-Delivered: no` is the instance's statement that it read,
  decided and recorded nothing, which is what makes sending the same call again safe: from
  shn-gateway v1.16.0 a gateway sends a call refused this way again, at most twice, each time
  on a new connection (a ready instance may be serving beside the unready one) and with a fresh
  holder assertion, and only a `503` whose `error` is exactly `registry not yet loaded` and that
  carries `X-SHN-Delivered: no`; refused every time, the leg is not sent, as §6.1b says.
- `X-Holder-Assertion` missing or malformed → 401 `{"error":"unauthorized"}`
- `X-Holder-Assertion` names a holder the Authorization Framework has not read
  from the registrar's feed yet → 401 `{"error":"unknown sender"}`. It reads the
  feed every few seconds, so a holder that has just registered may see this on its
  first requests: retry with a fresh assertion for a few seconds. If it persists,
  the holder is not registered. The Hub answers the same case the same way (§6.1b).
- `X-Holder-Assertion` not verifying for audience `"authz"` against the registered
  holder's `signPub`, or its `jti` already used → 401 `{"error":"unauthorized"}`
- Body larger than 8 MiB → 413 `{"error":"request body too large"}`
- Body is not valid JSON → 400 `{"error":"bad request"}`
- `subjectPCI` absent or not prefixed `"pci:"` → 400 `{"error":"invalid subject"}`. From
  shn-gateway v1.10.0, the network's deploy, a leg whose request names no patient (its
  taxonomy row's `subject` is `from-answer`; today `cdex-task-status`) is an exception: its
  request's `subjectPCI` is absent, and one that names a patient gets the same 400; its
  response's names the patient the answer discloses, or is absent for an answer that
  discloses no patient's data. From the network's deploy, a leg that names no patient on
  either side (its taxonomy row's `subject` is `none`; today `cdex-task-subscribe` and
  `cdex-task-signal`, from shn-gateway v1.13.0, and `pas-subscription-subscribe` and
  `pas-subscription-signal`, from shn-gateway v1.16.0) is the other: its request's and its
  response's `subjectPCI` are absent, one that names a patient gets the same 400, and so
  does a request with an `involvement`, since the leg involves no patient. On every other
  leg, a request with an `involvement` always names its patient.
- `correlationId` absent → 400 `{"error":"missing correlationId"}`
- `operation` empty, or not lower-case ASCII letters, digits and hyphens starting with a letter or
  digit, at most 64 characters (`^[a-z0-9][a-z0-9-]{0,63}$`) → 400
  `{"error":"invalid operation"}`. Such an operation names no leg's authority, and its
  decision could not be recorded, so it is refused before any decision and nothing is
  recorded. A well-formed operation the policy does not know is still denied 403 below,
  and recorded
- `involvement` present and not a value of either vocabulary above → 400
  `{"error":"invalid involvement"}`
- From the network's deploy: `responseToken` present without a
  requester-side `involvement` → 400 `{"error":"bad request"}`
- `federated-query-submit` only: the consent service cannot be reached → 502
  `{"error":"consent check failed"}`
- Policy evaluation itself fails → 500 `{"error":"policy evaluation failed"}`
- `payloadHash` absent or not 64 lowercase hex → policy denies → 403
  `{"error":"forbidden"}`
- Policy denies (wrong role or frame for the operation, no consent for
  `federated-query-submit`; from the network's deploy, a
  requester-side token on a leg whose request names its patient, or whose
  `responseToken` does not verify) → 403 `{"error":"forbidden"}`

Every decision (allow, deny, policy error, consent-service error) is recorded in
the audit chain before the response. If that record cannot be written, the
response is 502 `{"error":"decision audit failed","rule":"audit"}`, as
`application/json`, in place of the outcome above (or of the 200), and no token
is minted. `rule` names the network primitive the Framework refused on, `audit`,
in the vocabulary a gateway records refusals in (`refusal.rule`). It is the only
answer that carries `rule`. From shn-gateway v1.1.0, a requester's gateway reads
that field, not the error text, and records the leg as refused on the `audit` rule.

A record the Framework could not confirm may still have been written: an append
to the Audit Plane is known not written only when the Plane refuses it (a `4xx`
other than `408` and `429`). From the network's deploy, when a decision's record
may have been written, the Framework closes it with a decision record whose
outcome is `audit-error`, in the background, never holding that `502` for it:
the same holder, operation, frame, patient, involvement and `correlationId`, no
scope, and its own `recordId`. The close is best effort, within a bound: each such
decision gets a first attempt, and a close whose outcome that attempt leaves unknown is
tried again for up to 60 seconds, with at most 16 decisions' closes retried at once. A
close the Audit Plane refuses, one past that time or that cap, or one still pending when
the Framework stops is left unwritten;
the Framework logs and counts it. So a decision record that may have been written is not
always followed by its `audit-error` record. An `audit-error` record says that a decision was
refused on the audit rule and no token issued for it. It does not name the
decision record it closes, which may never have been written, and another
attempt of the same step can share its `correlationId`, so read it on its own,
never as closing any one decision record. A decision record's outcome is one of
`allowed`, `denied`, `policy-error`, `consent-error` and `audit-error`; read any
other as not allowed.

**What a requester's gateway tells its caller (from shn-gateway v1.9.0).** When no
authority can be obtained for a request leg, the leg is not sent, and the caller is told
the Framework's status and the failure's class, never the Framework's `error` text or
any header of its answer but a `Retry-After` on a `429`:

| The Framework's answer | The caller's answer and its `error`, from shn-gateway v1.9.0 |
|---|---|
| `403` | `403` `authorization denied` (from shn-gateway v0.54.0; unchanged) |
| No answer, `503` or `504`; from shn-gateway v1.10.0, a redirect (any `3xx`), which is never followed | `503` `the authorization service could not be reached, so this leg was not sent to the recipient` (from shn-gateway v0.60.0; unchanged; §6.1b); for a redirect, the leg's `authorizeError` is `redirect-refused` |
| `429` | From shn-gateway v1.9.0, `503` `the authorization service is limiting this gateway, so this leg was not sent`, with the Framework's `Retry-After` when it sent exactly one, as a delay in whole seconds or an HTTP date in its preferred form (IMF-fixdate: GMT, the weekday its date falls on), and none otherwise |
| `502` with `"rule":"audit"` | From shn-gateway v1.9.0, `502` `the authorization service could not record its decision, so this leg was not sent` |
| Any other `4xx` | From shn-gateway v1.9.0, `502` `the authorization service refused this gateway's request (answered N), so this leg was not sent` |
| Any other status | From shn-gateway v1.9.0, `502` `the authorization service failed (answered N), so this leg was not sent` (from shn-gateway v1.10.0, never a `3xx`: above) |
| A `2xx` with no token this leg can use (§4.4) | From shn-gateway v1.9.0, `502` `the authorization service's answer carried no token this leg can use, so this leg was not sent` |
| An answer whose body could not be read | From shn-gateway v1.9.0, `502` `the authorization service's answer could not be read, so this leg was not sent` |

Any other failure to obtain a token is `502` `the authorization service failed, so this leg
was not sent`. Before shn-gateway v1.9.0, every `502` above, and the `429`, read
`authorization failed`. The leg's record is unchanged: refused on `authority` by the
requester's gateway, or on `audit` by the Framework; a `429` is recorded as the Framework
unavailable, as a Framework that cannot be reached is. A FHIR operation route gives the
same answer as an `OperationOutcome`.

### 4.2 Response (200 OK)

```json
{
  "token": {
    "operation":     "eligibility-inquiry",
    "scope":         "eligibility-only",
    "subject":       "pci:a1b2c3d4e5f6...",
    "frame":         "provider-tpo",
    "correlationId": "8f3d...",
    "holder":        "my-provider",
    "payloadHash":   "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
    "expiry":        "2026-06-06T14:00:00Z",
    "signature":     "<base64 Ed25519 signature>"
  }
}
```

The `token` object is the `Token` struct:

```go
type Token struct {
    Operation     string    `json:"operation"`
    Scope         string    `json:"scope"`
    Subject       string    `json:"subject"`
    Frame         string    `json:"frame"`
    CorrelationID string    `json:"correlationId"`
    Holder        string    `json:"holder"`
    ConsentRef    string    `json:"consentRef,omitempty"`
    PayloadHash   string    `json:"payloadHash"` // sha256hex(ciphertext)
    Expiry        time.Time `json:"expiry"`
    Involvement   string    `json:"involvement,omitempty"` // only on a token for another patient the leg involves (§5.1)
    Custodian     string    `json:"custodian,omitempty"`   // only on a consent-gated leg's tokens, with the network's setting on (below)
    Signature     []byte    `json:"signature"`
}
```

`Involvement` is set only on a token minted for another patient a leg involves
(§5.1); such a token travels only to the Hub, never as a leg's own token, and
`VerifyBound` and `VerifyBoundNoPayload` refuse it when a recipient verifies a
leg. The Hub refuses a leg whose own token carries one (§5.1).

`Custodian` names the holder whose records a consent-gated operation discloses
(`federated-query-submit`): the custodian the patient's consent was selected by.
The SDK knows the field from shn-sdk v1.19.0. A participant on an earlier
release drops it whenever it decodes and re-encodes a token, to verify one or to
carry its own in an envelope, so the re-encoded bytes differ and the signature
fails: its verification refuses the token, and the Hub refuses a leg it carried.
From the network's deploy, the Authorization Framework can mint it, behind a
network setting that stays off until participants run a release that knows it,
and this changelog will say so one release ahead. Even then it mints it only
for a pair that can verify it: on a consent-gated operation's token, and on each
of its involved-patient tokens, when both the requesting holder and the
custodian declare the `custodian` token claim (§2.4 `tokenClaims`), each in a
declaration younger than 24 hours, as the network last read `GET /holders` (§2.4). Every other
token carries none and is minted as before. A federated query whose token names
a custodian goes only to that custodian (§6.1). From shn-gateway v1.18.0, a
facility's Smart Gateway holds it to the same rule: it refuses `403` a federated
query whose token names another custodian, an OperationOutcome naming `authz
token's custodian is not the recipient`, on per-leg authority at every conformance
level, before it reads a record or asks the consent service. A token naming the
facility, or naming no custodian, is answered as before. From the network's deploy, the
Hub can also refuse a consent-gated leg whose token, or an involved patient's token,
names no custodian, behind a second network setting that is off in every environment
(§6.1); this changelog will say so one release ahead of any environment turning it on.

`Holder` is stamped by the Authorization Framework from the verified assertion —
never a client-supplied field. The Hub asserts `token.Holder == envelope.Sender`
so a holder cannot route an envelope using another holder's token.

`Scope` is the minimum-necessary scope the policy binds to the operation:
`eligibility-only`, `crd-context`, `questionnaire-only`, `pas-bundle`,
`pas-update-bundle`, `pas-inquire-bundle`, `named-docs-only` or
`patient-authorship-only` (§4.3).

**Signing payload — the exact bytes `signature` covers.** The same rule as the
holder assertion (§3.1): the token encoded as compact JSON, members in exactly
this order — `operation`, `scope`, `subject`, `frame`, `correlationId`, `holder`,
`consentRef`, `payloadHash`, `expiry`, `involvement`, `custodian`, `signature` —
with `"signature":null`. `consentRef`, `involvement` and `custodian` appear only
when non-empty; `payloadHash` is always present. `expiry` is RFC 3339 in UTC with `Z` and, as the Authorization Framework
mints it, usually carries fractional seconds, written without trailing zeros.
Verifiers decode the token JSON, re-encode it by these rules, and verify
`signature` with the Authorization Framework key (§4.5) over the result — so
re-encode the token you received; do not verify over its raw bytes.

Worked example, signed with a second published test key (seed = SHA-256 of the
seed phrase, as in §3.5; `verifyPub` is its std-base64 public key):

<!-- signing-vector: token-key -->
```text
seed phrase: shn participant protocol example authz key
verifyPub: RLRUm8CYMl1MLLj7qfZrb2vYkMKsnhP9hPYOEZPdlR8=
```

<!-- signing-vector: token -->
```json
{
  "operation":     "eligibility-inquiry",
  "scope":         "eligibility-only",
  "subject":       "pci:7f3a9c2e5b1d4a6f",
  "frame":         "provider-tpo",
  "correlationId": "8f3d2a6c-1b4e-4f0a-9c7d-5e2b8a1f3c90",
  "holder":        "acme-provider",
  "payloadHash":   "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
  "expiry":        "2026-06-06T14:55:00.12345Z",
  "signature":     "Nj96YkqG4XuwnYalPUJBx2Phi0GfESbQy3kmpz5WtScVfx3lr7JccfSDzyk26aPDWm+OzU5i/td6SY2zPmVgCg=="
}
```

The exact bytes signed (one line, no trailing newline; `consentRef` and
`involvement` are empty, so absent):

<!-- signing-vector: token-signed -->
```text
{"operation":"eligibility-inquiry","scope":"eligibility-only","subject":"pci:7f3a9c2e5b1d4a6f","frame":"provider-tpo","correlationId":"8f3d2a6c-1b4e-4f0a-9c7d-5e2b8a1f3c90","holder":"acme-provider","payloadHash":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08","expiry":"2026-06-06T14:55:00.12345Z","signature":null}
```

### 4.3 Frame and operation reference

The Hub validates that the token's `operation` matches the expected value for the
envelope's `transactionType`. Invalid combinations are rejected before any audit
record is written. The values below come from the network's leg taxonomy, its
list of transaction types and the authority each side needs: the Hub and the
authorization policy enforce it, the discovery descriptor's operations derive
from it, and a new transaction type is added there. Each transaction type belongs to
one workstream: `federated-query` to Federated Query Services (`fqs`), the others to
Prior Authorization (`pa`). Every leg is a provider's request but five: from shn-gateway
v1.5.0, `cdex-attachment-request` is the payer's, a CDex 2.1.0 Task Attachment Request for the
provider's own Task endpoint, routed only to a provider whose registry entry lists the leg
(§2.3 `legs`); from shn-gateway v1.12.0, `cdex-task-status` is the payer's FHIR read or
vread of a Task it created that way, routed the same way. Its request names no patient: the
answer's does (§4.1, §6.1c). And from shn-gateway v1.13.0, `cdex-task-subscribe` is the
payer's topic Subscription to the changes of its Tasks at the provider, on the HRex Task topic,
routed the same way: its create, read, vread, update, delete, search and instance `$status` at
the provider's own Subscription endpoint (§6.3). Neither its request nor its answer names a
patient (§4.1, §6.1). And from shn-gateway v1.16.0, `pas-subscription-signal` and
`pas-subscription-notify` are the payer's: to a provider's Subscription to the PAS topic, its
notifications without content (a handshake, a heartbeat or an `id-only` event) and those that
carry a decision (§6.3).

Each transaction type has a second name: its workstream's prefix, a dot, and the name
the table lists (`pa.pas-claim`, `fqs.federated-query`). Wire protocol 2.0.0 names a leg
that way. The network's Hub already reads either name as the same leg: it forwards a request
under the name the table lists, and returns the answer under the name the requester used.
This does not wait for the descriptor, whose `wireProtocolVersionsAccepted` lists `2.0.0`
only once the network accepts the rest of wire protocol 2.0.0. From shn-gateway v1.0.0, a Smart
Gateway sends every leg under its prefixed name, reads a request under either name, and
answers under the prefixed name. A gateway before v1.0.0 sends and answers the names the table
lists. From shn-sdk v1.0.0, the SDK's originators (`RunEligibility`, `RunPriorAuth`,
`ResumePriorAuth`, `Inquire`) send every leg under its prefixed name, and its `Responder`
answers under the name the request used. The token's `operation` is the same whichever
name the envelope uses.

Under the Smart Gateway's stability promise (shn-gateway `STABILITY.md`), the `coverage-eligibility`, `patient-dtr` and `federated-query` legs are evolving at shn-gateway v1.0, the `cdex-attachment-submit` leg is evolving from shn-gateway v1.1.0, the release that adds it, the `cdex-attachment-request` leg is evolving from shn-gateway v1.5.0, the release that adds it, and the `cdex-task-status` leg is evolving from shn-gateway v1.12.0, the release that adds it, the `cdex-task-subscribe` and `cdex-task-signal` legs are evolving from shn-gateway v1.13.0, the release that adds them, the `pas-subscription-subscribe`, `pas-subscription-signal` and `pas-subscription-notify` legs are evolving from shn-gateway v1.16.0, the release that adds them, and the `dtr-valueset-expand` and `dtr-questionnaire-error-log` legs are evolving from shn-gateway v1.19.0, the release that adds them, while this protocol's own versioning still governs their names.

| `transactionType` (envelope) | Request `operation` | Response `operation` |
|---|---|---|
| `coverage-eligibility` | `eligibility-inquiry` | `eligibility-response` |
| `crd-order-select` | `crd-order-select` | `crd-cards` |
| `crd-order-dispatch` | `crd-order-dispatch` | `crd-dispatch-cards` |
| `dtr-questionnaire-fetch` | `dtr-questionnaire-fetch` | `dtr-questionnaire` |
| `pas-claim` | `pas-submit` | `pas-response` |
| `pas-claim-update` | `pas-update-submit` | `pas-update-response` |
| `pas-claim-inquire` | `pas-inquire` | `pas-inquire-response` |
| `federated-query` | `federated-query-submit` | `federated-query-response` |
| `patient-dtr` | `patient-dtr-request` | `patient-dtr-response` |
| `cdex-attachment-submit` (from shn-gateway v1.1.0) | `cdex-attachment-submit` | `cdex-attachment-submit-response` |
| `cdex-attachment-request` (from shn-gateway v1.5.0) | `cdex-attachment-request` | `cdex-attachment-request-response` |
| `cdex-task-status` (from shn-gateway v1.12.0) | `cdex-task-read` | `cdex-task-read-response` |
| `cdex-task-subscribe` (from shn-gateway v1.13.0) | `cdex-task-subscribe` | `cdex-task-subscribe-response` |
| `cdex-task-signal` (from shn-gateway v1.13.0) | `cdex-task-signal` | `cdex-task-signal-response` |
| `pas-subscription-subscribe` (from shn-gateway v1.16.0) | `pas-subscribe` | `pas-subscribe-response` |
| `pas-subscription-signal` (from shn-gateway v1.16.0) | `pas-signal` | `pas-signal-response` |
| `pas-subscription-notify` (from shn-gateway v1.16.0) | `pas-notify` | `pas-notify-response` |
| `dtr-valueset-expand` (from shn-gateway v1.19.0) | `dtr-valueset-expand` | `dtr-valueset-expansion` |
| `dtr-questionnaire-error-log` (from shn-gateway v1.19.0) | `dtr-questionnaire-error-log` | `dtr-questionnaire-error-logged` |

From shn-gateway v1.10.0, and from shn-sdk v1.11.0 for the SDK's `Responder`, the body a Smart
Gateway writes when it refuses a leg itself, with no answer from its participant's system to carry
(the framed non-2xx answer the requester's gateway relays to its client as it arrives), takes the
leg's answer envelope, which the network's leg taxonomy names for each transaction type. It is an
`OperationOutcome` (`application/fhir+json`) on `coverage-eligibility`, `dtr-questionnaire-fetch`,
`pas-claim`, `pas-claim-update`, `pas-claim-inquire`, `federated-query`, `cdex-attachment-submit`,
`cdex-attachment-request`, `cdex-task-status`, `cdex-task-subscribe`, `cdex-task-signal`,
`pas-subscription-subscribe`, `pas-subscription-signal`, `pas-subscription-notify`, `dtr-valueset-expand` and
`dtr-questionnaire-error-log`, whose clients reach them through a FHIR operation or interaction; and
`{"error": …}` (`application/json`) on `crd-order-select`, `crd-order-dispatch` and `patient-dtr`.
Earlier releases write `{"error": …}` on every leg, so while a counterpart runs one, a client of a
FHIR operation can receive either body: read an `OperationOutcome` first. A participant's own
answer, a refusal or error from its system, is carried as it was sent on every leg.

Standard authority frames:

| Exchange | Request frame | Response frame |
|---|---|---|
| Provider → payer (eligibility, CRD, DTR, PAS submit, update and inquire; from shn-gateway v1.1.0, CDex `$submit-attachment`) | `provider-tpo` | `payer-coverage` |
| Provider → facility (federated query) | `provider-tpo` | `facility-disclosure` |
| Provider → PHG (patient-authored DTR, `patient-dtr`) | `provider-tpo` | `patient-authorship` |
| Payer → provider (from shn-gateway v1.5.0, a CDex attachment-request Task; from shn-gateway v1.12.0, the payer's read of that Task; from shn-gateway v1.13.0, the payer's Subscription to its Tasks' changes) | `payer-payment` | `provider-disclosure` |
| Provider → payer (from shn-gateway v1.13.0, a notification of a change to the payer's CDex Tasks) | `provider-disclosure` | `payer-payment` |
| Payer → provider (from shn-gateway v1.16.0, the notifications of the provider's Subscription to the PAS topic) | `payer-coverage` | `provider-tpo` |

The policy also checks the caller's registered role: a `provider-tpo` request comes
from a `provider`, a `payer-coverage` response from a `payer`, a
`facility-disclosure` response from a `facility`, and a `patient-authorship`
response from the `phg`; from shn-gateway v1.5.0, a `payer-payment` request comes from a
`payer`, and a `provider-disclosure` response from a `provider`; from shn-gateway v1.13.0, a
`provider-disclosure` request comes from a `provider`, and a `payer-payment` response from a
`payer`; from shn-gateway v1.16.0, a `payer-coverage` request comes from a `payer`, and a
`provider-tpo` response from a `provider`. Every operation rides an envelope.

### 4.4 Per-leg token verification — `VerifyBound`

Every receiver (and the Hub on behalf of all parties) verifies a token using
`VerifyBound`:

```go
func VerifyBound(
    t Token,
    pub ed25519.PublicKey,  // Authorization Framework verifying key (GET {authzPublicKeyURL}, §4.5)
    now time.Time,
    wantFrame         string,
    wantOp            string,
    wantCorrelationID string,
    wantHolder        string,
    wantSubject       string,
    wantPayloadHash   string,  // sha256hex(the ciphertext you received) — STRICT
) error
```

Pass an empty string to skip a particular binding check — **except
`wantPayloadHash`, which is STRICT**: every envelope leg binds a payload, so the
receiver recomputes `sha256hex` over the ciphertext it received and asserts it
equals `token.payloadHash`; an empty want or an empty token hash is REJECTED. This
makes the network payload-blind AND payload-AUTHENTICATED: a payload
swapped in flight is cryptographically detected at the authorization check. On the
**response leg**, also pass the **request** token's `subject` as `wantSubject`. A
validly-signed token cannot be lifted into a different envelope, operation,
correlation, patient, **or payload**. Both verifiers also refuse a token carrying
`involvement`: it is minted for another patient a leg involves and is never a
leg's own token (§4.2).

A sender can verify its own request token the same way before it seals it in.
From shn-gateway v1.1.0, a Smart Gateway does: a token that does not verify for
the leg it is sending, signed by the Framework's key (§4.5) and bound to exactly
that leg, is an authorization failure at the sender. So is a 2xx `/authorize`
answer that carries no token, a `null` one, or one with no signature. The leg is
not sent, and the caller gets the gateway's `502`; from shn-gateway v1.9.0 its
`error` reads `the authorization service's answer carried no token this leg can
use, so this leg was not sent` (before, `authorization failed`).

A responder can verify its own answer token the same way. From shn-gateway
v1.1.0, a Smart Gateway does: an answer token that does not verify for the
answer it is sending, signed by the Framework's key and bound to exactly that
answer, is a refusal on per-leg authority at the responder. Once its
participant's system has answered, a responder's gateway that cannot authorize
the answer, for that or any other reason (no usable token, a denial, the
Framework unavailable or unable to record its decision), never sends it, and,
unless the requester has left, says its system answered: a raw
`502 {"error", "rule"}` marked
`X-SHN-Delivered: yes`, rule `authority` (`audit` for the Framework's audit
refusal). The Hub relays the rule, delivered yes, and the requester's gateway
records the responder gateway's refusal on it (§6.1).

`VerifyBoundNoPayload` is for a bearer read that carries no sealed payload: it
asserts the token carries NO `payloadHash`, so an envelope-bound token can never be
replayed onto a bearer-read path. The network authorizes no such read today, so
every leg is verified with `VerifyBound`, or from shn-sdk v1.16.0 with
`VerifyBoundWant`.

From shn-sdk v1.16.0, `VerifyBoundWant` and `VerifyBoundNoPayloadWant` take the expected subject as a
`SubjectWant` in place of `wantSubject`, and check in the same order; they also
require every other binding (below). An empty `wantSubject` skips the subject binding, so it reads the
same whether the leg names no patient, the verifier does not hold the patient, or
the value came out empty by accident. A `SubjectWant` states which one applies:

- `SubjectIs(pci)`: the patient the verifier holds; on a response leg, the
  request token's `subject`. An empty or blank `pci` is refused.
- `SubjectNamed()`: some patient (`pci:` and a value), for a receiver that does
  not hold the patient and answers for the one the token names.
- `SubjectNone()`: no patient, on a leg whose row names none.
- `SubjectFromAnswer()`: the patient the answer discloses, or none.
- `SubjectChecked()`: the caller checks the subject itself by a rule of its own.

A `SubjectWant` that states nothing (the zero value) is refused as
`ErrSubjectUnstated` before the token is read; a subject that does not fit is
`ErrSubjectMismatch`. Which applies follows from the `subject` of each leg's row
(§4.1) and from what the verifier holds. From shn-sdk v1.16.0, `VerifyBound` and
`VerifyBoundNoPayload` are deprecated; they are unchanged.

`VerifyBoundWant` and `VerifyBoundNoPayloadWant` also require every other binding.
An empty or blank expected frame, operation, correlation, holder or (for
`VerifyBoundWant`) payload hash is refused as `ErrBindingUnstated`, before the token
is read, and is never read as "do not check": a verifier states each value it
expects. A binding refused on it is the verifier's own fault, never a fact about the
token. `shnsdk.Responder` therefore refuses `403` `authz verification failed` a
request whose envelope states no `sender`.

### 4.5 Authorization Framework public key endpoint

```
GET {authz}/pubkey
```

Returns `{"pubkey": "<base64 Ed25519 public key>"}`. The discovery descriptor names
this URL as `authzPublicKeyURL` (§1a). A direct-integration participant fetches the
key here (at startup, and again to refresh it); it is the same value as `authzPub`
in the operator's `manifest.json` (§2.2), which the network's own services load.

---

## 5. Envelope

Each network hop is one **envelope**: cleartext routing
metadata plus an opaque, encrypted payload.

### 5.1 Metadata fields

```go
type Metadata struct {
    Sender          string `json:"sender"`
    Recipient       string `json:"recipient"`
    TransactionType string `json:"transactionType"`
    AuthorityFrame  string `json:"authorityFrame"`
    ConsentRef      string `json:"consentRef,omitempty"`
    AuthzToken      string `json:"authzToken"`
    Timestamp       string `json:"timestamp"`
    CorrelationID   string `json:"correlationId"`
    Involved        string `json:"involved,omitempty"`
    InvolvedSummary string `json:"involvedSummary,omitempty"`
}
```

| Field | Notes |
|---|---|
| `sender` | Your holder ID |
| `recipient` | The counterpart holder ID |
| `transactionType` | See §4.3 |
| `authorityFrame` | Must be non-empty; must match the token's `frame`. On an answer, it must also be the leg's response frame (its row's `response.frame`, §4.1): from the network's deploy, an answer stating none or another is refused `502` (`response leg authorization failed`, marked `X-SHN-Delivered: yes`), the answer is not delivered, and no `answered` record is written. Before, an answer stating none was delivered and recorded with no frame. Its token is bound to that frame, and its `holder` to the recipient the leg was routed to |
| `consentRef` | On a request, copied from the minted token's `consentRef`, which only a consent-gated operation (`federated-query-submit`) carries. It must equal the token's (both empty when the token carries none): the Hub refuses any other value with 403 before recording or forwarding anything. A response envelope's value is neither checked nor recorded: both legs' audit records carry the request token's reference |
| `authzToken` | JSON-marshalled `authz.Token` as a **string** (not a nested object) |
| `timestamp` | RFC 3339 UTC — must be within ±5 minutes of the Hub clock |
| `correlationId` | Must be non-empty; must match the token's `correlationId` |
| `involved` | Optional. The other patients this leg involves, as a JSON-marshalled list (a **string**, like `authzToken`) of `{"token": <JSON-marshalled token>, "involvement": <value>}`, one per patient, each token minted for this leg with that patient as subject and carrying, signed, the `involvement` it was requested with (§4.1); the entry's `involvement` must match it. The Hub records the exchange under each of these patients as well as the leg token's. Omit it when the leg involves no other patient. Recipients ignore it |
| `involvedSummary` | Optional. From shn-sdk v1.17.0 (`InvolvedSummary`, `SignInvolvedSummary`), and only to a network whose discovery descriptor lists `involved-summary` in `hubAccepts` (§1a): your own signed statement about this side's `involved` list, as a JSON-marshalled **string** of `{"side": "request" or "answer", "leg": <lowercase hex SHA-256 of this side's own token's signature>, "listed": <the list's entry count>, "omitted": [{"reason": <reason>, "count": <n>}, …], "sig": <Ed25519 signature>}`, signed with your holder signing key. `sig` is an Ed25519 signature (64 bytes, std-base64 in the JSON) over the bytes `shn-involved-summary/v1` and a newline (`\n`), followed by the summary as **compact JSON**: members in exactly the order `side`, `leg`, `listed`, `omitted`, `sig`; `omitted` present, `[]` when empty, each entry `{"reason","count"}` in that order; `sig` present with the value `null`; strings escaped as in §3.1. `omitted` gives a count per reason you left patients out of the list for, from the SDK's `InvolvedSummaryOmitReasons`, sorted, each reason once; send it empty when you left no one out. Never send `unverified` or `unrecognized`: only the Hub writes those. The Hub records from it whether you stated your list complete. That is your own statement, recorded as yours; the network does not judge whether your list named every patient the message involves. Recipients never see it: the Hub does not forward it. From the network's deploy the Hub reads it as the "Involved summary" rules below say, and never refuses an envelope for it. From shn-gateway v1.17.0 a Smart Gateway sends it, only to a network that lists both `involved` and `involved-summary`, on each side of a leg that takes the `involved` list: on a request it sends and on an answer it builds, beside that side's list, signed with its holder signing key and bound to that side's own `authzToken`. Its `listed` is the number of entries in the list it sends, and its `omitted` counts the patients that side's gateway left out, by reason, that side's alone. A side with no list states `listed` 0, with `omitted` empty when the gateway left no one out, and the reasons when it did (a request whose patients it could not read at all is `request-unreadable`). An answer's list names the answering gateway's own binding of the member, so it sends the answer's summary only once that binding has run. When a binding failed, the summary states it under its reason (`system-of-record-unavailable` for a system-of-record read that did not answer, `request-unreadable` for a request whose patients could not be read, `unknown-member` for a member the gateway could not identify, one its system of record holds with no identifier included), and that reason's count is exactly the number of members the request named whose binding could not be read: observed from the request, one for each binding attempted, naming no one, and never an estimate of what the system of record holds. Such a count is in the summary only, not in the gateway's exchange record (its `InvolvedOmitted` count). It sends no summary when the leg was refused before its binding ran, when the member the request names names no one, when the binding ran but the leg was refused before its result entered the list, or when a request naming several members (a coverage-eligibility batch) was refused at the binding of a member other than its last, so that the members after it were never bound: the answer's list may be missing their patients, whatever that member's own binding said. A batch refused at its last member's binding states that member's failed binding under its reason beside the earlier members' bindings, or, for a member not held where the participant requires known members, the list as complete. An empty `omitted` is that gateway's own statement that its list is complete. A summary the gateway cannot make, or one that would take the envelope over its size limit, is not sent, and the leg is carried as before. To any other network it sends none, and its envelope is unchanged |

**No member identifier appears in Metadata** — no member ID, name or birth date;
those travel only inside the sealed ciphertext. The patient appears in cleartext
only as the token's `subject`, the network's opaque patient identifier (`pci:…`),
inside `authzToken`: the Hub reads it to verify the token and to record the leg
under that patient. An involved patient likewise appears only as the subject of its
own token in `involved`.

**When to send `involved`.** Only to a network whose discovery descriptor lists
`involved` in `hubAccepts` (§1a); otherwise send none. A requester names each
other patient its request names (`request-named`). A payer, on its answer, names its own binding of the
member the request names when it differs from the leg token's patient
(`payer-held`, or `payer-derived` for a member its records do not hold; while the
network moves to wire protocol 2.0.0 it also accepts the neutral `responder-held` and
`responder-derived`; a version 1 record names either form as `payer-held` and
`payer-derived`, a version 2 record as `responder-held` and `responder-derived`, §2.5.2). This is
recording only: an involved patient whose token `/authorize` refuses or fails to
mint, whose minted token does not carry the `involvement` requested, or (from
shn-gateway v1.1.0) whose token does not verify for the leg and patient, is left
out of `involved` (a refused decision is itself recorded), and the leg is sent as
usual. The exchange then has no record under that patient; the gateway's access
line counts it, by reason, as `involvedOmitted`.

The Smart Gateway does this from shn-gateway v0.55.0, on the prior-authorization
legs, and from v0.62.0 a payer's gateway also names its own binding on an eligibility answer. Whenever the network's Hub advertises `involved`, at every conformance
level, it reads its own system of record to identify each other member a request
carries (each Patient in it and each Patient reference, read as it reads the
request's own patient; from shn-gateway v1.6.0, none it cannot identify
under an identifier derived from an id alone, on every leg but coverage eligibility
only one it holds, on CRD, DTR and the PAS inquiry only one nothing the request
carries ties to the request's own patient, and a Coverage's `subscriber` or
`policyHolder` names no one; from shn-gateway v1.16.0, the
member names and resource types those readers read within a FHIR resource are read
in any case, as a lenient FHIR reader reads them, so a Patient under `"Contained"`,
a `"resourceType":"patient"` or a `{"Reference":…}` is named, and a `"Subscriber"`
slot is the Coverage's party slot; a decimal past a double's range is read), so the
exchange is recorded under each of them. This is for the audit record only: it
never refuses a request or records a finding, and the conformance checks decide
as they do without it. A request whose patients it cannot read at all (on
coverage eligibility and the PAS decision notification, an empty one too), and on
coverage eligibility each request in it whose own patient it cannot read, is sent
with no list for those patients; from shn-gateway v1.16.0 the gateway counts each
omission once, as `involvedOmitted` reason `request-unreadable`, and still names
every patient the other requests name, where earlier releases counted nothing.
Each leg's own readers refuse such a request first, so only a request they never
see, such as an embedder's own call, reaches this. The gateway names at most 16
patients within 2 seconds per leg,
and leaves out, with an observer event, any it cannot identify or obtain a token
for in that time.

**What is recorded, and who sees it.** The Hub records the leg under the leg
token's patient and again under each involved patient, marked with how that
patient is involved. On a request that is each `routed`, `unreachable` or
`failed` record; on the answer, the `answered` record, under the patients the
request named and the payer's own binding (a patient named on both is recorded
once). A `failed` record that closes a leg is filed under the request's
patients, and, from the network's deploy, under the answer's too once its
`answered` record may have been written (§6.1a): the answer token's patient on
a leg that takes its patient from the answer, and, after that record was
written, the payer's own binding. A request refused before the Hub can read
`involved` (a payload that does not match its token) is recorded under the leg
token's patient only, and from the network's deploy, only when that token
authorizes the leg in every other respect: it verifies, is for the leg's
frame, operation, `correlationId` and holder (the sender), carries no
`involvement`, and names a patient that fits the leg (below). Any other token
is refused with nothing recorded. The Hub
removes `involved` from the envelope before forwarding the request and before
returning the answer, so neither gateway receives the other patients' identifiers
from it. From the network's deploy it removes `involvedSummary` the same way. Each holder's own view of its audit records includes the records
addressed to it, so the recipient of a request, or of an answer, sees the paired
records of that leg.

The Hub enforces:

- `authorityFrame` must be non-empty (400 otherwise).
- `correlationId` must be non-empty (400 otherwise).
- `timestamp` must parse as RFC 3339 and be within ±5 minutes of Hub clock (400 otherwise).
- `involved`, when present, must decode as a list of at most 16 entries, each with
  one of the involvement values its leg allows (`request-named` on a request;
  `payer-held` or `payer-derived` on an answer, or, while the network moves to wire
  protocol 2.0.0, `responder-held` or `responder-derived`; either form is recorded as
  `payer-held` and `payer-derived` in a version 1 record and as `responder-held` and
  `responder-derived` in a version 2 one, §2.5.2) and a token that verifies exactly
  as `authzToken` does — signature, expiry, frame, operation, `correlationId`,
  holder (the sender) and payload hash — minted with that same `involvement`,
  whose subject is a `pci:` identifier different from the leg token's and from
  every other entry's.
  - On a request, a list that fails this is refused (400) before anything is
    recorded or forwarded.
  - On an answer, an entry that fails it (or every entry, if the list itself
    cannot be read, including an `involved` that is not a JSON string, or is too
    long) is dropped and nothing is recorded from it; the answer is still
    delivered and recorded, since `involved` is recording input only. The Hub
    counts the drops: each entry, or one for a list it cannot read.
  - A request whose `involved` is not a JSON string is refused (400) like any
    list that cannot be read.
  - If the Hub cannot write a paired record for a request, it answers 503
    (`audit append failed`, marked `X-SHN-Delivered: no`; from the network's
    deploy, 502 before) and does not forward the request; the records already written for a request it
    was about to forward are closed `failed`. An answer is still delivered,
    with its own `answered` record, and the missing paired record is counted.
    Before dropping it, the Hub retries a paired record whose append failed
    transiently (no answer, a `5xx` or a `429`), at most twice for the whole
    answer, as the same signed record under the same `recordId`, so it is
    never written twice.
  - These are rules on the envelope's shape and authority, the same at every
    conformance level.
- **Involved summary.** From the network's deploy, the Hub reads `involvedSummary`, when
  present, to record whether the sending gateway stated its `involved` list complete, on
  the leg token's own patient's version 3 record of that side (§2.5.2). It is recording
  input only: nothing about it is ever refused, on a request or an answer, at any
  conformance level, and it is never forwarded. The Hub records:
  - `complete` only when the summary verifies and states an empty `omitted`, and every
    entry it lists arrived and verified. That is the sending gateway's statement that its
    list was complete, recorded as that gateway's; the network does not judge whether the
    list named every patient the message involves.
  - `incomplete` when the summary verifies and states omissions, each reason recorded with
    its count (a reason the Hub does not know is counted under `unrecognized`, the counts
    of all such reasons added together), or when it lists more entries than arrived, or an
    entry the Hub did not verify: those are counted under `unverified`, beside any reasons
    stated.
  - Otherwise, what the Hub knows of the list without a summary: `incomplete`, counting
    `unverified` the entries it did not verify, when there are any, and `unknown` when
    there are none. That is so when there is no summary; when it is not a JSON string,
    does not decode, or is over 4 KiB (it is not counted in the metadata's size bound,
    §5.3); when it does not verify: not signed by the sending holder's registered signing
    key (on a request, the key the Hub authenticated the request with, the one
    registered when the request arrived; on an answer, the answering holder's key as the
    registry holds it when the Hub reads the summary), so a summary signed with a key the
    holder has since replaced does not verify; or for the other side, or bound to
    another token than the side's own `authzToken`; and when it verifies but states
    `unverified` or `unrecognized`, reasons out of order or repeated, a count below 1, or
    a `listed` below 0, over 16, or below the number of entries the list holds.
  - `unknown` for a list the Hub cannot read at all, summary or not. A request's
    payload-hash `denied` record is written before its list and summary are read, so it
    is `unknown` too.

  The Hub reads a summary only on a side of a leg that takes the `involved` list there
  (§4.1), when the leg token names a patient and the list beside it can be read. It
  counts each summary it reads and does not take (`HubInvolvedSummaryUnread`, by side
  and by the Hub's own reason: unreadable, does not verify, or malformed; never by what
  the summary says). A summary it does not read is neither taken nor counted, and is
  removed all the same.
- The leg's own `authzToken` must carry no `involvement` (§4.2): a token minted
  for another patient never stands in for the leg's. This is an authorization
  failure, checked before `involved` is read and whether or not a list is
  present. On a request it is refused (403 `authz token verification failed`,
  marked `X-SHN-Delivered: no`) and nothing is recorded or forwarded; on an
  answer the Hub answers 502 (`response leg authorization failed`, marked
  `X-SHN-Delivered: yes`: the recipient answered), the answer is not
  delivered, and no `answered` record is written.
- The leg's own `authzToken` must name a patient on every leg whose request
  names one, and name none on a leg whose request names no patient (its taxonomy
  row's `subject` is `from-answer`; today `cdex-task-status`). From shn-gateway v1.10.0, the
  network's deploy, any other is refused 403 `authz token's patient does not fit
  the leg`, marked `X-SHN-Delivered: no`, before anything is recorded or
  forwarded. This is a rule on the leg's authority, the same at every conformance
  level. The Authorization Framework mints no other token (§4.1), so only a token
  minted for another leg's rule reaches it. On a leg whose request names no
  patient, the answer's token names the patient the answer discloses, or none,
  and the `answered` record is filed under it. From the network's
  deploy, this is checked before the payload hash on every leg: a
  token whose patient does not fit the leg, over a payload its hash does not
  match, is refused the same 403 with nothing recorded, never recorded `denied`.
  So, from the network's deploy, are the token's other bindings: one that
  verifies but is for another frame, operation, `correlationId` or holder, or
  carries an `involvement`, over a payload its hash does not match, is refused
  403 `authz token verification failed` with nothing recorded, where the Hub had
  recorded it `denied` under the token's patient and answered 502. Only a token
  that authorizes the leg in every respect but the payload reaches the 502
  `payload hash mismatch` and its `denied` record.
- From the network's deploy, a leg that names no patient on either side (its
  taxonomy row's `subject` is `none`; today `cdex-task-subscribe` and
  `cdex-task-signal`, from shn-gateway v1.13.0, and `pas-subscription-subscribe` and
  `pas-subscription-signal`, from shn-gateway v1.16.0) is held to the same rule on both
  sides, at every
  conformance level. A request token that names a patient is refused 403 as above.
  An answer whose token names a patient is refused as the Hub refuses an answer:
  502 `authz token's patient does not fit the leg`, marked `X-SHN-Delivered: yes`
  (the recipient answered), the answer not delivered and no `answered` record
  written. Such a leg involves no patient: an `involved` list on its request is
  refused (400 `involved patients refused`), one on its answer is dropped and never
  recorded, and every record of the exchange names no patient. It has no
  requester-side binding record (§6.1c).
- The envelope must not have been routed while its token lives (409 replay
  rejection). The Hub keys this on the pair the token binds — the
  `correlationId` and the ciphertext's hash — so exactly a byte-identical
  envelope is refused. It is recorded once the envelope passes verification —
  before recipient lookup, auditing, or forwarding — and is never released
  after that; a failed attempt spends that envelope, not its `correlationId`.
  The record is one the Hub keeps for all its instances, so it holds across a
  restart or a deploy of the Hub. See §6.1a for the retry rule.
- The `X-Holder-Assertion` is used once (409 `replay detected`): send a fresh
  assertion, with its own `jti`, on every `POST /route`, as the Authorization
  Framework already requires on `POST /authorize`. The Smart Gateway and the
  SDK's `Identity.Assertion` issue one per call; a client that reuses one
  header across requests is refused from its second.
- The request token must be young: the Hub refuses one the Authorization
  Framework minted more than 5 minutes before the envelope reaches the Hub
  (400 `stale or future timestamp`), timed on the network's own clocks. A
  gateway requests the token after sealing the payload and just before
  sending it, so a token is seconds old when it arrives.
- If the Hub cannot reach its replay record it fails closed (503 `replay
  guard unavailable`, marked `X-SHN-Delivered: no`): the Hub's own fault, not a
  judgment that the leg is a replay. Nothing is audited or forwarded, and a
  resend sealed afresh is safe once the Hub answers again.

### 5.2 Payload encryption

The payload is encrypted with an **X25519 anonymous sealed box** to the recipient's
`EncPub` key (the `encPub` of its row in `GET {registrar}/holders`, §1a, §2.3).
The sender needs only the recipient's public key; the Hub never has any
decryption key.

```go
// Seal: encrypt payload to recipientPub.
func Seal(meta Metadata, payload []byte, recipientPub *[32]byte) (Envelope, error)

// Open: decrypt using the recipient's own key pair.
func Open(e Envelope, recipientPub, recipientPriv *[32]byte) ([]byte, error)
```

`Seal` uses `golang.org/x/crypto/nacl/box.SealAnonymous` with `crypto/rand`. From
shn-sdk v1.11.0, `Seal` refuses a recipient key of small order (`ErrLowOrderKey`: the
all-zero key, or another point of small order, in any encoding) before sealing anything;
from shn-gateway v1.9.0, the network's deploy, the registrar refuses to register one (§2.3).
`Open` uses `box.OpenAnonymous`. A caller lacking the private key cannot open the
box; this is the structural basis of payload-blind routing.

From shn-gateway v1.17.0, a Smart Gateway refuses a request leg whose recipient's registered
encryption key is not usable (one `Seal` refuses, above) before anything is sent: no token is
asked for and nothing reaches the Hub. Its caller is answered `502 {"error":"the recipient's
registered encryption key is not usable","rule":"authentication"}` (on a FHIR operation route,
an OperationOutcome whose `diagnostics` is that error), at every conformance level, and the
exchange record names the gateway's own refusal on `authentication`; the record's reason names
the cause. The recipient's operator replaces the key by rotating its encryption key (§2.4).
Before shn-gateway v1.17.0, from v1.12.0, such a leg was answered `502 {"error":"seal
failed"}`, recorded as `other`, with nothing sent. A recipient's gateway refuses to send an
answer to such a requester the same way (§6.1).

### 5.3 Wire encoding

An `Envelope` serialises to JSON. The `ciphertext` field is a `[]byte` and is
base64-standard-encoded by `encoding/json`. The full wire structure is:

```json
{
  "metadata": {
    "sender":          "my-provider",
    "recipient":       "acme-payer",
    "transactionType": "coverage-eligibility",
    "authorityFrame":  "provider-tpo",
    "authzToken":      "{\"operation\":\"eligibility-inquiry\",...}",
    "timestamp":       "2026-06-06T13:55:00Z",
    "correlationId":   "8f3d..."
  },
  "ciphertext": "<base64>"
}
```

Maximum body size accepted by Hub and Gateway endpoints: **8 MiB**, apart from the leg-specific
limit below. The limit bounds the sealed
envelope, and the ciphertext is base64 in it, so the largest request body a leg carries is just
under 6 MiB. From shn-gateway v1.1.0, a body over the limit is refused `413`
`{"error":"request body too large"}`, and one whose sealed envelope would be is refused `413`
`{"error":"request body too large: sealed for the network it is over the 8 MiB an envelope may
carry"}` by the sending gateway, before anything is sent (a request whose envelope only its token
and involved list take over the limit is refused after its token is minted). A FHIR operation route answers each as an
OperationOutcome whose `diagnostics` is that error.

**Content coding.** From shn-gateway v1.1.0, the Hub's `POST /route` and a gateway's
inbound route (§6.2) and ingress read a request body sent with `Content-Encoding: gzip`
(or `x-gzip`) decoded; `identity`, an empty value or no header reads it as sent.
Everything is verified, hashed, carried and recorded over the decoded body, so a
gzip-coded exchange is the exchange it would be uncoded. A body's limit (8 MiB; at the
Hub and a gateway's inbound route the leg's own limit, §5; on a documentation attachment
submission the gateway's attachment ceiling) applies to the decoded body: one that decodes past it is
refused `413` `{"error":"request body too large"}`. The coded body is read no further than
that limit plus 1/1024 of it plus 1 KiB, more than a gzip of a body at the limit from a
usual encoder takes, so a coded body that decodes to little or nothing for longer is
refused `413` the same way. The Hub does not know the leg until it has read the envelope,
so it reads every coded body to the bound of the largest envelope, then holds the decoded
body to its leg's limit. Any other coding, or a stack of codings (`gzip, gzip` included), is
refused `415` `{"error":"unsupported content coding"}` with `Accept-Encoding: gzip`, as
a refusal on message integrity, without reading the body. A FHIR operation route
answers each of these refusals as an OperationOutcome whose `diagnostics` is that
error; the ingress token endpoint answers the `415` as an OAuth error
(`{"error":"invalid_request","error_description":"unsupported content coding"}`), and
reads its form under its own bound rather than the 8 MiB limit. An answer of at least 1 KiB
from the Hub's `POST /route`, a gateway's inbound route, or an ingress route other than
its token endpoint is gzip-coded when the request carries `Accept-Encoding: gzip`, and
each of their answers states `Vary: Accept-Encoding`. From shn-gateway v1.3.0 an answer
carrying a strong `ETag` stays uncoded, since coding would make that validator untrue.
The Hub reads a recipient's gzip
answer the same way: the 8 MiB answer limit applies to the decoded answer, and a `2xx`
answer whose coded stream runs past that limit plus 1/1024 of it plus 1 KiB is refused as
over the limit, at once. A refusal past it keeps its status, with no body read.
From the network's deploy, a `2xx` answer's limit is the one the request states to the recipient
(§6.1, `X-SHN-Answer-Max-Bytes`): 8 MiB unless the requester stated more on a leg whose answers
may be larger, up to that leg's limit. An answer over it is refused
`502 {"error":"response body too large"}`, marked `X-SHN-Delivered: yes` (§6.1); one not coded
that states a length over it is refused before any of it is read. An answer over 8 MiB is held in
the same bounded number of large envelopes as a request over 8 MiB, taken as a request's is. With no room for it, it is refused
`502 {"error":"large envelope budget exhausted"}` with `Retry-After`, marked
`X-SHN-Delivered: yes`, since the recipient answered, and the leg is closed `failed`. It is never
a `503`, which the Hub answers only when nothing was delivered. While it holds its place, the
answer must be read by its requester within 30 seconds, or the Hub stops writing it.
From the network's deploy, a recipient's gateway that refuses its system's answer and attests it
(a raw `502` marked `X-SHN-Delivered: yes`) may state a wait in `Retry-After`, a whole number of
seconds from 1 to 60, for a refusal that passes, such as having no room to hold the answer now. The
Hub relays that wait beside its own reason and the attested rule, still delivered yes: the wait
never says a resend is safe. Any other value is not relayed, and nothing of a participant's own
answer, framed and sealed in a `2xx`, is.

The Hub holds each envelope to its own leg's limit, read from the envelope's metadata alone: 8 MiB,
and 22 MiB for `cdex-attachment-submit`. It holds a bounded number of envelopes over 8 MiB at once.
An authenticated request for one that does not fit is refused
`503 {"error":"large envelope budget exhausted"}` with `Retry-After`, marked `X-SHN-Delivered: no`,
before it is decoded, so nothing is recorded or forwarded: after that wait, build the leg again
(§6.1a). An envelope at or under 8 MiB is never refused for this. A request that states its length
is counted before any of it is read; one that states none, or is gzip-coded, is read to 8 MiB and,
past that, counted at the largest envelope any leg may carry. While it holds its place an envelope must arrive within
30 seconds, or it is refused `400 {"error":"read body failed"}`. On every leg, a request envelope
whose metadata is over 256 KiB is refused `413 {"error":"request body too large"}`; the metadata of
an envelope a gateway builds is far under that. From the network's deploy, `involvedSummary` is not
counted in that bound: it has its own, 4 KiB, over which the Hub does not take it (it counts it as
unreadable) and refuses nothing (§5.1); the envelope as a whole is still held to its leg's limit. An answer's metadata over 256 KiB, its involved
list aside, is refused `502 {"error":"response body too large"}`, marked `X-SHN-Delivered: yes`, as
an answer over the limit is; its involved list over that size is dropped and the answer delivered. From shn-gateway v1.1.0, a gateway records the budget's
refusal as `routing`, and answers its caller `503` with the Hub's `Retry-After`: it is transient,
the network cannot carry this body right now.

From shn-gateway v1.1.0, the `cdex-attachment-submit` leg has its own bounds. Its body may be up to
the network's attachment ceiling, 16 MiB (the SDK's `MaxAttachmentBytes`), and its sealed envelope
up to 22 MiB (`MaxRequestBytesFor`); the recipient's gateway holds each envelope to its own leg's
limit, read from the envelope's metadata alone, never the payload. A gateway may set a
lower ceiling, and refuses a submission over its own `413` `request body too large` before reading
anything in it; at a provider's gateway each of these answers is an OperationOutcome whose
`diagnostics` is that reason. A payer may declare the largest single inline attachment (file) its
system accepts, in bytes after base64 decoding (its registry entry's `attachmentMaxBytes`): the
provider's gateway refuses a submission carrying an inline file over the smaller of that and its
own ceiling `413` `attachment too large: an inline attachment is N bytes, over the M the payer's
system accepts`, before anything is sent. The declared limit applies to inline files
only, each on its own, wherever the submission carries them (each object-valued `valueAttachment`,
a `QuestionnaireResponse`'s answers included, and each attachment of a `DocumentReference`'s
content): an attachment given by `url`, content with no inline file, and `data` that is not
well-formed base64 are carried, and several
files each under the limit are carried whatever their sum. A payer that declares no limit has
only the ceiling applied. Each refusal is `routing`, at every conformance level.

**Instead of a submission over these bounds.** Two ways stay within them; neither is the
network's to decide, and neither has been shown with a payer:
- **An attachment given by `url`.** The network carries it as sent, whatever size it states:
  the declared limit applies to inline files only. Whether the payer fetches it, and with what
  authorization, is between the provider and the payer; the network does not fetch it, and no
  payer has yet been shown fetching one sent through the network. CDex 2.1.0 requires a payer's
  server to support only one of an address (`url`) and inline `data`, and says it should
  document which (OperationDefinition `submit-attachment`): check what the payer documents.
- **Several submissions.** CDex 2.1.0's `$submit-attachment` takes `Final`: `false` says the
  provider expects to send more for the same prior authorization, and `true`, or no `Final`,
  says this is the last (OperationDefinition `submit-attachment`). The IG notes that payers
  typically anticipate a single submission and may discourage several. The network carries
  each submission as sent, its `Final` included, each within the bounds above; no payer has
  yet been shown taking documentation split this way.

---

## 6. Surfaces

### 6.1 Hub — originate a leg

```
POST {hub}/route
Content-Type: application/json
X-Holder-Assertion: <base64(json(assertion))>

<JSON-encoded Envelope>
```

The Hub:

1. Verifies the assertion (audience `"hub"`, `HolderID` == `envelope.metadata.sender`) and uses it once (its `jti`; a reused one is 409).
2. Verifies the authz token (`VerifyBound` with request `operation` and `frame`).
3. Rejects stale/future timestamps, a request token minted more than 5 minutes earlier, and replayed envelopes (the same `correlationId` and ciphertext).
4. Appends a `"routed"` audit record to the Audit Plane (mandatory; on failure `503 {"error":"audit append failed"}`, marked `X-SHN-Delivered: no`, from the network's deploy, and `502` before; nothing is forwarded).
5. Forwards the envelope to `recipient.BaseURL + /substrate/inbound`: the
   sender's metadata and ciphertext unchanged, less `involved` and
   `involvedSummary`, which the Hub reads and removes (§5.1). The Hub re-encodes the envelope JSON it forwards, so
   the forwarded body is not byte-identical to the one you posted.
6. Verifies the response envelope's authz token (response `operation`, same
   `correlationId`, `sender == original recipient`, `subject == request token subject`).
7. Appends an `"answered"` audit record.
8. Returns the verified response envelope, less its `involved` and `involvedSummary` and re-encoded the
   same way, as the HTTP response body (200 OK).

If the Hub cannot reach its replay record at step 1 or 3, it fails closed (503, its own
fault, not a replay refusal) rather than route the leg unguarded.

**The largest answer a requester reads.** A requester may state the largest answer envelope it
reads in `X-SHN-Answer-Max-Bytes`: a number of bytes, in decimal digits and nothing else. A
requester cannot ask for less than the network's 8 MiB (§5). A value under 8 MiB, no value, or one
that is not decimal digits reads as 8 MiB. A value above the leg's own answer limit, however many
digits it has, reads as that limit. The SDK's `EffectiveAnswerLimit` is this rule, and its `MaxResponseBytesFor` names each
leg's answer limit (`MaxResponseBodyBytesFor`, the limit on the answer's body). From the network's
deploy, the Hub holds a recipient's answer to the limit the requester's value reads as, and states
that limit to the recipient's gateway in the same header on the request it forwards (§5); before,
it held every answer to 8 MiB and stated none. Whether an answer is larger than 8 MiB is the
recipient's side's to decide: a recipient's gateway that does not read the header answers to
8 MiB.
From shn-sdk v1.20.0, the SDK's requesters (`RunEligibility`, `RunPriorAuth`, `ResumePriorAuth`
and `Inquire`) state on every leg the limit they read, and fail an answer over it as too large,
with an error that unwraps to `*http.MaxBytesError` carrying the limit. `PostRaw` and `PostJSON`
fail an answer over 8 MiB the same way. Before, each read an answer to the limit and cut it there.
A `2xx` answer over it then failed as an envelope or JSON it could not read, or, from `PostRaw` or
`PostJSON` with nothing to decode it into, did not fail at all. Any other answer over it failed with
its status and the cut body.
From shn-gateway v1.19.0, a gateway states on every leg it sends the largest answer envelope it
reads: 22 MiB on `dtr-questionnaire-fetch` and `dtr-valueset-expand`, whose answer body may be up
to 16 MiB, and 8 MiB on every other leg. It holds the opened answer's body, a framed refusal's included, to the leg's body
limit, and refuses one over it as `502 response body too large`, delivered yes. As a recipient, it
reads its system's answer to the smaller of the leg's body limit and the limit the Hub states, and
holds the sealed answer to the limit the Hub states. With none stated it holds both to 8 MiB, as
before. Each gateway holds an answer over 8 MiB in its budget for large envelopes. With no room for
it now, it refuses it `502` with `Retry-After`, marked `X-SHN-Delivered: yes`, and never with a
`503`: the recipient's system answered and may have acted. It records and attests each refusal of
an answer for its size or for room on `limit`. It reads a refusal of an answer on `routing` (a
gateway before v1.19.0 attests its size refusal there, and from v1.10.0 every gateway its refusal
of its system's redirect to another origin) as the recipient's gateway's refusal, not as one for
size. A requester's gateway before v1.19.0 reads a size refusal only on `routing`, so behind a
recipient's gateway from v1.19.0 it answers its caller the recipient's gateway's refusal, `502`
marked `X-SHN-Delivered: yes` (`the recipient received this request and answered, but its gateway
refused to send the answer; …`), where it answered `502 response body too large`: still delivered
yes, never sent again. From the network's deploy, the
Hub states `limit` as the `rule` of its own refusal of an answer over its limit or with no room to
hold it (`502`, delivered), where it stated `routing`; its refusal of a request it has no room for
(`503`, nothing delivered) stays on `routing` (§6.1). A gateway reads neither refusal by the rule
the Hub states: from v1.19.0 it records both on `limit`, whichever rule a Hub states, and a gateway
before v1.19.0 records both on `routing`, as before. Each answers its caller from the reason and the
delivered mark alone, so what reaches the requester is unchanged.

From the network's deploy, a Hub instance that has not read the registrar's feed once
since it started refuses every leg before step 1 with `503 {"error":"registry not yet
loaded"}`, `X-SHN-Delivered: no`, `Retry-After: 3` and `Connection: close`. It is a refusal on routing: the
instance cannot yet tell a registered holder from a stranger, as sender or as recipient,
so it neither refuses you as unknown nor routes. Nothing is audited or forwarded. An
instance is unready only until that first read, normally its first few seconds after it
starts, unless the registrar cannot answer: resend a freshly sealed envelope after the wait
(§6.1a). `GET /transport-key` is served throughout. From shn-gateway v1.12.0, a
gateway records this refusal as
`routing` and answers its caller `503` (an OperationOutcome with code `transient` on a FHIR operation route) with the Hub's `Retry-After`, as it does the large
envelope budget's refusal (§5).

**A leg for another role.** From shn-gateway v1.5.0 (the network's deploy of that
release, whatever release a gateway runs), between steps 3 and 4, after the custodian check and before the
check of the legs a recipient takes (both below), the Hub
checks the recipient's registered `role` against the roles the leg's row (§4.3) names
for its recipient, for every leg. A recipient of another role, or registered with
none, is never contacted, whatever legs it declares: the Hub appends a `"refused"`
request record and answers `422` with `X-SHN-Delivered: no`:

- `{"error":"the recipient cannot take <leg>: it is registered as <role>, and <leg> is answered by <roles>"}` (from shn-gateway v1.5.0, the network's deploy)

**A token naming another custodian.** From the network's deploy, after step 3, once the
leg's token and its `involved` list have verified and the envelope is claimed, and before
the recipient's role and the legs it takes are checked, the Hub holds them to any custodian
the Authorization Framework signed into them (§4.2), on every leg and at every
conformance level. A token that names no custodian is unbound and passes, the leg's
own and an involved patient's alike. The Framework signs in no custodian until the
network turns on the setting behind it, which stays off until participants run a
release that knows the field, so until then every token passes this check; even then
it names a custodian only for a pair that both declare the claim (§4.2). On a
consent-gated leg (one whose row in §4.3 names a consent; today
`federated-query`), a leg token that names a custodian goes
only to that custodian, and an involved patient's token that names a custodian must
name the leg token's: by the leg token's custodian and the involved token's, X and X
is routed, X and none is routed, and X and Y, or none and X, is refused. On any other
leg no token names a custodian. A refused leg's recipient is never contacted: the Hub
appends a `"refused"` request record under the token's patient and each involved
patient, and answers `403` with `X-SHN-Delivered: no`:

- `{"error":"authz token's custodian is not the recipient"}`
- `{"error":"an involved patient's authz token names another custodian"}`
- `{"error":"authz token names a custodian on a leg that is not consent-gated"}`

It is a refusal on per-leg authority. The Framework mints a custodian only as the
authorize request names it, so a gateway that names the leg's recipient as the
custodian, as the Smart Gateway does, never meets it. A Smart Gateway answers its
caller as it answers every Hub `4xx` about its own standing: `502 hub refused the
exchange: authz token's custodian is not the recipient` (§6.1b). An answer's token
names no custodian either: the Hub refuses one that does as it refuses any answer
whose token does not authorize it (step 6), `502 response leg authorization failed`,
marked `X-SHN-Delivered: yes`, the answer not delivered and no `answered` record
written. The Framework never mints one on a response operation.

**A token naming no custodian, where the network requires one.** From the network's
deploy, the Hub can require a custodian on a consent-gated leg, behind a network
setting that is off in every environment; this changelog will say so one release ahead
of any environment turning it on, and an environment turns it on only where its
Framework mints the custodian. Where it is on, at the same step and on per-leg
authority at every conformance level, a consent-gated leg's token that names no
custodian is refused, and so is an involved patient's token that names none: by the
leg token's custodian and the involved token's, only X and X is routed, and X and
none, none and X, and none and none are refused (X and Y as above). Since the
Framework names a custodian only for a pair that both declare the claim (§4.2), a
federated query between a requester and a facility that do not both declare it is
refused there; a Smart Gateway from shn-gateway v1.18.0 declares it. Any other leg is
unchanged. The Hub appends a `"refused"` request record under the token's patient and
each involved patient, never contacts the recipient, and answers `403` with
`X-SHN-Delivered: no` and `{"error":"authz token names no custodian on a consent-gated
leg"}` for the leg's own token, or `{"error":"an involved patient's authz token names no
custodian on a consent-gated leg"}` for an involved patient's. A Smart Gateway answers its
caller `502 hub refused the exchange: authz token names no custodian on a consent-gated
leg` (§6.1b), and, from shn-gateway v1.19.0, records either refusal as `refused` on
`authority`; before it, it records them with outcome `other`, naming no rule. Where the
setting is off, a token naming no custodian passes, as above.

**A leg its recipient does not take.** Between steps 3 and 4, for a leg the network
marks with the release that brings it (today `cdex-attachment-submit`, since 1.1.0,
`cdex-attachment-request`, since 1.5.0, and, from shn-gateway v1.12.0,
`cdex-task-status`, from shn-gateway v1.13.0, `cdex-task-subscribe` and
`cdex-task-signal`, from shn-gateway v1.16.0, `pas-subscription-subscribe`,
`pas-subscription-signal` and `pas-subscription-notify`, and from shn-gateway v1.19.0,
`dtr-valueset-expand` and `dtr-questionnaire-error-log`),
the Hub checks the recipient's `legs` (§2.3). A recipient whose list lacks the leg,
`[]` included, or that declares no list — it registered with a build older than the
declaration, and so older than the leg — is never contacted. The Hub appends a
`"refused"` request record and answers `422` with `X-SHN-Delivered: no`, naming the
leg by its flat name:

- `{"error":"the recipient does not take <leg>: it declares the legs it takes, and <leg> is not one"}`
- `{"error":"the recipient does not take <leg>: it declares no legs, and <leg> is since <release>"}`

No other Hub refusal is a `422`, so the status and `X-SHN-Delivered: no` together say
the network refused the leg on routing (from shn-gateway v1.5.0, the network's deploy, for
either reason); the
reason is for people, not for parsing.
Every leg the network does not mark passes this step whatever the recipient
declares.

**The Hub returns the response envelope synchronously** in the HTTP response body.
The originator reads the response from the `POST /route` reply — there is no
polling or callback.

On error the Hub returns a JSON error body `{"error": "<message>"}` with an
appropriate 4xx/5xx status, and the header `X-SHN-Delivered` saying whether the
recipient's gateway received the request: `no` when the Hub refused before
forwarding, or the recipient's gateway was not reached or refused the request
at its edge (`4xx`) or, from shn-gateway v0.62.0, stated that it refused it before acting (below); `yes` when the recipient answered and the Hub could not
read, decode, verify, audit or re-encode the answer; `unknown` when the recipient answered
`5xx`, the connection failed after the request was sent, or it did not answer
before the forward gave up, so it may have received the request. An error
without the header did not come from the Hub (a load balancer in front of it,
say); a Smart Gateway reads a `5xx` of that kind as `unknown`. A failed forward
names the recipient's status, never its body: `forward to recipient failed: the
recipient answered 503`, `… the recipient refused it (403)`, `… the recipient
could not be reached`, `… the connection failed after the request was sent`,
`… the recipient's answer could not be read`, `… the recipient did not answer
in time`. From the network's deploy, a recipient's `5xx` whose gateway marked
it (below) names that mark after the status: `… the recipient answered 502,
its gateway refusing it`, `… its gateway's own failure`, `… its gateway unable
to reach the network`. When the Hub cannot write its own audit record (`audit append failed`),
the status follows the header, from the network's deploy: `503` marked `no`, its
own audit store unavailable with nothing delivered, and `502` marked `yes` or
`unknown`, since the recipient may have acted; before, it was `502` whatever the
header. An error response never releases the envelope — retry with a freshly
sealed one (§6.1a).

**What the error is, by structure.** From the network's deploy, every error
body the Hub's `POST /route` answers also states what it is beside the `error`
text, which is for people and unchanged:

- `outcome`: `refused`; `unreachable` (the recipient was not reached or did
  not answer, or its gateway stated that it took no action because it does not
  know the sender yet, or, from shn-gateway v1.19.0, that it could not reach a
  party itself); `upstream-error` (the recipient answered a `5xx` of which its
  gateway stated nothing more); or `other` (the Hub's own failure, the
  recipient's gateway's own failure it stated, from shn-gateway v1.19.0, or an
  answer lost on the way back). It is the outcome a
  Smart Gateway's exchange record holds for the leg, not §6.1b's leg outcome,
  which counts the Hub's own refusals `unreachable`;
- `refused_by`, on a refusal: `hub`, or `recipient` for the recipient's
  gateway;
- `rule`, on a refusal: the network rule it rests on, one of `authentication`,
  `authority`, `consent`, `routing`, `replay`, `integrity`, `audit`,
  `fidelity`, `conformance` and `limit` (`fidelity` only as the rule a
  recipient's gateway attested: the Hub makes no edit). It is left out when
  the refusal named none: unknown, never guessed. From the network's deploy,
  a recipient's gateway's refusal at its edge (a `4xx`) states the rule that
  gateway marked it with: its `X-SHN-Refusal` header, present once and naming
  one of the rules above. A gateway that marked it with no rule (`fault`,
  `participant-system` or `unreachable`), or did not mark it (one before
  shn-gateway v1.19.0), states none.

From the network's deploy, a recipient's raw `5xx` (neither its attested
refusal of its system's answer nor its statement that it took no action) is
stated by the mark its gateway put on it, read the same way: a rule is that
gateway's refusal on it (`refused`, `recipient`, the rule); `fault` is its
gateway's own failure (`other`); `unreachable` is a party its gateway could
not reach (`unreachable`). Any other mark, or none (a gateway before
shn-gateway v1.19.0, or a proxy in front of it), is `upstream-error`, as
before. Each reason keeps `the recipient answered <status>`, which a gateway
that reads the text reads as before.

For example, `409 {"error":"replay detected","outcome":"refused","refused_by":"hub","rule":"replay"}`.
The requester-side binding route below states its refusals the same way.
A gateway should read these members, not the text, which is for people.
Every combination the Hub's
`POST /route` answers, with the outcome a gateway records for it, is pinned in the gateway's
`engine/testdata/hub-refusals.json`. The Smart Gateway reads the `error` text
and, on a recipient's attested refusal, the `rule`; from shn-gateway v1.20.0
also on a recipient's refusal at its edge, which it records and marks with
that rule, and the `outcome` and `rule` on a recipient's raw `5xx`, never its
text. What it records agrees with
the members on every answer but one: a `fidelity` the recipient's gateway
attested or marked (on its answer refusal, its `4xx` or its `5xx`) is recorded
as `other`, because the gateway records a fidelity refusal with the stage it
was made at, and neither the attestation nor the mark carries the stage. The
`503 replay guard unavailable` states `other` with no `rule`: the Hub could not
reach its replay record, so it judged nothing (§6.1a).

From shn-gateway v0.62.0, one recipient answer is relayed rather than reported as
a failed forward. A recipient's Smart Gateway that does not know the sender yet (the sender
registered within the gateway's registrar poll interval, and one re-read of the
registrar feed did not find it) refuses the leg before acting on it, with `503`,
`Retry-After` and the header `X-SHN-Not-Acted: requester-unknown` (§6.2). The
header is the recipient's own statement that it took no action; the Hub relays it
and does not verify it. The Hub answers `503 {"error":"forward to recipient
failed: the recipient does not know the sender yet and took no action; resend
with a freshly sealed envelope"}` with `X-SHN-Delivered: no`, the same
`X-SHN-Not-Acted` header, and the recipient's `Retry-After` when it is a whole
number of seconds from 1 to 60 (otherwise `3`). The Hub reads the header only on
a `503` and only with a value this section names; on any other answer it is ignored
and the failed forward reads as above.

From shn-gateway v1.1.0, a recipient's Smart Gateway that has no room for an envelope over 8 MiB
refuses it the same way, before acting on it, with `503`, `Retry-After` and
`X-SHN-Not-Acted: at-capacity`. The Hub answers `503 {"error":"forward to recipient failed: the
recipient's gateway has no room for this envelope and took no action; resend with a freshly sealed
envelope"}` with `X-SHN-Delivered: no`, the same header and the same `Retry-After` rule. The refusal
is `routing`, and transient. Your gateway answers your caller `503` with that `Retry-After`,
saying the recipient's gateway has no room for this envelope now and took no action on this leg. A
provider's gateway with no room for a documentation attachment submission refuses it `503` with
`Retry-After`, before reading it: an OperationOutcome with code `transient` whose `diagnostics` is
`attachment budget exhausted`. A submission it holds must arrive within 30 seconds, or it is refused
`400`.

From shn-gateway v1.1.0, a recipient's Smart Gateway that refuses to send its system's answer
after the system answered (it may have acted on the request) says so. It answers the forward
`502 {"error":"<its reason>","rule":"<rule>"}` with `X-SHN-Delivered: yes`: the one answer on which
a recipient's gateway sets the header, its statement that its system answered. `rule` is the
refusal's rule from the closed list of the exchange record's refusal rules; an answer over the
network's limit (§5: the sealed answer is bounded by 8 MiB, so the largest answer most legs carry is
just under 6 MiB; from shn-gateway v1.19.0, 16 MiB on `dtr-questionnaire-fetch` and
`dtr-valueset-expand`, §5.3) is refused for size, never relayed cut short, on `routing` (from shn-gateway
v1.19.0, on `limit`, above), with the reason `response body too large`. From shn-gateway v1.9.0, the forward is refused this way on
`integrity` when the recipient's system answers it with a redirect from `https` to `http`: the
recipient's gateway does not follow the redirect, since a `307` or `308` would send the
request's body in cleartext, and its reason is `the <role>'s system redirected this request from https to http, where it would
travel in cleartext: it was not sent there`, `<role>` naming the recipient (`payer` for a payer).
From shn-gateway v1.10.0, the forward is also refused this way, on `routing`, when the
recipient's system answers it, a request that carries a body, with a redirect to another
origin (another scheme, host or port), whatever its code: the recipient's gateway does not send
it there, and its reason is `the recipient's system redirected this request to another origin
(<origin>), where this gateway does not send it; the recipient's operator must point its
registered endpoint at the final address`, naming the redirect's origin only. A redirect within
the recipient's origin is followed.
From shn-gateway v1.17.0, the forward is also refused this way, on `authentication`, when the
requester's registered encryption key is not usable (§5.2): the recipient's gateway asks no token
for its system's answer and does not send it, and its reason is `the recipient's registered
encryption key is not usable` (the answer's recipient being the requester). Refused before its system answered (an answer the recipient's
gateway builds itself), the same `502` carries no `X-SHN-Delivered`, so it is no attestation: the
Hub relays no rule and marks it `X-SHN-Delivered: unknown`, and the requester's gateway answers
its caller `502 the recipient may have received this request (forward to recipient failed: the
recipient answered 502): check its outcome before resending` and records an upstream error, with
no rule.
From shn-sdk v1.17.0, a `Responder` refuses such an answer the same way, with the same `502` and
body: attested delivered once its `Adjudicator` has answered, and with no attestation when it
refuses the request itself first; before, it answered `500 seal failed`.
The Hub honours the header only on a recipient's `502`, only as
`yes`, and ignores it (or any other value) on any other answer. It never relays the recipient's
reason: it answers `502 {"error":"forward to recipient failed: the recipient's gateway refused its
system's answer","rule":"<rule>"}` with `X-SHN-Delivered: yes`, and closes the leg `failed`; a
`rule` the recipient did not name, named outside the closed list, or named as `other`, is not
relayed (unknown, never guessed). A `2xx` answer over the limit that reaches the Hub itself is refused `502
{"error":"response body too large"}`, `X-SHN-Delivered: yes`. The requester's Smart Gateway
answers its caller with `X-SHN-Delivered: yes`: `502 {"error":"response body too large"}` for the
size refusal, and otherwise `502 {"error":"the recipient received this request and answered, but
its gateway refused to send the answer; it may have acted on the request: check its outcome before
resending"}` (each an OperationOutcome whose `diagnostics` is that reason on a FHIR operation
route; from shn-gateway v1.12.0, each in the shape of a delivered answer, below). It records a
refusal by whoever refused the answer on that rule (`other` when the Hub
relayed none, or relayed `fidelity`, which is recorded with a stage the statement does not
carry): check the request's outcome before resending it. On a Smart Gateway's own answer to
its caller, a missing `X-SHN-Delivered` means delivery is not stated, never `no`.

From shn-gateway v1.12.0, the requester's Smart Gateway states delivery by structure, not in its
text alone, on every error it answers its caller with once the recipient may have received the
request. One rule decides it, by where the call has got to:

- **After an answer.** From shn-gateway v1.12.0, once a leg of the call has handed back an answer
  verified as its recipient's own (its answer token passed `VerifyBound`, its sender and correlation are the
  recipient's and the leg's, and it decrypted and its frame decoded), every error the gateway then
  writes on that call is `yes`, whatever refuses it: its own checks of the answer at any level (a
  repeated member name, the answer's shape, its patient linkage), an opt-in conformance check at
  `structural` or `strict` (§8.1: the `502` `ingress validation failed`, or, at `strict`, the
  `500` when the check could not run), an edit of SHN's that cannot be made (a line carry, a
  re-key), its own failure, and a later leg of the same call that fails or is refused. A recipient
  may have acted: on a call that sends several legs, it may be an earlier leg's. A later leg's
  error answer carried from its recipient keeps its bytes, and carries `X-SHN-Delivered: yes`.
- **Before any answer.** From shn-gateway v1.12.0, a leg's own failure states what it says. It is `unknown` for the Hub's
  error marked `unknown`, a `5xx` with no marker, a connection to the Hub that failed after the
  request was written, a leg with no answer within its wait after the request was sent (the
  `504`), and a Hub `200` whose answer could not be read, was not an envelope, carried an answer
  token that could not be read or failed verification, or named another sender than the recipient
  or another correlation than the leg's (`response sender mismatch`, `response correlation
  mismatch`), since something other than the recipient may have written it; that last reads `the
  recipient may have received this request (<reason>): check its outcome before resending`, where
  before shn-gateway v1.12.0 it read `… its answer could not be accepted (<reason>) …`. It is `yes`
  for the Hub's error marked `yes`, and for an answer verified as the recipient's own and then
  refused, which keeps the earlier text: it fails to decrypt (`response decryption failed`), its
  frame fails to decode (`response frame decode failed`), its frame states `204` and carries a
  body, or, with `REQUIRE_SHARED_LINE`, its frame states another contract line than the leg's
  (`response contract version mismatch: …`). A refusal before the request was sent states none.

Each keeps its status and its text, and carries `X-SHN-Delivered: yes` (a recipient received the
request and answered) or `unknown` (the recipient may have received it). Its body keeps every
member and issue it had. On the CDS Hooks route the body keeps its media type, `application/json`,
and its members, the `error` member first and as before, with RFC 9457 problem details members
after them:
`{"error":"<text>","type":"tag:smarthealthnetwork.org,2026:gateway/delivered/<yes|unknown>","title":"<title>","status":<status>,"detail":"<text>"}`.
The title is `A recipient received this request and may have acted on it` for `yes`, and
`The recipient may have received this request and acted on it` for `unknown`. On the
`/scenario` routes, test tooling, the same body is `application/problem+json`. On a FHIR
operation route the body stays the OperationOutcome above, and its first issue gains `details`,
a CodeableConcept whose one coding has system `tag:smarthealthnetwork.org,2026:gateway/delivered`
and code `yes` or `unknown`; any other issue (a validator's, echoed) is kept as it was. A caller
decides by the header, the `type` or the coding, never by the text. An error of a Smart Gateway's
own that states no delivery (one before the request was sent) is unchanged: no
`X-SHN-Delivered`, no `type`, and an OperationOutcome without `details`. Before shn-gateway
v1.12.0, only two answers, refused after the recipient answered, carried `X-SHN-Delivered: yes`
(an answer refused for size, and the recipient's gateway refusing to send its system's answer),
and none carried the problem details members or the coding.

### 6.1a Retries — a freshly sealed envelope per attempt

The Hub records each envelope once it passes verification (§5.1) — before
recipient lookup, auditing, or forwarding — and never releases it, whether the
exchange then succeeds or fails. The record is the pair the request token binds:
the `correlationId` and the ciphertext's hash. While the request token lives
(§5.1) a second byte-identical envelope is rejected
`409 {"error":"replay detected"}` — **including your own resend of the same bytes
after an error**. In particular, a `502` or `503` from a failed exchange — recipient
unreachable, a forward or audit-append failure, or a mis-constructed response
envelope — does not free that envelope for reuse. (A request refused at
verification itself — a 400/401/403, or the 502 payload-hash mismatch — is
rejected before it is recorded; the rule below is correct in either case, so you
never need to distinguish.)

The record is one the Hub keeps for all its instances, in its own database, so a
Hub restart, a deploy or a second instance does not forget it, and a flood of
distinct envelopes does not push one out early: a routed envelope is refused
again until its request token expires, after which the token itself is refused. If the Hub cannot
reach the record, it fails closed with
`503 {"error":"replay guard unavailable","outcome":"other"}`, marked
`X-SHN-Delivered: no`, rather than route it unguarded: the Hub's own fault, not
a replay refusal. Nothing is audited or forwarded. So a resend of the same bytes is refused for as long as it could
otherwise be routed. Never resend an envelope, refused or not: build the leg again
(below).

Two further rules close what the envelope record leaves open:

- **The assertion is used once.** The Hub claims each `X-Holder-Assertion`'s `jti`
  until the assertion expires (§3.4). The envelope's `timestamp` is not signed, so
  a captured envelope can be re-stamped, but the record keys on what the token
  binds (the `correlationId` and the ciphertext's hash), not on the timestamp, and
  the captured assertion is already spent.
- **The request token must be young.** The Hub refuses a token the Authorization
  Framework minted more than 5 minutes before the leg reaches the Hub
  (`400 {"error":"stale or future timestamp"}`), timed on the network's own clocks:
  the token's expiry less its fixed lifetime. An envelope captured before it ever
  reached the Hub can therefore be delivered only within those 5 minutes, not for
  the token's full lifetime. The bound is measured: a gateway requests the token
  just before it sends the leg, and over 21 days of preview traffic (171,398
  routed legs) a token was at most 10 seconds old when routed, with 99.9 % of
  tokens within 1 second.

A recipient does not catch a repeat on its own: the Hub mints a fresh
`X-Hub-Assertion` for every forward, so the recipient's one-time-use record does
not repeat, and `VerifyBound` passes the same bytes again. The Hub's record is
what refuses it.

To retry after any non-2xx from `POST /route`, build the leg again:

1. Keep the `correlationId`, or mint a **fresh random** one (§5.1). Both are
   accepted: the Hub never spends an id, only an envelope. The recipient keys
   its own records on the envelope's `correlationId` (a payer gateway files a
   PAS submit's authorization under it), so keep it to land a retried
   submission on the same authorization; a fresh one is a new submission.
2. **Re-seal** the payload (§5.2). Sealed boxes are non-deterministic, so the
   ciphertext — and with it the payload hash — changes on every seal.
3. Request a **fresh token** bound to the `correlationId` and the new payload
   hash (§4.1). Tokens are per-leg by design; there is nothing to reuse.
4. `POST /route` the new envelope, with a fresh holder assertion (§5.1).

A fresh `correlationId` over the original ciphertext, with a fresh token bound to
it, is also a new envelope and is routed.

SDK callers get this for free: `RunEligibility`, `RunPriorAuth`, and the other
originate helpers seal afresh (and mint a fresh `correlationId`) on every call,
so calling the helper again is a new, separate submission.

**Why the guard does not roll back on failure.** The payload-blind Hub cannot
distinguish a legitimate byte-identical resend from an attacker replaying a
captured envelope + assertion — they are the same bytes, and rejecting them is
the point of the guard (§5.1). Nor can the Hub know whether a failed forward
actually reached the recipient (a timeout can fire after delivery). Never
releasing an envelope keeps each one to at most one routed attempt, never two
`routed` records for the same bytes. Its leg is closed by `answered` or
`failed`. When the Hub refuses an answer envelope the recipient returned (it
cannot decode, verify or record it: a `502` marked `X-SHN-Delivered: yes`,
§6.1), it closes the leg `failed`. A `routed` record stands alone only when the
Hub cannot write that closing record either.

An append whose outcome the Hub cannot know may still have been written: the
Audit Plane may have taken a record it did not acknowledge. From the network's
deploy, an append is known not written only when the Audit Plane refused it (a
`4xx` other than `408` and `429`); one that got no answer, timed out or met a
`5xx` or `429` may have been. So one leg can carry:

- `failed` alone, or `routed` and `failed`: the leg's `routed` record may have
  been written when the Hub refused the leg before the forward (the `503`
  marked `X-SHN-Delivered: no`, §6.1), and the Hub closes it `failed` (from the
  network's deploy). Under the request's patients, `failed` alone is a leg
  refused before its forward.
- `answered` and `failed`: the `answered` record may have been written when
  the Hub refused the answer it could not record, or the Hub wrote it and then
  could not return the answer (a `500` marked `X-SHN-Delivered: yes`; closed
  from the network's deploy).

Each close is filed under every patient the leg's records may name (§5.1),
from the network's deploy the answer's own among them. Under a patient only the
answer names, a `failed` record can stand alone: the leg was forwarded, and
that patient's `answered` record was not written after all. A leg's records
reach the chain in the order the Audit Plane took them, which need not be the order the
Hub wrote them in, so read a leg by the set of its records: when it holds a
`failed` record, that is what the requester got, whichever record the chain
holds first.

**A retry is a new exchange.** It gets its own audit trail and its own
processing at the recipient, which may see the same `correlationId` more than
once. Linkage that must survive a retry rides in the payload, not the envelope:
the prior-authorization amend leg, for example, references its pended claim via
`Claim.related` → the original submit's `urn:shn:correlation` (§7b.2), which is
independent of the amend leg's own envelope `correlationId`. A payer gateway
keys a submit's authorization on the envelope `correlationId` — which an SHN
gateway's ingress sets to the Claim's own correlation — so a retry under the
same `correlationId` lands on the same authorization rather than filing a
second one. If a failed
attempt may nonetheless have reached the recipient (a timeout, or a `502`
returned after forwarding), reconcile through the payload's FHIR business
identifiers.

**At an SHN gateway's Da Vinci ingress.** A participant's own system may send an
`X-Correlation-Id` header: it is the call's **trace** value, not the leg's
envelope `correlationId`. Each call's leg is sent under a freshly minted
`correlationId` — or, on a PAS submit or update, the Claim's own identity: its
`urn:shn:correlation`, or else the caller's trace value when that value is one of
the Claim's own identifiers (so an amend naming it in `related` binds) — so a
caller that reuses a trace value, or retries, is never refused for it and never
lands on another request's payer-side record. Every answer carries
`X-Correlation-Id` (on a PAS submit or update, the Claim's own identity when the
leg is sent under it, as above; otherwise the caller's value, else the leg's id) and
`X-SHN-Leg-Id` (the id the leg was sent under, which the gateways' leg log lines
carry).

**How many identifiers a PAS Claim may carry.** At PAS 2.0.1 a Claim carries exactly
one identifier (`profile-claim` and `profile-claim-update`, `Claim.identifier` 1..1); at
PAS 2.1.0 and 2.2.1 it may carry two. A payer echoes the Claim into its answer, so a
Claim with one identifier too many makes the payer's answer non-conformant as well. To
name the Claim's correlation at 2.0.1, either make `urn:shn:correlation` the Claim's one
identifier, in place of any other, or keep the Claim's own identifier and send its value
as `X-Correlation-Id`, which the ingress then takes as the Claim's identity (a value of up
to 64 letters, digits, `.`, `_` and `-`; one outside that shape is ignored). At 2.1.0 and
2.2.1 the `urn:shn:correlation` identifier may also sit beside one other.

**One id end to end.** From shn-gateway v0.58.0, the leg's id finds every
record of the exchange. Each SHN gateway writes one access line for every
exchange it answers, a Da Vinci call from its own participant's system or a
leg from the network, on the provider's side and the payer's, naming the leg's id beside
the caller's own trace value (gateway `CONFIGURATION.md`, "Access lines"). The
Hub's audit records for the leg are found through the hashes those lines carry
(`requestCiphertextHash`, `responseCiphertextHash`), which equal each record's
`payloadBundleHash`; a version 2 record also carries the leg's id as `correlationId` (§2.5.2). A payer's gateway
sends `X-Correlation-Id` with the leg's id on each operation it forwards to the
payer's own system (CRD, DTR, PAS submit, update and inquiry, coverage
eligibility; not the CDS service listing or connectivity probes) when
the id is one token of letters, digits, `.`, `_` or `-`, up to 64 characters.
It is metadata about the request, like the payer's own routing headers: the
message bytes are unchanged, a system that ignores it receives exactly what it
did before, and `PAYER_DAVINCI_BACKEND_HEADERS` may not set it. A payer whose
system validates that header its own way sets
`PAYER_DAVINCI_BACKEND_CORRELATION=off`, and it is not sent.

**The headers a gateway sets on a call to its participant's own system.** A gateway sets a
closed list of request headers on the calls it makes to its participant's own system, for
either role: `Authorization` (its client's credential), `Content-Type` and `Accept`;
`X-Correlation-Id`, the leg's id, as above; `X-SHN-Edited`, naming each registered edit the
network made to the body (§7a.4); `X-SHN-Requester`, below; on a subscribe leg's interaction,
the subscriber's `If-Match` and `Prefer`, as sent; from shn-gateway v1.19.0, on a leg's
forward, the requester's own `Prefer`, as sent, when the requester's gateway framed it and the
forward carries none of a subscriber's own (§6.3, `v1hdr`); on a notification's delivery, the
subscriber's own sealed `channel.header` fields, as it wrote them; and the payer's own backend
headers (`PAYER_DAVINCI_BACKEND_HEADERS`). From shn-gateway v1.18.0 a payer's gateway sets
`X-SHN-Requester` too; the rest of the list is unchanged in that release. From shn-gateway
v1.19.0 the payer's backend headers never carry a header the gateway sets itself:
`X-SHN-Requester`, `X-SHN-Edited`, `If-Match` or `Prefer` configured there is dropped, with a
boot warning naming it, and never sent, and the other names it sets stay refused at boot. No
other header is added, and no requester's `Accept` or `_format` (§6.3).

`X-SHN-Requester` is set on a leg that states its requester: the participant the network
authenticated as the leg's sender, `<participant id>; identifiers="<system>|<value> …"`, with
the identifiers the network's registry attests for it, space-separated (the `identifiers` part
is left out when it attests none). A provider's gateway sets it on the CDex legs a payer sends
(the attachment-request Task, the payer's read of its Task, and its Subscription to the HRex
Task topic). From shn-gateway v1.18.0 a payer's gateway sets it on each call within a
provider's PAS request (the submission, its update, the inquiry, and each interaction of a
Subscription to the PAS topic, the gateway's own read before an update, a delete or a
`$status` included), and from shn-gateway v1.19.0 on each call within a provider's coverage
eligibility request, its DTR questionnaire requests (`$questionnaire-package` and each
`$next-question` round), its DTR client's ValueSet `$expand` and `$log-questionnaire-errors`
report, its documentation submission (`$submit-attachment`) and each hook call of its CRD
request; the read of the payer's CDS service listing, which serves every CRD request,
names no one, and a CDS client JWT the payer's gateway signs is unchanged by it. The gateway
sets it alone, from the envelope's authenticated sender and the registry, and never carries one
from a caller. From shn-gateway v1.18.0, when the network cannot state the sender, nothing is
sent, on these legs and on the CDex legs (on the CRD, eligibility, DTR and documentation
submission legs from shn-gateway v1.19.0): a sender the gateway's registry does not hold when the leg opens
is answered with the gateway's own `500`, its own failure and never a judgment of the request,
recorded as that failure and not as a refusal; and one it holds in a role the leg's row does
not take as its sender's is refused `403` on `authority`, at every conformance level. It is
information only: the body is unchanged, a system that ignores it receives exactly what it did
before, and nothing the network decides rests on it. A system trusts it on its own gateway's client alone.

A gateway's reads of its participant's system of record carry `Accept` and `Authorization`,
and, on a payer's gateway within a provider's PAS request, `X-SHN-Requester` (from shn-gateway
v1.18.0), as within a provider's CRD, eligibility, DTR or documentation submission request (from
shn-gateway v1.19.0). A read's hop to another origin carries no header the gateway sets but `Accept`.

### 6.1b Leg outcomes — what an originator sees

Every origination leg your gateway attempts ends in exactly one of five
outcomes. They are the vocabulary of the gateway's leg metric
(`LegOutcome{outcome, role}`, emitted behind the gateway's `METRICS_SERVICE`
opt-in — the `LegOutcome` metric in the gateway's `STABILITY.md`) and of what your
caller gets back from the route that started the exchange. A leg is
`routed` when it is attempted, then one of the four terminal outcomes follows.

| Outcome | Meaning | What the caller sees |
|---|---|---|
| `routed` | The leg was attempted: recipient resolved, contract line selected, seal → authorize (§4.1) → `POST {hub}/route` under way. Always followed by exactly one terminal outcome. | — |
| `answered` | The counterpart answered and the response envelope verified end-to-end (§6.1 steps 6–8, `VerifyBound` §4.4). A frame-carried **non-2xx answer** is `answered`, not a failure: an application answer (§6.3 — an adjudication denial, a `422` validation reject, a partner payer's real `400`), and since shn-gateway v0.54.0 the counterpart gateway's own failure (§8, "Mechanical vs. application status" — its system unreachable, a record it could not read). The counterpart reports it, so it is not counted in your `LegError`; the counterpart's operators see it, and to the Hub, which cannot see inside the frame, the leg was answered. | The application response; a non-2xx answer is relayed **verbatim** with the recipient's own status, `Content-Type` and body. |
| `denied` | The **Authorization Framework refused the request leg** — `403` from `POST {authz}/authorize` (§4.1: wrong role for the frame, or no consent on `federated-query-submit`). A policy decision, not an error; excluded from the operators' `LegError` alarm. | A `403` whose `error` carries `authorization denied` (a `502` before shn-gateway v0.54.0), from a route with no legitimate denied branch; a flow that has one treats it as a business outcome instead (the UC-05 federated query leaves the prior authorization pended with `consentDenied: true` rather than failing). |
| `unreachable` | The **Hub leg did not complete**: the recipient was not reached, or, for a leg that timed out after your gateway sent it, may have been (the `504` says so): your gateway could not reach `POST {hub}/route`, or (from shn-gateway v1.10.0) was answered there with a redirect (any `3xx`), which it never follows; or the Hub refused the leg — its own verification refusal (§6.1, any `400`/`401`/`403`/`409`, including `401 "unknown sender"` inside the registrar-poll window after you register), the `422` for a leg its recipient does not take or one for another role than the recipient's, or the `502` it returns when the recipient is unknown, cannot be reached, or refuses the forward at its edge, or on a payload-hash mismatch, or the `500` it returns when it cannot encode the envelope it would forward (`encode envelope failed`) or mint its transport assertion (`transport assertion encoding failed`), or the `503` it returns when it cannot reach its replay record (`replay guard unavailable`) or cannot hold a large envelope (`large envelope budget exhausted`, §5), or, from the network's deploy, when it has not read the registrar's feed once since it started (`registry not yet loaded`), or when it cannot write its own audit record while nothing has reached the recipient (`audit append failed`: before the forward, or after a forward that did not reach the recipient; from the network's deploy, and a `502` before), or the `503` it relays when the recipient's gateway states that it refused the leg before acting, because it does not know your gateway yet or has no room for the envelope (`X-SHN-Not-Acted`, §6.1) (each marked `X-SHN-Delivered: no`); or a `4xx` with no `X-SHN-Delivered` marker, which did not come from the Hub (a load balancer in front of it). A recipient that does not frame its answers is refused at its edge in the Hub's eyes, so its `4xx` application answer reads this way too. Also the leg that produced **no answer within your gateway's wait** (the HTTP client timeout it posts to `POST {hub}/route` with — 30 seconds in the published Smart Gateway; the whole Hub → counterpart gateway → counterpart system path shares that budget). From shn-gateway v0.60.0, also a request leg whose **Authorization Framework did not answer**: `POST {authz}/authorize` was refused, reset or closed, or failed some other way, before any response, got no answer within your gateway's HTTP client timeout, or was answered `503` or `504` (the Framework answers neither itself, apart from, from the network's deploy, its `503 registry not yet loaded` before it has read the registrar's feed once (§4.1); otherwise they come from a proxy or load balancer in front of it), or, from shn-gateway v1.10.0, with a redirect (any `3xx`), which your gateway never follows (its access line's `authorizeError` reads `redirect-refused`); from shn-gateway v1.9.0, also a `429`, the Framework limiting your gateway, which is never retried and is answered as §4.1 says. Your gateway tries that call once more, with a fresh holder assertion, only when the first attempt failed with a refused, reset or closed connection before the request was written; after the write the Framework may have decided and recorded its decision, so it is not repeated. From shn-gateway v1.16.0 it also sends the call again when the Framework's own `503 registry not yet loaded` carries `X-SHN-Delivered: no`, the instance's statement that it decided nothing, at most twice, each time on a new connection and with a fresh holder assertion (§4.1); and it sends a leg the Hub refused `503 registry not yet loaded` with `X-SHN-Delivered: no` again the same way, the same sealed envelope with a fresh assertion, since that refusal comes before the Hub reads the envelope, so nothing of the leg was recorded or forwarded. Refused every time, each is answered as before. The leg is not sent to the Hub. | The Hub not reached: a `502` whose `error` is `hub routing failed`; from shn-gateway v1.10.0, so is a redirect (any `3xx`, with or without a `Location`) answered to `POST {hub}/route`, which your gateway never follows, and whose log line names `redirect-refused`. The Hub's refusal, with `error` reading `hub refused the exchange: <the Hub's reason>`: a `409 … replay detected` keeps the Hub's status (and from shn-gateway v1.1.0, so does a `413 … request body too large`, §5); every other Hub `4xx` concerns your gateway's standing with the Hub (its registration, its token, its clock), not the caller's request, and is a `502` — e.g. `502 … stale or future timestamp`, `502 … unknown sender`; the Hub's `422` for a leg the recipient does not take (§6.1) concerns the recipient: from shn-gateway v1.1.0 your caller gets that `422` with the Hub's reason as it stands, `{"error":"the recipient does not take <leg>: …"}`, and so it does for the Hub's `422` for a recipient of another role than the leg's, `{"error":"the recipient cannot take <leg>: it is registered as <role>, and <leg> is answered by <roles>"}` (an OperationOutcome with code `not-supported` and the reason as its `diagnostics` on a FHIR operation route), and before that it is `502 … hub refused the exchange: the recipient does not take <leg>: …`; a Hub `5xx` keeps its status, e.g. `502 … unknown recipient` or `503 … replay guard unavailable`. A recipient gateway that refused the forward at its edge: `502 the recipient's gateway refused the exchange (403)`. Before shn-gateway v0.54.0, every one of these was `502 hub routing failed`. The timed-out leg: a `504` whose `error` reads `no answer on the hub leg within 30s (hub leg timeout)` (the number is the client's own timeout, which your gateway applies as its own deadline on the leg; `hub leg timed out` with no number when your own request deadline ended the wait first; either adds `the recipient may have received this request: check its outcome before resending` when the request had already been sent to the Hub, and from shn-gateway v1.12.0 that `504` also carries `X-SHN-Delivered: unknown` and states it in its body, §6.1; a connection or TLS handshake that gives up before the Hub is reached is not called a timeout and stays the `502`). Retry with a freshly sealed envelope (§6.1a). The Authorization Framework not answering (from shn-gateway v0.60.0): your gateway's own `503`, uncacheable, whose `error` reads `the authorization service could not be reached, so this leg was not sent to the recipient` (before shn-gateway v1.5.0, `… not sent to the payer`) (an OperationOutcome with code `transient` on a FHIR operation route). A Da Vinci ingress call is one leg, so nothing reached the payer and resending it is safe; on a route that sends several legs, the earlier ones may have been sent. Before v0.60.0 it was a `502 authorization failed`, counted `failed`. The recipient's gateway not knowing yours yet (from shn-gateway v0.62.0): your gateway's own `503`, uncacheable, with the relayed `Retry-After`, whose `error` reads `the recipient's gateway has not read this gateway's registration yet and took no action on this leg; resend after <n>s` (an OperationOutcome with code `transient` on a FHIR operation route). A Da Vinci ingress call is one leg, so nothing reached the recipient and resending it after that wait is safe; on a route that sends several legs, the earlier ones may have been answered. Before v0.62.0 the recipient's gateway acted on the leg and then answered `500`, which read as `the recipient may have received this request`. |
| `failed` | Anything else, on **your gateway's** side of the leg: the Authorization Framework erroring (an answer other than `403`, `429`, `503` or `504`, and from shn-gateway v1.10.0 other than a `3xx`, which is `unreachable`, or an answer your gateway cannot read; before shn-gateway v0.60.0 also no answer at all, and before v1.9.0 also a `429`), a seal/encode failure. Also a leg **the recipient's gateway was reached for** whose answer was lost: the Hub marks its `502` with `X-SHN-Delivered` (`yes`: the recipient answered and the Hub could not read, decode, verify or audit the answer; `unknown`: the recipient answered `5xx`, the connection failed after the request was sent, or it did not answer before the forward gave up), a `5xx` with no marker (not from the Hub), a connection to the Hub that failed after your gateway sent the request, or the Hub returned `200` and the answer could not be read or fails your gateway's own verification (not an envelope, `VerifyBound`, correlation match, decrypt, frame decode). Counted in `LegError` with `unreachable`. | A `502` whose `error` names the reason — from shn-gateway v1.17.0, for a leg whose recipient's registered encryption key is not usable, refused before anything is sent, `{"error":"the recipient's registered encryption key is not usable","rule":"authentication"}` (§5.2) and not a seal failure; from shn-gateway v1.9.0, for a request leg's own Framework failure, the class §4.1 lists (`the authorization service failed (answered 500), so this leg was not sent`; before, `authorization failed`), …. A leg the recipient was reached for reads `the recipient received this request and answered, but its answer was lost on the way back (…)` or `… its answer could not be accepted (…)`, or `the recipient may have received this request (…)`: the recipient may have acted on it, so check the request's outcome (for PAS, `$inquire`) before resending. From shn-gateway v1.12.0 each also carries `X-SHN-Delivered` (`yes` when the recipient answered, `unknown` when it may have received the request) and states it in its body: problem details members after `error` on CDS Hooks (`application/json`) and `/scenario` (`application/problem+json`), a `details` coding on a FHIR operation route's OperationOutcome (§6.1); and a Hub `200` that could not be read, was not an envelope or whose answer token failed verification reads `the recipient may have received this request (<reason>)` (`unknown`), not `… its answer could not be accepted (…)`, and so does one naming another sender or correlation; `… could not be accepted (…)` (`yes`) is kept for an answer verified as the recipient's own and then refused (decryption, frame decode, a `204` with a body, another contract line). A `2xx` answer whose frame declares a contract line other than the one the leg routed to (§6.3) is also refused after the recipient answered (from shn-gateway v0.62.0 only when your gateway sets `REQUIRE_SHARED_LINE=true`: by default it is relayed and the difference recorded, §8.6), and from shn-gateway v0.62.0 reads `the recipient received this request and answered, but its answer could not be accepted (response contract version mismatch: frame declares <token>, leg routed <token>); it may have acted on the request: check its outcome before resending`; before v0.62.0 it read only `response contract version mismatch: …`, without that advice, and the same check applied to it. |

Two things are **not** leg outcomes:

- A **refusal before the leg exists** — no registered payer for the member's
  Coverage payor identifier, or no shared contract line and no bridge (§8.6;
  from shn-gateway v0.62.0 only when your gateway sets
  `REQUIRE_SHARED_LINE=true`, since by default such a leg is carried) — is a
  legible `422` and never emits `routed`; nothing reached the Hub.
- The Hub's **audit-record outcome** (§6.1 steps 4 and 7, §6.1a) is the Hub's
  own view of the same exchange and reuses some of these words with the Hub's
  meaning: a leg your gateway reports as `unreachable` is, on the canonical
  chain, either a request record the Hub wrote before failing (`denied` for a
  payload-hash mismatch, `refused` for a leg its recipient does not take (§6.1),
  `unreachable` for an unknown recipient, `routed` +
  `failed` for a forward that did not reach the recipient or a transport
  assertion the Hub could not mint), or no record at all when the Hub refused
  the envelope at verification or as a replay, or could not encode the
  envelope. When the Hub could not write all its `routed` records, each one
  written is closed, `routed` + `failed`, and from the network's deploy so is
  each whose outcome is unknown (`failed` alone if it was not written after
  all, §6.1a); when the Audit Plane refused the leg's own `routed` record, the
  chain holds none of the leg's records. A leg your gateway reports as
  `failed` because the Hub could not accept the recipient's answer
  (`X-SHN-Delivered: yes`: it could not read, decode, verify or record it) is
  `routed` + `failed`, and so is one the recipient may have received
  (`unknown`). A `failed` record closing a refused answer is the request's own
  record with only its outcome, time and record id changed: nothing in it
  comes from the answer.
  The leg's own `routed` record is closed by its `answered` or `failed`
  record, also when your gateway stopped waiting for the Hub, unless an append
  fails (the Hub then answers `audit append failed`, if your gateway is still
  waiting). The chain holds a leg's records in the order the Audit Plane took
  them, so a `failed` record can come first: read a leg by the set of its
  records (§6.1a). An involved patient's paired `answered` record can be missing
  (§5.1, "The Hub enforces").

### 6.1c Requester-side binding record — `POST /requester-binding`

From shn-sdk v1.11.0 the SDK names this record's body (`RequesterBinding`), its route
(`HubRequesterBindingPath`) and its limit. The Hub serves the route once it routes the
`cdex-task-status` leg, a payer's read of the CDex Task it created at a provider, and never
before: an answer on that leg reaches a requester only through such a Hub.

That leg's request names no patient, so the patient is bound from the answer. The
responder's gateway binds it as on every leg, and its answer's token names that binding.
The requester's gateway, from shn-gateway v1.12.0, binds the same patient through its own records and reports that
binding here, after it has delivered the answer, so the Hub records the read under it
beside the responder's.

From the network's deploy, a leg that names no patient on either side (its row's `subject`
is `none`; today `cdex-task-subscribe` and `cdex-task-signal`, from shn-gateway v1.13.0, and `pas-subscription-subscribe` and `pas-subscription-signal`, from shn-gateway v1.16.0) has no such record: its answer discloses no patient to bind, so the
Hub refuses a record for it 403, as for any leg whose patient is not bound from its
answer.

**Request.** `POST {hub}/requester-binding`, with an `X-Holder-Assertion` for the
audience `hub` whose `bh` (`BodyHash`) binds the body, and a JSON body of at most
64 KiB (`MaxRequesterBindingBytes`):

| Member | | Value |
|---|---|---|
| `requestToken` | required | the leg's request token, as the request envelope's `authzToken` carried it |
| `responseToken` | required | the answer's token, as the answer envelope's `authzToken` carried it |
| `binding` | required | `bound` or `unavailable`: whether the requester bound the patient the answer disclosed |
| `involved` | exactly when `bound` | `{"token": …, "involvement": …}`: a token the Authorization Framework minted for the requester's binding, whose subject is that binding and whose involvement, `requester-held` or `requester-derived`, the record repeats |

The record names the answer by what the response token binds, its correlation id and
payload hash, and never the answer's content: no Task id or path reaches the Hub. A patient
appears only as the subject of a Framework-signed token; an `unavailable` record names
none. Why the requester could not bind the patient stays on the requester's own record.
`DecodeRequesterBinding` reads a body as the Hub does: UTF-8, one object, each member
spelled exactly and given once, nothing the table does not name, and no `"involved": null`
for an absent token, then `Validate`, which checks the structure above and nothing more.

**What the Hub checks**, from the tokens alone:
- the assertion's holder is the request token's holder, the requester;
- the request token is for the leg's request operation and names no patient;
- the response token is for the leg's response operation, in its response frame (from
  the network's deploy), has the request token's correlation id, binds this answer, and
  names a patient;
- the involved token, on a `bound` record, is for that same response operation and frame
  and correlation id, is bound to that answer, held by the requester, with a
  requester-side involvement;
- the record is refused once the response token has expired, and the Hub claims each answer
  once for each requester, by its correlation id, its payload hash and the request token's
  holder, until that same expiry: the claim window and the acceptance window are one, and
  neither is widened without the other. The requester is in the claim (from the network's
  deploy) because nothing the Hub holds ties an answer to the holder
  that routed its request: another holder with the answer's token cannot take the
  requester's claim, and its own record is that holder's word;
- the claim is made last, only once every check above has passed, so a record refused for
  any other reason spends no claim and cannot leave the requester's own record a `409`.

**Answers.** Each refusal names the network primitive it rests on:

| Answer | When | Primitive |
|---|---|---|
| `204` | the record is accepted | |
| `400` | the body is not a well-formed record | message integrity |
| `401` | the assertion is missing, or does not verify or bind the body | authentication |
| `403` | a token check above fails | per-leg authority |
| `409` | the answer has a record already | replay |
| `413` | the body is over 64 KiB, so it cannot be read whole | message integrity |
| `503` | the Hub cannot reach its replay store, so it fails closed: the Hub's own fault, not a refusal, stated `outcome` `other` with no `rule` | |
| `503` | from the network's deploy: the Hub instance has not read the registrar's feed once since it started (`registry not yet loaded`, with `Retry-After` and `Connection: close`) | routing |
| `503` | from the network's deploy: the Hub claimed the answer but its audit store could not write the record; the record is not sent again for that answer, since its claim stays spent (the leg is unaffected) | audit |

**What the Hub records**, from the network's deploy: on a `bound` record,
the read's answered record again under the involved token's patient, with its involvement; on an
`unavailable` record, the same record with the outcome `requester-unbound` and no patient, so the
binding reads as unknown, never as empty. Each is a version 2 record, since neither has a
version 1 form. A binding equal to the responder's patient adds nothing: the read is recorded
under that patient already, and the record is accepted.

**Sending it.** A requester's gateway, from shn-gateway v1.12.0, sends the record once, and
sends it again only once, only when the Hub states it never took it, so the Hub's `409` stays
strict. On its own exchange it keeps three outcomes apart: accepted (a `204`), refused (any
other answer, with its status), and unknown (sent, with no answer, as on a transport error or
a timeout, once any byte of the record was written). Unknown is not empty: a record whose
`204` was lost is never read as not reported. Which `503` is final is decided by the
answer's `X-SHN-Delivered` header, never by its text. A `503` carrying `X-SHN-Delivered: no`
is the Hub's statement that it never took the record; of this route's answers only its
`503 registry not yet loaded` carries it (from the network's deploy), since an instance that
has not read the registrar's feed reads none of the record. From shn-gateway v1.12.0 the
gateway sends that record again once, the same request byte for byte, after the answer's
`Retry-After` bounded to 1 to 3 seconds (1 second when it is absent or not a whole number of
seconds), and only when the wait and another send fit inside the report's 10-second bound;
otherwise the `503` is final. A second refusal is final, whatever it is. Every other `503` is
final, since the record may have been taken: the Hub's `503` when it cannot reach its replay
store, and its `503` when its audit store cannot write the record, after its claim on the
answer is spent (from the network's deploy), carry no `X-SHN-Delivered` header, and neither
does a `503` from in front of the Hub, such as a load balancer's own. A final `503` ends that
answer's binding: the gateway records it as refused, with the `503`, never as absent, and the
leg and its answer are unaffected. A record whose second send was begun says so on the
gateway's own record (`resent`), with that send's outcome. When nothing reached
the Hub, the gateway records `not-sent` with why: `authorization-failed` (no involved token
was minted: the Authorization Framework could not be reached, or answered without stating a
refusal, as a bare `5xx` or a `429`), `hub-unreachable` (the connection to the Hub failed
before any byte of the record was written) or `record-unbuildable`. A refusal the Framework
states for the involved token (a `403`, a `502` naming its rule, or an earlier deploy's
`400`) is recorded refused, by the Framework, with its status, and nothing is sent. A report
that ends abnormally is recorded `other`. None of these is read as accepted or as not
reported.

### 6.2 Holder inbound surface — receive a routed leg

A holder that acts as a **responder** (payer, facility, PHG, and from shn-gateway v1.5.0 a
provider that takes the payer's attachment request) must serve:

```
POST {holder}/substrate/inbound
Content-Type: application/json

<JSON-encoded Envelope>
```

The endpoint must:

1. Decode the envelope. A leg whose row (§4.3) names another role than yours for its
   recipient is not yours to answer: the Hub routes it to no holder of your role.
   From shn-gateway v1.5.0, a Smart Gateway that receives one anyway refuses it
   before step 2, at every conformance level, with `422 {"error":"this gateway
   cannot take <leg>: it is a <role> gateway, and <leg> is answered by <roles>"}`,
   recorded as `routing`.
2. Verify the authz token using `VerifyBound` with the expected response `frame`,
   the response `operation` (see §4.3), and the known `correlationId` for this
   exchange; from shn-sdk v1.16.0, with `VerifyBoundWant` and the subject the
   leg's row expects (§4.4). Then look up the request's `sender` in your registry: your response
   is sealed to the sender's registered key (step 8 or 9), so a sender you cannot
   find cannot be answered. Resolve it before acting on the leg. From shn-gateway
   v0.62.0, a Smart Gateway that does not find it re-reads the registrar feed once (one read shared by
   concurrent legs, bounded to 2 seconds), and if the sender is still unknown
   refuses the leg, before step 3, with `503 {"error":"requester not yet in this
   gateway's registry"}` (uncacheable), `Retry-After: 3` and `X-SHN-Not-Acted:
   requester-unknown`. The header states that you took no action on the leg; only
   this refusal and the refusal of an envelope you have no room for (below) may
   carry it, and the Smart Gateway removes it from every other answer. The refusal
   is the same at every conformance level.
3. Decrypt the ciphertext with the holder's own `EncPub`/`EncPriv` key pair.
4. Process the FHIR payload (validate, apply business logic).
5. Build the response payload — your application's real answer, whether that is a
   success body or a non-2xx application answer (an adjudication denial, a 422
   validation reject, and so on).
6. Construct a response `Metadata` with:
   - `sender` set to **your** holder ID
   - `recipient` set to the request envelope's `sender`
   - `transactionType` set to the **same** `transactionType` as the request (from
     shn-gateway v1.0.0 the gateway answers under the leg's prefixed name instead, which
     the Hub reads as the same leg; either name is accepted)
   - `authorityFrame` set to the response frame (e.g. `"payer-coverage"`)
   - `authzToken` set to a JSON-encoded token minted for the **response** operation
   - `correlationId` set to the **same** `correlationId` as the request
   - `timestamp` set to current UTC in RFC 3339
7. Look up whether the **requester** (the request envelope's `sender`) advertises
   message-frame support in the registry (§6.3). This decides, per exchange, whether
   step 8 or step 9 applies — there is no configuration flag.
8. **If the requester is frame-capable:** encode the response payload as a
   **message frame v1** (§6.3) — carrying its real status (2xx or not) and an
   allowlisted `Content-Type` — then seal the frame bytes to the **original
   sender's** `EncPub`. Both success and application-failure answers travel this way
   and are returned **200 to the Hub**; the Hub's own response code stops meaning
   anything about the application outcome.
9. **If the requester is not frame-capable (legacy):** seal the bare response
   payload to the **original sender's** `EncPub`, unchanged from the pre-message-frame
   contract — implicit `200` on success; a non-2xx application answer is not carried
   in the envelope at all and instead surfaces to the Hub as a genuine non-2xx. The
   Hub answers the requester with its failed forward, which names your status but
   never your body (§6.1): `502 forward to recipient failed: the recipient refused it
   (<status>)` for a `4xx`, `502 forward to recipient failed: the recipient answered
   <status>` for a `5xx`. An SHN gateway on the requester's side reports the first to
   its caller as `502 the recipient's gateway refused the exchange (<status>)` and
   the second as `502 the recipient may have received this request (…): check its
   outcome before resending` (§6.1b), from shn-gateway v1.12.0 marked
   `X-SHN-Delivered: unknown` (§6.1).
10. Return the response envelope as the HTTP response body — `200 OK,
    Content-Type: application/json` for a frame-capable exchange (step 8); the
    payload's own status for a legacy exchange (step 9).

The Hub verifies this response envelope before writing the `"answered"` audit
record and returning it to the originator. A mis-constructed response causes the
Hub to return 502 to the originator.

**Originator-only participants** (those that only send, never receive) do not need
to serve this endpoint. A responder/inbound surface is available today via the public SDK (`shnsdk.Responder` — see `PREVIEW.md` §3c); originator-only participants do not need to serve this endpoint.

### 6.2a Inbound transport authentication (`X-Hub-Assertion`)

Every Hub forward to `/substrate/inbound` carries an **`X-Hub-Assertion`** header.
It has the same assertion shape as `X-Holder-Assertion` (§3) but is signed by the
Hub's own transport key — it authenticates the **channel** (the caller is the Hub),
not the envelope authority.

**Header shape:**

```
X-Hub-Assertion: base64(json(assertion))
```

where the assertion JSON is identical to the `Assertion` struct in §3.1, with:

| Field | Value |
|---|---|
| `holderId` | `"hub"` (issuer pin — MUST equal this string) |
| `audience` | Your holder ID (the `recipient` in the envelope `Metadata`) |
| `issuedAt` / `expiry` | UTC timestamps; TTL is 2 minutes |
| `jti` | A single-use, per-forward unique identifier |
| `sig` | Ed25519 signature by the Hub's transport key |

**Verification key.** Fetch from the discovery descriptor's `hubTransportKeyURL`:

```
GET {hubTransportKeyURL}     →     {"pubkey": "<base64 ed25519>"}
```

e.g. `GET https://hub.<apex>/transport-key`. Load this key at startup; do not
re-fetch per request.

**A conformant responder MUST, BEFORE processing the envelope:**

1. Decode and parse the `X-Hub-Assertion` header.
2. Assert `holderId == "hub"` (issuer pin — cheap fast-fail before crypto).
3. Verify the Ed25519 signature against the Hub transport key.
4. Assert `audience` equals **your** holder ID.
5. Assert `expiry` is in the future and `issuedAt` is not in the future beyond
   the 5-minute clock-skew allowance (same bounds as §3.1).
6. Assert the `jti` has not been seen before (one-time-use). Retain seen `jti`
   values for at least the maximum assertion lifetime (1 hour —
   `MaxAssertionTTL`), not merely the 2-minute TTL: the network's own guard
   retains for the full hour.

> **Go participants:** `shnsdk.Responder` implements this full verification pipeline —
> steps 1–6 above, plus authz token `VerifyBound`, decryption, adjudication, and the
> sealed-and-authorized response — in one call to `NewResponder` + `Handler()`. See
> `docs/PREVIEW.md` §3c for the quickstart.

On any failure, reject the request with:

```
403 {"error":"missing or invalid hub assertion"}
```

This is the stable error string — do not vary it. The one exception is a
responder that cannot consult its own one-time-use record (step 6) — for a
Smart Gateway whose replicas share that record through a database, the database
did not answer: that is not a failed assertion, and the Smart Gateway answers
`503 {"error":"one-time-use record unavailable"}` (uncacheable) instead of
accusing the Hub. The Hub does not retry it: like any non-2xx at your edge it
becomes the Hub's failed forward (`forward to recipient failed: the recipient
answered 503`, §6.1).

**Rejection table (inbound):**

| Condition | Status | Body |
|---|---|---|
| `X-Hub-Assertion` header absent | 403 | `{"error":"missing or invalid hub assertion"}` |
| Signature invalid or key mismatch | 403 | `{"error":"missing or invalid hub assertion"}` |
| `holderId != "hub"` | 403 | `{"error":"missing or invalid hub assertion"}` |
| `audience` does not match this holder's ID | 403 | `{"error":"missing or invalid hub assertion"}` |
| Assertion expired or future-dated beyond skew | 403 | `{"error":"missing or invalid hub assertion"}` |
| `jti` already seen (replay) | 403 | `{"error":"missing or invalid hub assertion"}` |
| One-time-use record cannot be consulted (Smart Gateway) | 503 | `{"error":"one-time-use record unavailable"}` |
| Sender not in this gateway's registry after one re-read (Smart Gateway, from shn-gateway v0.62.0; checked after `VerifyBound`, §6.2 step 2) | 503 | `{"error":"requester not yet in this gateway's registry"}`, with `Retry-After` and `X-SHN-Not-Acted: requester-unknown` |
| No room for an envelope over 8 MiB (Smart Gateway, from shn-gateway v1.1.0; a stated length before the body is read, none once it passes 8 MiB) | 503 | `{"error":"large envelope refused: this gateway holds as many as it can"}`, with `Retry-After` and `X-SHN-Not-Acted: at-capacity` |

**Channel vs. authority.** The transport assertion authenticates the **channel**
(the caller is the Hub); the bound `authzToken` inside the envelope remains the
**authority** check (§4.4). Both are required; neither substitutes for the
other. Verify the hub assertion first, then proceed to `VerifyBound` (from shn-sdk v1.16.0,
`VerifyBoundWant`).

**Compatibility note.** A responder built before this header existed simply receives
one extra header — ignoring it is safe for continuity, but verifying it is
**required for conformance** from this protocol version on. The header has no off
state: the Hub sends it on every forward unconditionally.

### 6.3 Message frame v1

A **message frame** is how a frame-capable responder carries its real application
answer — status, an allowlisted header, and body — as the sealed payload of a
response leg (§6.2 steps 7–10). It is unrelated to the `authorityFrame` field on
`Metadata` (§5.1, §4.3); this section always says "message frame" in full to keep
the two apart.

**Negotiation.** Message framing is decided **per exchange from the registry**,
never from a per-message flag or a sniff of the bytes:

- A **responder** frames its answer iff the **requester's** registry entry
  advertises `"v1"` in its `messageFrames` capability list.
- An **originator** decodes any payload bearing the frame magic; the recipient's
  advertised `"v1"` governs only expectation and observability (the stale-feed
  downgrade log below), not the decode decision. Decoding on the magic byte,
  rather than on the advertised capability, also covers the inverse stale window,
  where a responder correctly frames to a v1-advertising requester while the
  originator's view of the recipient is still pre-upgrade (during re-registration
  or a rolling deploy, say); the same magic-byte collision argument makes this
  safe.
- The capability is **self-declared by the library, not hand-configured**: an
  SDK-based (or gateway) participant on a codec-capable build stamps `"v1"` into
  its own registry entry automatically at registration, and again on key
  rotation. An older, already-registered participant simply has no `"v1"` entry
  and stays on the legacy contract until it re-registers from an upgraded build.
  There is nothing for an operator to turn on.

**Stale-feed fallback.** Registry propagation is eventually consistent — an
originator can briefly still see a responder's pre-upgrade entry. If the
originator expects a frame (per the rule above) but the decrypted payload does
not begin with the frame's magic byte, it treats the payload as bare legacy
instead of rejecting it, and logs the downgrade as an observable event. This is
safe, not a sniff: the magic byte (`0x00`) can never be the first byte of any
bare payload this protocol carries (FHIR JSON, and every other text format in
use, both start with a printable byte), so a bare payload can never be
misidentified as a frame, or vice versa.

**Wire layout.** The frame is the entire sealed response payload (i.e., it is
what `Open` in §5.2 decrypts to, in place of the bare FHIR bytes):

```
byte 0        magic       0x00
byte 1        version     0x01
bytes 2..5    header-len  big-endian uint32 (H), capped at 64 KiB
bytes 6..6+H  header      JSON, schema below
rest          body        raw bytes — no additional encoding
```

**Header schema.** Every current transaction type on this protocol is HTTP-family:

```json
{
  "status": 200,
  "headers": {
    "Content-Type": "application/fhir+json",
    "contractVersion": "pa.pas@2.0"
  }
}
```

- `status` — the application's real HTTP status, `100`–`599`. Both 2xx and
  non-2xx answers are framed identically; there is no separate error shape.
  From shn-gateway v0.57.0 a participant's non-2xx answer is carried exactly as
  its system gave it: an empty body stays empty, with the media type the system
  stated, or none. Earlier releases wrote `{"error":"<leg>: recipient answered
  <status> with no error detail"}` in place of an empty body. From shn-gateway
  v0.57.0 a success frame likewise states the media type of the participant's
  answer it carries, on every leg (a payer's CDS Hooks answer may be
  `text/json`, a PAS answer `application/json`); an answer the gateway built
  itself, or one that states none, is `application/fhir+json`, the type every
  success frame stated before. From shn-gateway v0.63.0 a success frame states
  the 2xx status the participant's system answered with (a FAIS eligibility
  answer may be `201 Created`), and the requesting gateway writes the answer to
  its own participant's system with that status, on every Da Vinci ingress
  route. An answer the gateway built itself, a success frame from an earlier
  payer gateway, and an unframed answer are `200`. A frame stating `204` carries
  no body; one that carries a body is not read (`502`, recorded as `integrity`).
  From shn-gateway v1.3.0 it also states that answer's `ETag`, `Last-Modified` and
  `Retry-After`, and the requesting gateway writes them to its own participant's
  system as sent, on every Da Vinci ingress route: a value is never judged as a
  validator or a date. A value a frame cannot carry exactly is left out and recorded,
  and so are an answer's headers when, with them, it would leave less than 64 KiB under
  the network's limit for its authorization: such a header never costs an answer, and
  the answer is authorized once. An answer the gateway built states none; a participant's own
  non-2xx answer states none before shn-gateway v1.18.0 and, from it, states them as a 2xx does. A registered
  edit of an answer drops its `ETag`, under that edit's own disclosure, since it named
  the participant's bytes. So does a gateway whose transport decoded a gzip answer, for a
  strong `ETag`, since it named the coded bytes. The network's limit on an answer also
  covers its frame header: an answer whose own `Content-Type` is over the header limit
  cannot be carried at all, and is refused `502 {"error":"response body too large"}`,
  recorded as `routing`, and delivered `yes` (§6.2). A header an HTTP reader cannot parse
  is a different failure: it ends the read before a gateway sees the answer.
  From shn-gateway v1.10.0 the requesting gateway writes the media type a success
  frame states to its own participant's system, whatever it is, on the DTR, PAS,
  CDex, coverage eligibility and federated query routes, as a direct client would
  see it; a frame that states none, or a type no header can carry (it does not
  parse as a media type, is over 256 bytes or holds a control character), is
  written `application/fhir+json`. Earlier releases wrote a DTR or PAS answer
  `application/fhir+json` whatever the frame stated, and the others
  `application/fhir+json` unless the frame stated `application/json` or
  `application/fhir+json`. A CDS Hooks answer's type is written as §7a.4 says.
  A frame never carries an answer's `Location`: it names an address in the
  answering participant's own system, which the requester's system cannot reach
  through the network. From shn-gateway v1.19.0 a payer's gateway relaying its
  system's `2xx` answer to a CDS Hooks request, a DTR operation, a PAS
  submission, update or inquiry, a coverage eligibility request or a CDex
  attachment submission removes the `Location` as registered edit E-24
  (`answer-location-remove`) and names the edit in its own exchange record; the
  body and its `ETag` are unchanged, and an answer that states no `Location` is
  relayed exactly. Earlier releases left it out without a record. A CDex Task's
  `Location` is E-16's, stated as its tail (`taskLocation`, below), and a
  Subscription's is E-23's. On a notification delivery's answer and a CDex
  Task read's answer it is still left out without a record.
- `headers` — an **allowlist**: `Content-Type`, `contractVersion` (version-matched
  routing, §8.6), for framed DTR operations `operation` (request frames only,
  below), from shn-sdk v1.3.0 `ETag`, `Last-Modified` and `Retry-After`, which
  describe an answer (a producer frames them for a 2xx answer, and from shn-gateway
  v1.18.0 a gateway frames them for its participant's own non-2xx answer too), and from shn-sdk
  v1.8.0 a framed DTR operation's address headers, `operationSubpath`,
  `operationBase` and `operationAddressTags` (below), and from shn-sdk v1.11.0 a
  payer's CDex Task headers, `readPath` and `taskLocation` (below), and
  `cdsService`, the recipient's own CDS service a CDS Hooks request is for
  (request frames only, below), and from shn-sdk v1.12.0 a topic
  Subscription's headers, `subscriptionEndpoint`, `subscriptionChannel`,
  `statedBase`, `subscriptionRequest` and `subscriptionLocation`, and `If-Match` on a
  subscribe leg's update or delete (below), and from shn-sdk v1.17.0 `Prefer`, a subscribe
  leg's return preference (below), and from shn-sdk v1.20.0 `Accept` and `format`, a
  request's preferences, and `edited`, an answer's edit signal, and from shn-sdk v1.21.0
  `refusal`, a Smart Gateway's own refusal's rule on an answer (below). A frame does not
  judge such a value as a validator or a date. Both encoders refuse a header segment
  over 64 KiB, the most `DecodeHTTPFrame` reads, as `ErrFrameHeaderTooLarge`.
  `FrameCarriesHeaderValue` says whether a frame's encoding keeps a value exactly: an
  HTTP field value, in valid UTF-8 since the header segment is JSON.
  `EncodeHTTPFrameHeaders` refuses a value of one of those three, of the address
  headers, of the CDex Task headers, or (from shn-sdk v1.11.0) of `cdsService`, or (from shn-sdk v1.12.0) of a topic Subscription's headers or `If-Match`, or (from shn-sdk v1.17.0) of `Prefer`, or (from shn-sdk v1.20.0) of `Accept`, `format` or `edited`, or (from shn-sdk v1.21.0) of `refusal`, that it would change, as `ErrFrameHeaderValue`. A decoder keeps a value as it came, so a consumer that writes
  one on checks it first.
  No other header (hop-by-hop, cookie, or otherwise) is ever carried inside a
  frame. A header name is case-insensitive (RFC 9110 section 5.1): from shn-sdk
  v1.3.0 `EncodeHTTPFrameHeaders` takes an allowlisted name in any case (`ETag`,
  Go's `Etag`, `etag`), and a frame carries it under the spelling listed here, the
  one spelling on the wire; `DecodeHTTPFrame` reads one in any case and returns it
  under that spelling. Only ASCII letters fold. One header given twice, under one
  spelling or two, is `ErrFrameHeaderDuplicate`: the encoder refuses it, and a
  frame carrying it twice with different values is not read, since it cannot say
  which it means, a failure of the frame's integrity. The same value twice is that
  value. Earlier releases matched the exact spelling, so `Contractversion` or
  `content-type` was refused at encode and dropped at decode.
- `Content-Type` on a **request** frame — the media type of the body. An SHN
  gateway frames the body's own media type (`application/json` for a CDS Hooks
  request, `application/fhir+json` for a FHIR one) and, on a framed DTR
  operation, the FHIR JSON media type the participant's own system declared
  (`application/fhir+json` or `application/json`, with its parameters such as
  `fhirVersion`). From shn-gateway v1.19.0 a PAS submit, update or inquiry
  request carried from a participant's own system through its Da Vinci ingress
  is framed the same way, with the FHIR JSON media type that system declared,
  and one that declares neither type is framed `application/fhir+json`; earlier
  releases framed every PAS request `application/fhir+json`. One the gateway
  built, a module ingress client's among them, is framed `application/fhir+json`. A payer gateway sends
  its own system each request with that leg's media type as `Content-Type` and
  `Accept` —
  `application/json` for CDS Hooks, `application/fhir+json` for the FHIR
  operations, or the declared FHIR media type a DTR or PAS request frame
  carried (every published payer's gateway that accepts request frames, as each
  does by default, sends it on PAS too) — as
  a direct client would, never the requester's own (`v1hdr`, below). On a CDS Hooks leg the frame's `Content-Type` is not
  used: earlier releases stamp `application/fhir+json` on every request frame.
- `contractVersion` — the full `<contract>@<line>` token (e.g. `pa.pas@2.0`) of
  the exchange-contract line the response body was **built at** — content-
  descriptive, like `Content-Type`, not a negotiation echo. Present only on
  contract-mapped legs (§8.6); a version-neutral leg's frame omits it, same as
  every other legacy answer. **Stamped** on every framed **success** (2xx)
  answer by SHN gateways since **v0.37.0**, and — published-SDK stamp parity —
  by an SDK-based `Responder` that opts in
  (`ResponderConfig.StampContractVersion`) as of **v0.38.0** of this library.
  **Verified** against the contract line the leg actually routed to (§8.6) by
  SHN gateways since **v0.37.0**, and — the same v0.38.0 parity — by the
  published SDK's own originators (`RunEligibility`, `RunPriorAuth`; the
  package-private `unframeAnswer`'s `expectedToken` check, verbatim-mirroring
  the gateway's verify) as of **v0.38.0**; disagreement is rejected before the
  body reaches any parser, either way. From shn-gateway v0.62.0 the gateway
  rejects it only when its participant sets `REQUIRE_SHARED_LINE=true`; by
  default it relays the answer, as the two participants would see it directly,
  and records the difference (§8.6). The published SDK's originators still
  reject it. An **absent** stamp is always tolerated
  (a pre-version responder, or a responder build that does not opt into
  stamping), exactly like an absent frame is tolerated today. A non-2xx frame
  is never stamped: its body is relayed verbatim and never parsed as contract
  content.

**Decoding is strict.** A decoder rejects (rather than silently degrading) on: an
unknown version byte, a header length that overruns the payload or the 64 KiB
cap, a non-JSON or malformed header, or an out-of-range `status`. Each of these
is a distinct error message from `shnsdk.DecodeHTTPFrame`; it does not yet export
a typed error for each. A
header field outside the allowlist is **not** a reject: the reference decoder silently drops it and returns success
(SHN gateways only ever emit the allowlisted headers, `Content-Type`, on
contract-mapped legs `contractVersion` (§8.6), on a framed DTR operation
`operation`, and from shn-gateway v1.3.0 on a participant's 2xx answer `ETag`,
`Last-Modified` and `Retry-After`, and from shn-gateway v1.18.0 on its non-2xx answer too,
so this rarely fires in practice). Because an unknown header is
dropped rather than refused, a receiver built before a header was allowlisted
never sees it: a new header that changes how the body is read is therefore
sent only to a receiver that declares the matching capability (see
`v1op` below).

**Mechanical vs. application status — the rule that replaced
`RESPONDER_RELAY_ERRORS`.** A responder returns a non-2xx status **to the Hub**
only for a genuine exchange-machinery failure at its own edge — a bad hop
assertion, an envelope that fails to decode, a token that fails verification, a
replay, an unknown `transactionType`, or a failure building the response leg
itself (seal/authorize/encode). Everything the application produced — an
adjudication denial, a partner payer's real `400`, a `422` validation reject —
is an application **answer**, not a machinery failure, and (for a frame-capable
exchange) travels inside the frame with **200 to the Hub**. So is any `4xx` the
responding gateway itself writes about the request once the leg is authenticated
— a member it does not hold when it requires known members (`400 unknown member`), a request it cannot read, no
order to decide on, a federated query or patient-authored DTR request whose patient cannot be
matched to the token's (`403`), a consent it
cannot confirm, an ingress validation failure at enforcement `strict` (`422
ingress validation failed`) — those are its verdict, not its machinery, and
travel the same way, as does any `4xx` it writes about its own participant's
answer after that system answered (an answer that repeats a member name, and at
`strict` a PAS response whose patient linkage is inconsistent or that names
another patient, a questionnaire package carrying a subject, or an answer that
fails validation). Since shn-gateway v0.54.0 so does its own failure once the leg
is authenticated (`5xx`): its participant's system that could not be reached
(`502 the payer's system could not be reached`) or that received the request and
gave no answer it could carry (`502 the payer's system received this request but
gave no answer this gateway could carry; it may have acted on it: check its
outcome before resending`), a system-of-record read that failed (`502`, or `503`
while that system is unavailable), a validator it cannot reach, and, from
shn-gateway v0.59.0, a system that did not answer within that gateway's deadline
for it (`504`, with the same advice when the request was sent, or `504 the payer's
system could not be reached in time`) or a deadline that gateway's own work used
up before it could ask its system (`504 the payer's gateway ran out of time before
it could send this request to the payer's system; the payer's system did not
receive it`). From shn-gateway v0.62.0 that gateway's own failure (before,
`500 responder failed`) is a `500` that says whether it had forwarded the request
to its system. It reads `the <role>'s gateway failed after forwarding this request
to the <role>'s system, which may have acted on it: check its outcome before
resending` once the gateway's built-in forward has sent the request, and `the
<role>'s gateway failed before forwarding this request to the <role>'s system`
when its record shows that forward started on a leg that reaches the system only
through it, and had not sent the request. Otherwise it reads `the <role>'s gateway
failed, and whether the <role>'s system received this request is not known: check
its outcome before resending`: as when a responder the participant plugs in
answers the leg (it may call its system itself) and nothing went out through the
built-in forward, and when the payer gateway's coverage-eligibility forward fails
before it sends. `<role>` names the recipient (`payer` for a payer, `provider` for
a provider; before shn-gateway v1.5.0, `payer` on every leg).
(A record it cannot write after its payer answered withholds
nothing: the answer is relayed, §7b.2.) The requester reads that gateway's status and message.
From shn-gateway v1.10.0 the body of each such refusal takes the leg's answer envelope (§4.3): on a
leg whose client reaches it through a FHIR operation, an `OperationOutcome`
(`application/fhir+json`) whose first issue is the refusal (severity `error`, a code from its
status, the message as its `diagnostics`), followed by one `invalid` issue for each validator issue
a refusal echoes; on the CDS Hooks legs and `patient-dtr`, `{"error": …}` (`application/json`), as
before. The requester's gateway relays it as it arrived, so a FHIR client reads the counterpart's
refusal as it reads its own gateway's. Earlier releases write `{"error": …}` on every leg. On a PAS
submit or update, any refusal the gateway makes after its payer's system answered
(a failure of its own, or its refusal of the payer's answer) adds `the payer's
system received and answered this request: check its outcome before resending`. Only the pre-handler checks
above and a failure building the response leg itself stay bare, and the Hub
reports those as a failed forward that names the recipient's status (§6.1).
From shn-gateway v0.62.0 one more pre-handler check stays bare: once the token
verifies, a requester the gateway's registry does not hold yet is refused `503`
with `X-SHN-Not-Acted: requester-unknown` before any handler runs, and the Hub
relays that as a `503` not delivered rather than a failed forward (§6.1).
From shn-sdk v0.59.0, `shnsdk.Responder` applies this rule to its own
refusals: once it has verified the leg and decrypted its payload, a request
frame it cannot decode (`400 request frame decode failed`) and a PAS submit or
update carrying a clinician-sourced or patient-reported answer without its
attestation (`403`, naming the item) are its answer, framed like its
`Adjudicator`'s errors, where earlier releases wrote them bare. The attestation
refusal is byte for byte the one a payer gateway frames. The Responder's
refusals before that point (the Hub assertion, the envelope and its metadata,
the token, decryption) and a response leg it cannot build stay bare.

**Legacy peers see no change.** An exchange where either side is not
frame-capable is byte-identical to the protocol's original, pre-message-frame
contract: bare FHIR payload on the wire, implicit `200` on success, and a
non-2xx application answer reaching the requester as the Hub's failed forward,
which names the recipient's status but never its body (§6.1). There is no environment variable
governing this — a prior, now-removed release-specific mechanism
(`RESPONDER_RELAY_ERRORS`, a JSON wrapper) covered the same problem for a single
release before message-frame negotiation replaced it; see the gateway's
`docs/CONFIGURATION.md`.

**Request frames (`requestFrames`).** The same v1
codec above also frames the **request** leg of a contract-mapped exchange
(`pa.crd` / `pa.dtr` / `pa.pas`, §8.6): an originator wraps the request payload
in a v1 frame carrying the `contractVersion` it built the request at (the line
it is routing the leg to, §8.6) — same wire layout and header schema as the
response direction, with the frame's `status` field inert on a request (a
`200` filler; no receiver reads it). This is a capability distinct from
`messageFrames` — a **separate** registry list, so the request and response
directions negotiate, and can be rolled out, independently:

- An originator frames a request iff the **recipient's** registry entry
  advertises `"v1"` in its `requestFrames` capability list — a peer that never
  declares it keeps receiving a byte-identical bare request, the same
  one-recipient-at-a-time gate `messageFrames` uses for the response direction.
- **Receiver obligation.** A holder that declares `requestFrames` MUST accept
  **both** a framed and a bare inbound request — declaring the capability
  commits only to being *able* to decode a frame when one arrives, never to
  requiring one. The reference decoder is the same `shnsdk.DecodeHTTPFrame`
  §6.3 already documents, applied to the request payload (keyed on the frame
  magic byte, exactly like the response direction) before the request is
  dispatched to application logic. This SDK's `Responder` self-declares
  `requestFrames` automatically at registration (`SupportedRequestFrames` —
  on by default for every SDK-library registrant, the `messageFrames`
  precedent) and decodes accordingly; a partner implementing its own receiver
  from scratch must do the same — call `DecodeHTTPFrame` (or an equivalent
  decoder) on any inbound payload beginning with the frame magic, and fall
  through to bare parsing otherwise.
- A framed request carrying **no** `contractVersion` claim is treated exactly
  like a bare request (the frames-without-versions case — absence is always
  tolerated, the same precedent as the response direction).
- `coverage-eligibility` is version-neutral (no contract-version token exists
  for it, §8.6) and is therefore never framed, regardless of what either side
  declares.

**Framed DTR operations (`operation`, capability `v1op`).** A
`dtr-questionnaire-fetch` request frame may name the Da Vinci DTR operation
whose own input is the frame body:

| `operation` | Body |
|---|---|
| `questionnaire-package` | the `$questionnaire-package` input `Parameters` (profile `dtr-qpackage-input-parameters`), exactly as the requester built or received it: every `coverage`, `order`, `questionnaire` canonical (a `\|version` kept), `context` and other parameter |
| `next-question` | the SDC `$next-question` input: a bare `QuestionnaireResponse`, or a `Parameters` carrying it in one parameter named `questionnaire-response` (SDC 3.0.0, which DTR 2.0.1 uses, and DTR 2.2.0); from shn-gateway v1.18.0 and shn-sdk v1.19.0, also one named `in` or `questionnaire-response-in` (DTR 2.1.0) |

- **Next-question names.** A Smart Gateway from shn-gateway v1.18.0 and
  `shnsdk.Responder` from shn-sdk v1.19.0 read an adaptive round under any of
  the names above, whatever the round's line, and a Smart Gateway reads the
  payer's answer as a bare `QuestionnaireResponse` or in one parameter named
  `out` or `questionnaire-response-out` (DTR 2.1.0), `return` (SDC 3.0.0 and
  DTR 2.2.0) or `questionnaire-response` (the name the Da Vinci reference
  payer answers under). A pair on different lines is carried as sent: whether
  a name fits the line is the validator's judgement, at the participant's own
  level. A round or an answer that carries its `QuestionnaireResponse` in more
  than one of these parameters can be read two ways, and is refused at every
  level on message integrity: `400` for a round, `502` for an answer. Earlier
  releases read only `questionnaire-response`: they refused a round under
  another name `400` on authority, and judged an answer under another name, or
  a bare one, as an answer they could not read (`answer.shape`), so its
  patient was never compared.
- **Capability.** A holder that accepts framed DTR operations declares the
  token `"v1op"` in its `requestFrames` list (it satisfies the registrar's
  `^[a-z0-9]{1,16}$` token rule). `"v1op"` is separate from `"v1"`: a holder
  that declares only `"v1"` accepts request frames but not the `operation`
  header. Declaring `"v1op"` also declares that the holder accepts request
  frames for `dtr-questionnaire-fetch`: a requester frames the operation to a
  `"v1op"` peer whether or not that peer also lists `"v1"`. The other
  transaction types are framed only to a peer that lists `"v1"`.
- **Refuse unless declared.** A receiver that does not know the `operation`
  header drops it silently (above) and would read the body as the older
  questionnaire request. A requester therefore sends a framed DTR operation
  **only** to a recipient whose registry entry declares `"v1op"`, and
  otherwise refuses before sending:
  `payer gateway does not support framed DTR operations (upgrade required)`
  (this SDK: `ErrFramedDTRUnsupported`). The frame also carries
  `contractVersion` as usual.
- **Receiver obligation.** A holder that declares `"v1op"` dispatches a
  `dtr-questionnaire-fetch` request on its `operation` header. The Smart
  Gateway, as a payer, refuses a `dtr-questionnaire-fetch` request that names
  no operation — the older questionnaire request (a JSON object with
  `canonical` and optional `coverage`), framed without `operation` or bare —
  with `400 questionnaire request names no operation: …`, before its payer's
  system sees it: such a request is not the requester's own operation input,
  and the package request the gateway used to rebuild from it carried only
  the canonical and a coverage. `shnsdk.Responder` still answers the older
  request. The `operation` header on any other transaction type is refused
  with `400`. The Smart Gateway, as a payer, identifies the patient a DTR request
  names by its own system before its payer's system sees the request, and
  does not compare that patient with the one the leg's token names. At
  enforcement `strict` every patient the request names (each coverage
  beneficiary, order subject or patient, Patient resource and other patient
  reference) must be that one patient: a second patient is refused with
  `403`, and a non-Patient reference, a Patient with no id or a package
  request with no coverage with `400`. Below `strict` these are carried as
  sent (recorded as a finding at `observe`). At every level, a request the
  payer cannot read, a coverage parameter that is not a JSON object and a
  `next-question` round naming no patient subject are refused with `400`; a
  request left naming no patient at all is refused with `strict`'s refusal;
  and, when the gateway requires known members, so is a member it does not
  hold (`400 unknown member`).
- **This SDK.** `BuildQuestionnairePackageParameters(line, …)` builds the
  `questionnaire-package` input with every resource embedded as your own
  bytes; `RunPriorAuth` sends it as a framed operation when the payer
  declares `"v1op"` (carrying the payer's updated order and its
  `coverage-assertion-id` as `context`) and the older request otherwise. The
  SDK `Responder` serves both operations and the older request; `next-question`
  is served when your `Adjudicator` implements `NextQuestionAdjudicator`, and
  refused with `422` otherwise. `SupportedRequestFrames()` lists `"v1"` and
  `"v1op"`, so every registration this SDK builds declares both. An older
  payer gateway does not serve framed DTR operations, so never declare
  `"v1op"` by hand for a payer that cannot.
- **Who declares it.** A holder's `requestFrames` states what the Smart
  Gateway (or receiver) serving its base URL accepts, so who declares `"v1op"`
  depends on how the holder was registered:
  - **Reference participants provisioned with the network** declare `"v1"`
    and `"v1op"`; their Smart Gateways accept framed DTR operations.
  - **Gateways SHN runs for its own testing** (hosted gateways, not offered to
    participants) declare what their pinned Smart Gateway release
    serves. Such a gateway runs only a published release, and every release
    it may run serves `"v1"` and `"v1op"`, so each declares both. Changing the
    release re-declares the frames: a withdrawal is published before the older
    release is rolled out, and the rollout waits until the network has
    confirmed it; an addition is published once the newer release is running.
  - **From shn-gateway v1.8.0, a payer's Smart Gateway declares its own request
    frames** at each start, `"v1"`, `"v1op"` and `"v1opsub"`, in the capability
    declaration it makes to the registrar (§2.4), however the holder was
    registered; that declaration is the holder's effective set in place of
    the one the other bullets here describe. A provider's Smart Gateway
    declares no request frames of its own. A gateway rolled back to an earlier
    release gives the declaration back at its first start.
  - **Self-registered participants** declare exactly what their registration
    (or last rotation) declared; the network never adds a capability for
    them. A registration built with an SDK earlier than v0.50.1 declares only
    `"v1"`, so requesters do not send it framed DTR operations; to receive
    them, re-declare with `shn rotate` (`PUT /register/{id}`, §2.4) from SDK
    v0.50.1 or later, once the Smart Gateway serving your base URL accepts
    them.
  - **The `shn` CLI** (`shn register`, `shn rotate`) declares every capability
    its build supports unless you pass `--request-frames`. Declare `"v1op"`
    only when the Smart Gateway serving your base URL is v0.44.0 or newer;
    otherwise pass `--request-frames v1`, and rotate after you upgrade the
    gateway. `shn rotate` issues new keys, so the gateway must then load the
    new key directory. The option accepts only tokens the build supports;
    `v1op` without `v1` is accepted with a warning, since requesters then
    frame only DTR operations to you and send your other requests bare.

**A framed DTR operation's address (`operationSubpath`, `operationBase`,
`operationAddressTags`, capability `v1opsub`).** From shn-sdk v1.8.0 three
allowlisted headers carry the address a framed DTR operation was called at and
the addresses its answer names. Each is framed only for a framed DTR operation,
inside the sealed payload, so the Hub never sees it.

| Header | Frame | Value |
|---|---|---|
| `operationSubpath` | request, beside `operation` | the address below the operation's own that the operation was called at: `/payer/<line>/<tag><remainder>` or `/fetch-server/<line>/<tag>`. `<line>` is a contract line, `<tag>` is 22 base64url characters, and `<remainder>` is empty or one or more segments, each `/` then one or more unreserved characters, none of them `.` or `..`. |
| `operationBase` | 2xx answer | the base the answering side added the operation's path to: an absolute URL with no query, no fragment and no ending slash. It is the one header on the allowlist that is an address into a participant's system. |
| `operationAddressTags` | 2xx answer | one `<remainder>=<tag>` pair per address, separated by spaces. `<remainder>` is what the answer's body writes after `operationBase`, possibly empty, or `*` for an address the body states as the boolean `true`; `<tag>` is 22 base64url characters. |

- **Capability.** A holder that accepts `operationSubpath` declares the token
  `"v1opsub"` in its `requestFrames` list. A receiver that does not know the
  header drops it (above), so a requester sends it only to a holder that
  declares `"v1opsub"` (this SDK: `RequestFrameV1OpSub`,
  `SupportsRequestFrameV1OpSub`). `SupportedRequestFrames()` does not list
  it: the codec alone does not read the header for a holder, so a registration
  this SDK builds does not declare it.
- **An older decoder** (before shn-sdk v1.8.0) drops all three headers without
  error and reads the rest of the frame as before; a frame that carries none of
  them is unchanged, byte for byte.

**A payer's CDex Task (`readPath`, `taskLocation`, capability `cdexloc`).** From
shn-sdk v1.11.0 two allowlisted headers carry the path of a payer's CDex Task at a
provider, below a FHIR base: `Task/<id>` or `Task/<id>/_history/<vid>`, where `<id>`
and `<vid>` are FHIR ids (`[A-Za-z0-9\-\.]{1,64}`) other than `.` and `..`. Each sits
inside the sealed payload, so the Hub never sees it. Both are paths relative to a base the
receiving gateway supplies, never an address into a participant's system: `operationBase`
stays the one allowlisted header that is.

| Header | Frame | Value |
|---|---|---|
| `readPath` | request, on the `cdex-task-status` leg, whose request has no body | the path of the payer system's read or vread of its Task, then `?` and the query exactly as sent, if the read had one. The query holds no control character, space or `#`, and is UTF-8; anything else in it is the provider system's to judge. |
| `taskLocation` | 2xx answer to a payer's attachment-request Task (`cdex-attachment-request`) | the path of the `Location` the provider's system answered, when it lies under the provider's own Task endpoint, with no query. |

- **Reading them.** `ParseCDexTaskReadPath` and `ParseCDexTaskLocation` read a
  value as a `CDexTaskPath`, and refuse anything else as `ErrCDexTaskPath`: another
  resource type, a segment after the id other than `/_history/<vid>`, a fragment, a
  query on a location, a query that holds a control character, a space or a `#` or is
  not UTF-8, and an id or version that is not a FHIR id or is a dot segment (`.` or
  `..`), which a server reading the path below its own base would take as a step out
  of it. An id of more dots (`...`) is a FHIR id and no dot segment, so it is read.
  `CDexTaskPath.String` gives back the value read, byte for byte.
- **Capability.** A provider's holder that frames `taskLocation` declares the token
  `"cdexloc"` in its `requestFrames` list (this SDK: `RequestFrameCDexLoc`,
  `SupportsRequestFrameCDexLoc`), so a payer's side can tell a provider that framed
  no location from one whose holder predates the header.
  `SupportedRequestFrames()` does not list it: framing the header is the answering
  side's own capability, so a registration this SDK builds does not declare it.
  `readPath` needs no token: it is framed only on its own leg, which is routed only
  to a holder that declares the leg.
- **Off its leg.** From shn-gateway v1.12.0, a
  recipient's gateway refuses a request frame that carries `readPath` on any other leg
  `400`, on message integrity, at every conformance level, as it refuses an `operation`
  header on a leg that defines none.
- **An older decoder** (before shn-sdk v1.11.0) drops both headers without error
  and reads the rest of the frame as before; a frame that carries neither is
  unchanged, byte for byte.

**A CDS Hooks request's service (`cdsService`, capability `v1cds`).** From shn-sdk
v1.11.0 a request frame carrying a CDS Hooks request may name the recipient's own CDS
service the request is for, in the allowlisted header `cdsService`: an `id` from the CDS
service listing the recipient's system declared (§2.4 `cdsServices`), carried exactly. It
sits inside the sealed payload, so the Hub never sees it, and a request framed without it
is unchanged.

- **Capability.** A holder whose system calls the service `cdsService` names, rather than
  choosing one by the request's `hook`, declares the token `"v1cds"` in its
  `requestFrames` list. A receiver that does not know the header drops it and would choose
  a service by the hook, so a requester sends it only to a holder that declares `"v1cds"`
  (this SDK: `RequestFrameV1CDS`, `SupportsRequestFrameV1CDS`). `SupportedRequestFrames()`
  does not list it: calling the named service is the holder's own system's to do, so a
  registration this SDK builds does not declare it.
- **An older decoder** (before shn-sdk v1.11.0) drops the header without error and reads
  the rest of the frame as before.

**A topic Subscription's headers (`subscriptionEndpoint`, `subscriptionChannel`,
`statedBase`, `subscriptionRequest`, `subscriptionLocation`, `If-Match`).** From shn-sdk v1.12.0
the frame's allowlist carries six headers for a topic Subscription and its notifications: the
interaction a subscribe leg carries, the `If-Match` the subscriber's system sent, the
subscriber's `channel.endpoint` and `channel.header` values, sealed by the subscriber's gateway
under a key only that gateway holds, the notifier's base beside a Subscription answer or a
notification, and the path of the `Location` a create's or an update's answer names. Each sits inside the sealed
payload, so the Hub never sees it, and each is carried exactly. No Smart Gateway frames them
before shn-gateway v1.13.0, and a gateway frames them only on a subscription's subscribe
or signal leg, from the release that serves that leg: taking the leg implies them, and
no `requestFrames` token declares them.

- **`subscriptionRequest`**, a request-frame header. From shn-sdk v1.12.0, and only from the
  release that serves the leg (the leg table marks `cdex-task-subscribe` from shn-gateway v1.13.0, and `pas-subscription-subscribe` from shn-gateway v1.16.0),
  on every request of a subscribe leg: the interaction the
  subscriber's system made at its per-counterpart base, as the method, one space, and the path
  below that base with its query, one of `POST Subscription` (create),
  `GET Subscription/<id>[?<query>]` (read), `GET Subscription/<id>/_history/<vid>[?<query>]`
  (vread), `PUT Subscription/<id>` (update), `DELETE Subscription/<id>` (delete),
  `GET Subscription/<id>/$status` (instance `$status`), `GET Subscription?<query>` (search, its
  query possibly empty, the `?` always written) and
  `GET ?_getpages=<x>[&_getpagesoffset=<n>][&_count=<n>][&_bundletype=searchset][&_elements=<e>]`
  (a page of a search's answer, at the base itself, as a HAPI FHIR server writes its link), and
  nothing else. `<id>` and `<vid>` are FHIR ids other than `.` and `..`. A query is read as a
  FHIR server built on HAPI FHIR reads it: split at each `&` and a parameter's first `=`, each
  part URL-decoded, `+` a space. A raw query holding a space, a control character, a `#` or bytes
  that are not UTF-8 is refused, and so is a malformed `%` escape, an empty parameter, a
  parameter with no `=`, decoded bytes that are not UTF-8 and a decoded control
  character. A read's or a vread's query, when written, holds only `_elements` (element names)
  and `_summary` (`true`, `false`, `text`, `data` or `count`), each at most once, with no
  modifier; any other parameter is refused. They are carried as sent: the notifier's ownership
  test decides, and when the subset hides what that test needs, the answer is the network's `404`.
  A search's query holds only `status` (comma-separated codes), `_id`, `_count` and `_elements`,
  each at most once, with no modifier. It never carries `url`, in any case or encoding: the
  subscriber's endpoint travels only sealed, in `subscriptionEndpoint`, and the notifier's gateway
  writes the `url` its system is searched by. `ParseSubscriptionRequest` reads the value.
  `ParseSubscriptionSearch` reads the search a subscriber's system sent its own gateway, which
  carries exactly one `url`, its value decoded once and read as FHIR search reads a value (`\,`,
  `\$`, `\|` and `\\` a comma, a dollar sign, a vertical bar and a backslash). That value names exactly one endpoint, an absolute
  `http` or `https` URL with a host and no backslash, space or control character: a value naming
  more than one, FHIR search's comma-separated alternatives, is refused as
  `ErrSubscriptionSearchOneEndpoint`, since only one sealed endpoint can be carried. It writes the
  value for the same search: `url` removed, the rest in the order sent, re-encoded canonically.
  Like `readPath`, it is a path relative to a base the receiving gateway supplies, never an
  address into a participant's system.
- **`If-Match`**, a request-frame header. From shn-sdk v1.12.0, and only from the release that
  serves the leg, on a subscribe leg's update or delete: the `If-Match` the subscriber's system
  sent, carried exactly as sent; the network adds none. Like `ETag`, it is spelled as the HTTP
  field it carries, and a frame does not judge it as a validator.
- **`subscriptionEndpoint`**, a request-frame header. From shn-sdk v1.12.0 and shn-gateway
  v1.13.0, on a subscribe
  leg's create or update, the subscriber's `channel.endpoint` sealed by its gateway,
  `<kid>.<sealed>`: `<kid>` is 11 base64url characters naming the key, `<sealed>` base64url. On
  a subscribe leg's search by `url` during a sealing key's overlap, two such values separated by
  one space. On every signal leg, and from shn-gateway v1.16.0 on `pas-subscription-notify`,
  the value read from the notification address the notifier's system posted to.
- **`subscriptionChannel`**, a request-frame header. From shn-sdk v1.12.0 and shn-gateway
  v1.13.0, on a subscribe
  leg's create or update and on every signal leg (and from shn-gateway v1.16.0 on
  `pas-subscription-notify`), the subscriber's `channel.header`
  values, sealed by its gateway beside the sealed endpoint, `<kid>.<sealed>`. An empty set is
  sealed too.
- **`statedBase`**, an answer-frame header and a request-frame header. From shn-sdk v1.12.0,
  and only from the release that serves the leg (the leg table marks `cdex-task-subscribe`
  and `cdex-task-signal` from shn-gateway v1.13.0, and `pas-subscription-subscribe`,
  `pas-subscription-signal` and `pas-subscription-notify` from shn-gateway v1.16.0): the notifier's FHIR base that a message's absolute addresses
  lie under, an absolute URL with no query, no fragment and no ending slash, carried exactly.
  It is framed on a subscribe leg's 2xx answer, for the answer's absolute addresses (an entry's
  `fullUrl`, a paging `link`), and on a signal leg's request, for the notification's. The
  subscriber's gateway decides which absolute addresses it re-keys to its per-counterpart base
  by a match against that base at a path segment's boundary, never by text. The SDK reads no
  shape into the value; checking it is the gateway's. Like `operationBase`, it is an address
  into a participant's system.
- **`subscriptionLocation`**, an answer-frame header. From shn-sdk v1.12.0, and only from the
  release that serves the leg (the leg table marks `cdex-task-subscribe` from shn-gateway v1.13.0, and `pas-subscription-subscribe` from shn-gateway v1.16.0),
  on a subscribe leg's `2xx` answer to a create or an update: the tail of the `Location` the
  notifier's system answered, `Subscription/<id>` or `Subscription/<id>/_history/<vid>`, where
  `<id>` and `<vid>` are FHIR ids other than `.` and `..`. It is framed only when that `Location`
  lies under the notifier's own base, matched at a path segment's boundary and never as a
  string prefix; otherwise none is framed. `ParseSubscriptionLocation` reads it. Like
  `taskLocation`, it is a path relative to a base the receiving gateway supplies, never an
  address into a participant's system.
- **Reading them.** From shn-gateway v1.13.0, the sealed values are opaque to everyone but the
  subscriber's gateway that sealed them; no other party reads them.
- **An older decoder** (before shn-sdk v1.12.0) drops all six without error and reads the
  rest of the frame as before; a frame that carries none of them is unchanged, byte for byte.
- **Only on a subscribe or signal leg.** From shn-gateway v1.13.0 a gateway of any role refuses,
  at every conformance level and before its leg's handler runs, a request whose frame names
  `subscriptionRequest` or `If-Match` (or, from shn-gateway v1.17.0 until v1.19.0, `Prefer`) on a
  leg other than a subscribe leg, `subscriptionEndpoint`
  or `subscriptionChannel` on a leg other than a subscribe or signal leg, or `statedBase` on a
  leg other than a signal leg: `400 a topic Subscription's frame headers are not defined for this
  transaction type`, recorded on message `integrity`.

**A subscribe leg's return preference (`Prefer`).** From shn-sdk v1.17.0 the frame's allowlist
carries `Prefer`, a request-frame header for a subscription's subscribe leg: the return
preference the subscriber's system sent in its `Prefer` field (RFC 7240), `return=minimal`,
`return=representation` or `return=OperationOutcome` as FHIR defines them, or any other `return`
value, carried exactly as sent. Only the first return preference is framed, as RFC 7240 reads a
preference given more than once, and no other preference crosses the network. Like `If-Match`,
it is spelled as the HTTP field it carries, sits inside the sealed payload, so the Hub never
sees it, and is carried exactly: a value the frame's JSON would change is refused where it is
made (`ErrFrameHeaderValue`). From shn-gateway v1.17.0 a subscriber's gateway frames it on a
subscribe leg, and the notifier's gateway carries it to its system as the HTTP `Prefer` of the
interaction's own forward (below); no Smart Gateway frames it before. On a leg other than a
subscribe leg, `Prefer` is framed only to a holder that declares `"v1hdr"` (below).

- **An older decoder** (before shn-sdk v1.17.0) drops it without error and reads the rest of
  the frame as before, so its gateway sends its system no preference, as every gateway did
  before.

**A request's preferences and an answer's edit signal (`Accept`, `format`, `edited`,
capability `v1hdr`).** From shn-sdk v1.20.0 the frame's allowlist carries three more headers,
each sitting inside the sealed payload, so the Hub never sees it, and each carried exactly: a
value the frame's JSON would change is refused where it is made (`ErrFrameHeaderValue`).

- `Accept` (`FrameHeaderAccept`), a request-frame header on any leg: the `Accept` field the requester's
  system sent, as sent. Like `Prefer`, it is spelled as the HTTP field it carries.
- `format` (`FrameHeaderFormat`), a request-frame header on any leg: the value of the `_format` parameter
  the requester's system sent in its request's query, as sent. A frame has no query, so it
  is a header of its own.
- `edited` (`FrameHeaderEdited`), an answer-frame header: the registered edits the answering
  side's gateway made on the answer it relays, each by its id, separated by commas with no
  space (`E-10,E-24`), in the order its exchange record lists them, the order made; a reader
  need not rely on the order. The answering gateway names only edits in its own registry.
  `ParseFrameEdited` reads the value by its structure alone: each id is in the network's
  edit-id shape (`IsEditID`), the one an exchange record's edits hold at the Audit Plane, `E-`
  then two ASCII digits or one to sixteen lower-case letters; none is given twice, and there
  are at most 16 (`MaxFrameEdits`). Anything else is `ErrFrameEdited`: not read as edit ids.
  What a gateway does with such a value, from shn-gateway v1.19.0, is below. Whether an id is a registered edit is
  decided by the gateway that reads it, against its own registry, never by this library.

A holder declares the token `"v1hdr"` in its `requestFrames` list (this SDK:
`RequestFrameV1Hdr`, `SupportsRequestFrameV1Hdr`) when its gateway takes both of its roles: as a
recipient, it reads `Prefer`, `Accept` and `format` on a request frame of any leg, and sends
its system what its gateway carries of them (below); as a requester, it reads `edited` on an
answer frame. A requester
frames `Accept` and `format` only to a holder that declares the token (from shn-gateway v1.19.0
a Smart Gateway frames neither, below), and `Prefer` on a leg
other than a subscription's subscribe leg only to such a holder, where it is the field whole,
every preference in it as sent. An answering gateway frames `edited` only to a requester that declares it. This SDK does
not stamp the token: reading those headers is the holder's gateway's own capability.

From shn-gateway v1.19.0 a payer's and a provider's Smart Gateway each declares `"v1hdr"` and
takes both roles, at every conformance level:

- **As requester**, from shn-gateway v1.19.0, a gateway frames, on a request it carries from its participant's own
  system, the `Prefer` that system sent, the field whole (lines given more than once joined
  with `, `), only to a recipient that declares `"v1hdr"`, on every leg: a leg framed for
  nothing else (a coverage eligibility request, a CDex attachment submission or request) is
  framed for the `Prefer` alone, with no line and no media type, which the recipient reads as
  the request it carries. A subscribe leg's `Prefer` keeps its own rule (above), under which a
  subscriber's return preference is carried. Apart from that, it frames no `Accept`, no
  `format`, and no `Prefer` that states `return`, on any leg. A `Prefer` states a name when the
  name is one of its preferences (RFC 7240) or a parameter of one, outside quoted strings,
  compared case-insensitively: some recipient parsers split a `Prefer` on `;` as on `,`. Each
  asks the recipient's system for another form of the
  answer (another media type; `minimal`, an `OperationOutcome`), and on every leg but three
  (the PAS notification's content leg, and a DTR client's ValueSet `$expand` and error report,
  each carried as the recipient's system answers) gateway code reads the answer in the
  form the system gives it today: a network rule (a CDex Task read's delivery check, a
  topic Subscription's ownership check, a notification signal's acknowledgement check), a
  registered edit (§7a: E-08, E-10, E-12, E-20), a record the gateway keeps (a PAS pend or
  decision, an inquiry's outcome, the
  DTR questionnaire's issuer), or a conformance check of the answer, at `observe` and above.
  Not every one of those readers refuses an answer in a form it cannot read: some read nothing
  from it and say nothing, so an edit or a record would be left unmade unseen. So a
  requester's preference never makes a reader refuse an answer, or leaves an edit or a record
  unmade, that it reads today, and the recipient's system is asked for the answer it gave
  before. A `_format` the requester's own query names on a leg whose frame carries its
  query (a CDex Task read's `readPath`, a topic Subscription's interaction) is part of that
  query, carried as sent. A `Prefer` that states `respond-async` is never framed either: an
  asynchronous answer names its status resource in `Content-Location`, which the network does
  not carry, so the recipient's system is asked for the synchronous answer it gave before. The field is carried whole or not at all. To a recipient that does not
  declare the token, none is framed and the request goes through without it. A request the
  gateway builds itself, a module ingress client's among them, frames none. Each preference
  the system sent that is not framed is recorded in the exchange record's
  `requestHeadersNotCarried`, by name and why, never its value: `value-not-carriable` (empty,
  not an HTTP field value, not UTF-8, or a `_format` that is not one query parameter value),
  `answer-form-not-carried` (an `Accept`, a `_format`, or a `Prefer` stating `return`), for
  `Prefer`, `recipient-does-not-read`, `over-frame-limit` (no room in the frame's 64 KiB
  header segment) or `answer-not-carried-async`, or, for `format`, `given-more-than-once`.
  None is a refusal: a preference never costs a request.
- **As recipient**, from shn-gateway v1.19.0, a gateway sends a framed `Prefer` to its own system on the leg's forward
  only, never on a call of its own (a subscribe leg's read before an update or delete is the
  gateway's own), as an HTTP field. A `Prefer` a subscriber's channel names for a notification
  the gateway delivers wins over it: it is kept, and the framed one is not sent and is recorded
  in its own `requestHeadersNotCarried` (`recipient-configured`), so a field is never doubled or
  replaced unseen. A payer's `PAYER_DAVINCI_BACKEND_HEADERS` cannot set `Prefer` (it is dropped
  at boot, §6.1a), so the framed one reaches its system. A framed `Accept`,
  `format`, or `Prefer` stating `return` is not sent, on any leg, and is recorded
  (`answer-form-not-carried`), and so is a `Prefer` stating `respond-async`
  (`answer-not-carried-async`); an empty framed value states none. A recipient that answers a
  leg's `2xx` from its own records, or with an answer it builds, without forwarding the
  request to its system (a payer's coverage eligibility answered from its records) records
  each framed preference (`recipient-answered-from-records`); a refusal records none. None of
  these is a refusal. It refuses `400`, recorded on message `integrity`, before its leg's
  handler runs and with nothing sent to its system, a frame stating `format` on a leg whose
  frame carries its query (`a request's format is not framed on a leg that carries its
  query`), and one whose `format` is not one raw query parameter value (`a request's format is
  framed only as one query parameter value, as sent`): a value holding `&` or `#`, or a
  malformed percent-encoding, would name another parameter or none; and one whose `Prefer` or
  `Accept` is not an HTTP field value, a control character or NUL among them (`a request's
  Prefer and Accept are framed only as HTTP field values, as sent`). A participant's system
  cannot send such a value, and a requester's gateway frames none of them, so each refusal
  bites only a nonconforming gateway's frame, never a participant's request.
- **As the answering gateway**, from shn-gateway v1.19.0, it frames `edited` on a `2xx` answer it relays, naming the
  registered edits its exchange record names for the answer, only to a requester that declares
  `"v1hdr"`.
- **As the requester reading the answer**, from shn-gateway v1.19.0, it reads `edited` by its structure alone. A value
  that is not a comma-separated list of HTTP tokens (an empty element, whitespace, a character
  outside a token), or is longer than 1024 bytes, is malformed framing between the gateways:
  the answer is not read, and its system gets the gateway's `502`, recorded on message
  `integrity`, at every level (`response frame states an edit signal that is not a list of
  edit ids`, `response frame states an edit signal longer than 1024 bytes`). A list
  `ParseFrameEdited` reads is disclosed in `X-SHN-Edited` on the answer it relays to its
  system (§7a.4), before its own edits, in the order made: by the registered name its own
  registry holds, or by the id as stated when it holds none. Its exchange record names them in
  `answerEditsStated`, and those its registry does not hold in `answerEditsUnregistered`, as
  disclosed. A list of tokens `ParseFrameEdited` does not read (more than `MaxFrameEdits`, an
  id in a form it does not know, one given twice: perhaps an answering gateway of a later
  release) is never refused: the tokens are disclosed in one `X-SHN-Edited` value, as stated
  and comma-separated, after its own edits, so every edit the network made reaches the system even where this gateway cannot
  name it, and its exchange record counts them (`answerEditsNotParsed`). An answer it refuses
  after reading it, or builds in place of the participant's, discloses and records none.

- **An older decoder** (before shn-sdk v1.20.0) drops all three without error and reads the
  rest of the frame as before, so its gateway sends its system no `Accept` or `_format` of the
  requester's, and reads no edit signal, as every gateway did before.

**A Smart Gateway's own refusal on an answer (`refusal`).** From shn-sdk v1.21.0 the frame's
allowlist carries `refusal` (`FrameHeaderRefusal`), an answer-frame header, sitting inside the
sealed payload, so the Hub never sees it, and carried exactly: a value the frame's JSON would
change is refused where it is made (`ErrFrameHeaderValue`), and one given twice is refused
(`ErrFrameHeaderDuplicate`). Its value is the rule the answering Smart Gateway refused on (a
network rule, or `conformance` for a check its participant opted into), one of `authentication`, `authority`, `consent`, `routing`, `replay`, `integrity`, `audit`,
`fidelity`, `conformance` and `limit` (`FrameRefusalRules`); `ParseFrameRefusal` reads it by its
structure alone, and any other value names no rule.

- An answering gateway frames it only on an answer frame holding a refusal it made itself,
  never on its participant's answer, which it carries as sent, and never because its system
  named it.
- It is that gateway's own claim, sealed under its key: the frame does not say who wrote the
  answer's body. A requester's gateway reads it only on a non-2xx answer, and never passes it on
  to its system as an answer header.
- It is framed to every requester, with no capability to declare: a receiver that does not know
  it drops it.
- No Smart Gateway frames or reads it yet.

- **An older decoder** (before shn-sdk v1.21.0) drops it without error and reads the rest of the
  frame as before, so its gateway carries the refusal as every gateway did before.

**A payer's Subscription at the provider's gateway (`cdex-task-subscribe`).** From shn-gateway
v1.13.0 a provider's gateway whose participant sets `PROVIDER_CDEX_SUBSCRIPTION_SCOPE` serves
the notifier's half of the leg at the provider's own Subscription endpoint, at the FHIR base its
Task endpoint is under (shn-gateway `docs/CONFIGURATION.md`). The payer's half and the
notifications, from the same release, are below. Every rule here is a network rule, the
same at every conformance level. The gateway makes two registered edits on the leg, both on the
request it forwards to its own system:

| Edit, from shn-gateway v1.13.0 | When | What changes |
|---|---|---|
| E-19 `subscription-endpoint-rekey` | from shn-gateway v1.13.0, a create, or an update, once the Subscription is within the closed shape | `channel.endpoint` becomes the gateway's own notification address for the authenticated payer and the topic, naming the sealed endpoint the payer's gateway framed: written when the body states none (the payer's gateway sends the endpoint only sealed), and written over one the body states; `channel.header` becomes exactly the gateway's credential for that address (`Authorization: Bearer …`) and the payer's sealed headers (`X-SHN-Channel: …`). Made even where a signature covers the channel (Signatures, §7a.4), and named in `X-SHN-Edited`, after the payer's gateway's E-18 `subscription-header-seal`: `X-SHN-Edited: subscription-header-seal, subscription-endpoint-rekey`, each with `; signed="<carriers>"` where a signature covered the channel. The provider's gateway reads E-18 from the request's frame, never the body: a create's or an update's `subscriptionEndpoint` and `subscriptionChannel` are E-18's output by this frame contract, and a request missing either is refused. |
| E-21 `subscription-url-search-rekey` | from shn-gateway v1.13.0, a search | the gateway writes the `url` its system is searched by, first, before the search's other parameters byte for byte as framed: the notification address E-19 writes for each sealed endpoint the payer's gateway framed in `subscriptionEndpoint` (two during that gateway's key overlap, one comma-separated value). The relay checks that the value names only this gateway's notification addresses for the payer the Hub authenticated. The search as framed names no `url`. Named in `X-SHN-Edited`. It changes the query, never signed content. |

A read's or a vread's `_elements` and `_summary`, and a page's trailing `_elements`, are carried
to the provider's system as sent; a page's `_elements`, and a search's, must keep `channel`. An
update's or a delete's `If-Match` is carried as the HTTP `If-Match` of that forward, never of the
gateway's own read before it, and is refused on any other interaction. From shn-gateway v1.17.0
the payer's return preference, `Prefer`, is carried as the HTTP `Prefer` of every interaction's
own forward, exactly as framed, never of the gateway's own read; a framed `Prefer` that is not
exactly one return preference is refused. An update of a
Subscription the provider's system holds, a delete and an instance `$status` are forwarded only
after the gateway reads the Subscription with the same token and finds it the payer's: its
`channel.endpoint` is the gateway's notification address for that payer and topic, and the
credential beside it verifies. A read's or vread's `2xx` is delivered only when it carries
exactly one Subscription and that is such a Subscription (from shn-gateway v1.17.0 one carrying
none, an OperationOutcome or no body among them, is the network's `404`, not refused `502`),
and a create's or an update's `2xx` that carries a Subscription only when it is the payer's,
as, from shn-gateway v1.17.0, a delete's or a `$status`'s only when each it carries is, the
network's `404` otherwise. The ownership test reads only `channel.endpoint` and the credential beside it, so only
a subset that hides the channel (an `_elements` without `channel`, or `_summary=true`, which leaves
out `channel.header`) is the network's `404`; one that hides the criteria or the filter is still the
owner's own Subscription, and is delivered. A search's or a page's `2xx` is delivered only when
every Subscription in it is the payer's. Every `2xx` is first held to the answer check. From
shn-gateway v1.17.0 it passes an answer that holds nothing but shapes that name no patient,
whatever the interaction it answers: a Subscription, an OperationOutcome, no body, or a searchset
Bundle whose entries are only Subscriptions and OperationOutcomes; and, on an interaction that
names the Subscription by id (a read, a vread, an update, a delete or an instance `$status`), a
`$status` Bundle naming it (a Bundle read as one when it is a `history` Bundle or an entry
carries a Parameters), which on a read or a vread, carrying no Subscription, is then the network's
`404`; on a create, a search or a page it is refused. Before shn-gateway v1.17.0 each interaction passed only its own shape: a read or a
vread, a Subscription; a create or an update, a Subscription, no body, or an OperationOutcome; a
delete, an OperationOutcome or no body; a search or a page, the searchset; an instance
`$status`, the `$status` Bundle. A `$status` Bundle is a `searchset` (the Backport IG STU 1.1's) or `history` Bundle holding exactly one
SubscriptionStatus Parameters whose `subscription` references the Subscription asked for, and
whose `notification-event` parts reference only what the topic's notification shape declares: a
`focus` is a Task (by its reference, relative or absolute; a `type`, when stated, must agree), and
the HRex Task topic declares no `additional-context`, so any is refused; a reference whose type
cannot be read one way only (`#x`, a urn, no reference) is refused too. A `$status` answer on
this leg is held to the Backport SubscriptionStatus shape, and anything outside it is refused
`502` on authority: every member at every depth is one that shape defines, of its type, so it
carries no extension; no reference but the subscription's (a Subscription, by its reference and
any type) and the focus's; its topic the topic's own canonical; and no address in its Bundle (an
entry's `fullUrl`, `request.url` or `response.location`, a link's `url`), read with its
percent-escapes decoded, names a resource type but Subscription or Parameters. Before
shn-gateway v1.17.0 a shape valid only for another interaction is refused. Nothing in any of
them holds a resource but each Bundle entry's own. A delivered answer is carried as the provider's system
sent it, framed with `statedBase`, the provider's base. From shn-gateway v1.13.0 a create's or
an update's `2xx` is also framed with `subscriptionLocation`, the tail of the provider's
`Location` (`Subscription/<id>` or `Subscription/<id>/_history/<vid>`), only when exactly one
`Location`, resolved against the URL the answer came from, lies under the provider's base by the
segment-boundary match the created Task's `taskLocation` is framed by, with no query or
fragment, and its tail is what `ParseSubscriptionLocation` reads; otherwise none is framed and
the answer is delivered as ever, and the gateway records why: `subscriptionLocation:no-location`
(no `Location`) or `subscriptionLocation:not-under-base`.
Nothing else frames one.

From shn-gateway v1.13.0, every body on the leg is judged by its structure, never by the media type it is labelled with:
FHIR JSON is a JSON object with a `resourceType`
member, its name read in any case, after an optional byte order mark and whitespace, and a JSON
object or array that is no resource itself but holds one anywhere is judged as FHIR JSON too;
FHIR XML is an XML document whose root element is in the namespace `http://hl7.org/fhir`, and XML
whose root is outside it but that holds an element in it anywhere, below the root or after it, is
judged as FHIR XML too (the namespace is FHIR XML's marker, as `resourceType` is JSON's, and an
element is in it only by an `xmlns` attribute in a tag naming it: XML that is not well-formed and
declares it in a tag anywhere, or that declares it inside a comment, a processing instruction, a
directive or a CDATA section holding markup, cannot be read one way only, and is refused as such,
as is XML that names one attribute twice, has an element named `xmlns`, names a DTD a reader would
fetch other than the W3C's HTML and XHTML ones while it declares the FHIR namespace anywhere (an
error page naming a DTD of its own and declaring no FHIR namespace, such as Drupal's XHTML+RDFa
page, is judged as if it named none; an HTML page's public id alone, such as Apache httpd's, names
nothing to fetch and is read past), or declares an encoding outside the registry of those that
read ASCII as ASCII, UTF-8 and the WHATWG Encoding Standard's single-byte encodings, Shift_JIS,
EUC-JP, EUC-KR, GBK, GB18030 and Big5, each by any of its WHATWG labels (so UTF-7, EBCDIC,
ISO-2022-JP and a label the standard does not name are refused; in an encoding the registry reads,
the markup is read where its bytes show it, a character beyond ASCII in text or an attribute value
is text, and a name holding one, which could read as another name differing only there, is read
no further, as XML that is not well-formed);
text that only contains the namespace, a link or escaped markup, declares nothing);
a body of no bytes or whitespace only is no body; anything else (an HTML page, plain text, XML
outside the FHIR namespace whose root is not a FHIR resource type and that holds no element in it,
such as XHTML, a SOAP envelope, or an error naming `<Endpoint>` or `<Patient>` in no namespace, a
JSON value holding no resource, text that decodes as no JSON value, a run of JSON strings, numbers,
`true`, `false` or `null` followed by anything that is not FHIR JSON, such as `404 Not Found` or
`404 {"error":"x"}`, a JSON object or array holding no resource followed by text that is no JSON
value, such as `[404] Not Found` or an error object followed by a server's warning in HTML, and
text that is no JSON value, whatever follows it, such as
`Error: {"resourceType":"Patient"}`) is not FHIR. A body of JSON values in sequence is judged by
its first: an OperationOutcome followed by text that is no JSON value is judged as that
OperationOutcome. A body that begins with a UTF-16 or UTF-32 byte order mark or
holds a NUL byte anywhere, a JSON object or array nested past the network's depth bound, FHIR
JSON, or JSON that cannot be read one way only, after a first JSON value (such as
`[{}] [{"resourceType":"Patient"}]`, or `1 {"resourceType":"Patient"}` after a run of JSON
strings, numbers, `true`, `false` or `null`), XML whose DOCTYPE holds an internal subset, and XML whose root is named,
case-exact, as a FHIR R4 resource type (a code of `http://hl7.org/fhir/ValueSet/resource-types`,
such as `<Patient>`; not `<html>` or `<patient>`) outside the FHIR namespace (in none, another,
or under a prefix bound to none) are not judged, and are refused wherever a body is judged, never carried.
A `2xx` that is FHIR XML is
refused, since the network reads only JSON and cannot check it, as is one that is not FHIR. The
provider's own answers that are not a `2xx`, to the interaction or to the gateway's own read
before it, are carried as sent once they pass one check: FHIR JSON passes only as an
OperationOutcome holding no resource, FHIR XML only as an OperationOutcome root with no element
below it named `contained`, or named as a FHIR resource type, at any depth, and one that is not FHIR (in UTF-8), or no body, is carried. The limit of
these checks: the network judges the structure a conforming FHIR reader, JSON or XML, would see in
the provider's answer, the differences between such readers included; it does not police the
provider system's free text, so patient data a provider writes into prose is outside any
structural check. A create or an update
carries a Subscription as FHIR JSON: FHIR JSON or FHIR XML of another type is refused on
authority, and a FHIR XML Subscription or any other body the gateway cannot read is the
unreadable Subscription. The leg names no
patient on either side, so a create or an update whose Subscription holds a resource (a
`contained` member, or any object with a `resourceType` below the Subscription, whatever its
type) is refused. From
shn-gateway v1.17.0 the subscriber's first return preference (`Prefer`) reaches the provider's
system as sent, on the interaction's own forward (below); no other preference does. Before
shn-gateway v1.19.0 no `Prefer` reaches it on any other leg; from v1.19.0 a requester's
`Prefer` does, under §6.3's `v1hdr` rule. The gateway refuses:

| Refusal, from shn-gateway v1.13.0 | Status | Recorded |
|---|---|---|
| from shn-gateway v1.13.0, an instance's `_history` or the type-level `$status`, which are outside the leg's authority | `403` | `authority` |
| from shn-gateway v1.13.0, a `PATCH`: the network re-keys a Subscription's channel only in a whole Subscription | `405` | `fidelity` |
| from shn-gateway v1.13.0, any other interaction outside `subscriptionRequest`'s closed set, an id or version that is not a FHIR id, a read's or vread's query outside its set, or no `subscriptionRequest` | `400` | `routing` |
| from shn-gateway v1.13.0, a read, delete, `$status`, search or page that carries a body; an `If-Match` on an interaction other than an update or a delete; from shn-gateway v1.17.0, a `Prefer` that is not exactly one return preference | `400` | `integrity` |
| from shn-gateway v1.13.0, a create or update outside the closed shape (a Subscription whose `criteria` is the HRex Task topic's canonical, `rest-hook`, `application/fhir+json` where it states a payload, `id-only`, the Backport IG's allowlisted extensions only, no `modifierExtension`; from shn-gateway v1.18.0 its `meta.profile` is not read and a `channel.payload` value left out is carried when `_payload` states the content, where before v1.18.0 a `meta.profile` not naming the Backport Subscription profile, or no payload value, was refused; a channel stating no payload and no content, or a `channel.type` carrying the Backport channel-type extension, is refused), a filter without exactly one `requester:identifier` naming only identifiers the network attests for the payer, each as `system|value` (a bare value, which names no system and so matches that value in every system, is refused), or with a parameter other than `owner:identifier`, `code` or `status` | `403` | `authority` |
| from shn-gateway v1.13.0, a create or update whose Subscription holds a resource; a create or update whose body is FHIR JSON or FHIR XML of another type, or a JSON object or array holding a resource | `403` | `authority` |
| from shn-gateway v1.13.0, a search or page query outside its set (a `url` framed among them), a create, update or search without the sealed values E-19 or E-21 needs, or with values that are not sealed values; a search or page answer holding another's Subscription | `403` | `authority` |
| from shn-gateway v1.13.0, a read, vread, update, delete or `$status` of a Subscription that is not the payer's, or a create's or an update's `2xx` carrying another's; from shn-gateway v1.17.0, a read's or vread's `2xx` that does not carry exactly one Subscription, the payer's, and a delete's or `$status`'s `2xx` carrying another's: the network's `404`, `{"resourceType":"OperationOutcome","issue":[{"severity":"error","code":"not-found","diagnostics":"Subscription not found"}]}`, the same bytes in every case | `404` | `authority` |
| from shn-gateway v1.13.0, a `2xx` answer that is not the shape of the interaction it answers (from shn-gateway v1.17.0, one holding anything but shapes that name no patient, whatever the interaction, or a `$status` Bundle answering a create, a search or a page), FHIR XML included; an answer that is not a `2xx` and is FHIR other than an OperationOutcome holding no resource (FHIR XML: one with a `contained` element at any depth), or a body never judged | `502` | `authority` |
| from shn-gateway v1.13.0, a create or update the gateway cannot read to re-key, by its body's structure: a FHIR XML Subscription, FHIR XML it cannot read, or another body that is not JSON (`415`); no body, a JSON value holding no resource, FHIR JSON not one unambiguous Subscription, or a body in UTF-16 or UTF-32 (`400`) | `415` or `400` | the fidelity of its own edit |
| from shn-gateway v1.13.0, a provider whose participant sets no subscription scope (the Hub routes none to it, refusing `422 the recipient does not take …`) | `422` | `routing` |

Three behaviours of the leg are intended, from shn-gateway v1.13.0:

- **A known limit, metadata only: whether an id holds a Subscription.** From shn-gateway v1.13.0,
  a read, vread, update, delete or instance `$status` of a Subscription that is another payer's
  is answered the network's `404` above, while a read, vread, delete or `$status` of an id the
  provider's system holds no Subscription at is answered by that system's own `404` or `410`,
  carried as sent once it passes the check above (an update of such an id is the create below).
  The answers differ, so a payer can tell an id, or a version, that holds another payer's
  Subscription from one that holds none. Where the provider's system assigns Subscription ids in
  sequence, a payer can count other payers' Subscriptions at that provider and see them appear
  and disappear, and by a vread of successive versions count one's versions. It learns nothing
  of their content: not whose they are, their filter, their endpoint, their headers or any
  patient.
  The network does not answer an absent id in the provider's place, since that would replace an
  answer the network carries as sent. A provider for which that count matters assigns
  Subscription ids that are not sequential.
- **An update of an id that holds no Subscription is carried as a create.** From shn-gateway
  v1.13.0, when the gateway's read finds no Subscription at the id (`404` or `410`), the update
  gets every check a create gets and is forwarded as a create is, its channel re-keyed (E-19), as
  an update at the id the payer chose: the provider's system creates the payer's Subscription
  there, or answers as it would a payer integrated directly when it does not take
  client-assigned ids.
- **A known limit, metadata only: an empty page of another payer's search.** From shn-gateway
  v1.13.0, a page (`_getpages`) is delivered only when every Subscription in it is the payer's, so
  a page that holds none is delivered without that test, byte for byte, with its `total` and its
  `link`s as the provider's system wrote them. A payer that holds the page id of another payer's
  search can ask for an empty page of it (`_count=0`, or a `_getpagesoffset` past its end) and
  learn that search's `total`, how many of the other payer's Subscriptions it matched. Where the
  provider's system writes the search's `url` into a page's links, a link names the other payer's
  notification address (its network identity, its key id and its sealed endpoint value) and the
  search's other parameters as that payer sent them (`status`, `_id`, `_count`, `_elements`; an
  `_id` is one of its Subscription ids). The payer's own gateway does not restore that `url` (it
  names no address of this payer) and, from shn-gateway v1.14.0, records
  `E-20:link-url-not-restored`. The sealed endpoint opens only under the other payer's gateway's
  key, so its endpoint and headers stay sealed, and
  no credential, filter, Subscription content or patient is in the page. The address cannot be
  used: a create, update or search names only the sender's own address, which the provider's
  gateway writes for the payer the Hub authenticated; framed as a sealed value it is refused `403`
  on `authority`; and the notification route accepts only the provider gateway's credential for
  that exact address. This is accepted as closest to a direct connection, where the same page
  would show that payer's endpoint in the clear. Page ids are not guessable by default (HAPI
  FHIR's are random); a provider for which the count matters keeps them so.

**A provider's Subscription at the payer's gateway (`pas-subscription-subscribe`).** From
shn-gateway v1.16.0 a payer's gateway whose participant sets `PAYER_DAVINCI_SUBSCRIPTION_SCOPE`
serves the notifier's half of a provider's topic Subscription to the PAS topic
(`http://hl7.org/fhir/us/davinci-pas/SubscriptionTopic/PASSubscriptionTopic`) at the payer's own
Subscription endpoint, at its PAS base (shn-gateway `docs/CONFIGURATION.md`). The gateway
declares the leg from that setting alone. The leg names no patient on either side. Every rule of
the HRex Task topic's subscribe leg above holds here, with the roles the other way round: the
closed interaction set, E-19 on a create or an update and E-21 on a search, the ownership test,
the answer checks, `statedBase` and `subscriptionLocation`, each a network rule at every
conformance level. From shn-gateway v1.16.0 the filter differs:

- **The filter.** From shn-gateway v1.16.0, a Subscription to the PAS topic names exactly one
  organization filter, with no modifier, and each value must be an
  identifier the network attests for the provider that sends it (an NPI today): a
  `system|value` must equal an attested identifier, and a value with no system, as the PAS
  specification writes its example, must equal the value of one. Any other is refused `403` on
  authority, before anything reaches the payer's system. A name or a value is never rewritten.
  From shn-gateway v1.18.0 the organization filter is named `org-identifier`, as the PAS
  specification names it, or `orgIdentifier`, as the PAS topic's `canFilterBy` and the IG's
  example Subscriptions name it: one filter at every PAS line, so a filter naming both names it
  twice, and is refused. Before v1.18.0 a gateway takes only `org-identifier`, and refuses
  `orgIdentifier` `403` on authority. Whether the payer's system reads the name the provider
  chose is the payer's, and its own answer, a refusal of a name its system does not read among
  them, reaches the provider as sent. Called directly, the 2.2 reference payer answers
  `orgIdentifier` with its own `422`. `identifier`, the name 2.0.1's narrative gives the filter,
  is refused: the leg settles no IG line, so nothing in the message tells the gateway it is
  2.0.1's.
  From shn-gateway v1.18.0 another parameter beside the organization filter is carried as the
  provider wrote it, with a modifier, a comparator or a value list, and the payer's system
  answers it, its own refusal reaching the provider as sent: a Subscription's filters are a
  conjunction (R5 `Subscription.filterBy`), so another parameter can only narrow what the payer
  sends.
  Before v1.18.0 a gateway refuses any other parameter `403` on authority. A parameter the
  payer's system could read as the organization filter, in place of the one the gateway checks,
  counts as the organization filter: a name equal to `org-identifier`, `orgIdentifier` or
  `identifier` once case, hyphens and underscores are set aside, and any of these with a modifier
  or after a resource type (`Claim.orgIdentifier`). Beside the organization filter such
  a parameter names it twice, and is refused `403` on authority. Every value of the organization
  filter's list must be attested, since a list is an OR. The organization filter is listed for
  no resource type or for `ClaimResponse`, the resource the topic triggers on: listed for
  another, it would not hold the notifications to the provider's own, and is refused `403` on
  authority. A filter that holds a percent sign, plus sign, backslash, space or control
  character anywhere is refused `403` on authority before it is read, so an encoded or padded
  name is never read as another parameter. That refusal also covers another parameter's value
  that needs an escape, such as a date with a `+hh:mm` offset, and a filter is refused the same
  way when a modifier holds more than letters, digits and hyphens, such as a chain after a type
  modifier (`requestor:Organization.identifier`) or `_has`. A direct pair would exchange both: a
  known gap.

**The shape, on both topics.** From shn-gateway v1.18.0 the closed shape, on this topic and on
the HRex Task topic, holds a Subscription to its topic by its `criteria`, the topic's canonical,
alone: its `meta.profile` is not read. A Subscription whose `meta.profile` names PAS's own
Subscription profile alone (PAS 2.1.0's `profile-subscription`, which derives from R4's
Subscription, as its example writes it), any other profile, or none reaches the payer's system
as sent, the network adding no profile. How the payer's system reads it is its own, and its
answer reaches the provider as sent: the 2.2 reference payer, whose server reads a Subscription
as topic-based only when its `meta.profile` names the Backport Subscription profile, answers one
that names PAS's profile alone with its own `422`. A channel with no `channel.payload` value
(PAS 2.1.0 makes it optional) whose `_payload` states the content (the Backport payload-content
extension) is carried too. A channel that states no payload and no content at all stays
refused `403` on authority: its notifications would carry no body, which the notification leg,
scoped to the subject a notification names, cannot bind to a subject. A payload stated as
anything but `application/fhir+json` stays refused `403` on authority, and so does a
`channel.type` carrying the Backport channel-type extension, which names a channel other than
`rest-hook`: the notifier's system would deliver on it around the network's notification
address. An extension outside the Backport
IG's allowlist stays refused `403` on authority, and the refusal says why: the network cannot
tell whether an extension it does not know widens what the notifier's system sends, or to whom
(a server's own extension can deliver a search result in place of the matched resource), and
the topic's filter is what holds a delivered notification to its subscriber. A
`modifierExtension` stays refused. Before v1.18.0 a Subscription whose `meta.profile` did not
name the Backport Subscription profile, or that stated no `channel.payload` value, was refused
`403` on authority.

**The provider is named.** From shn-gateway v1.18.0, each call to the payer's system names the
provider the network authenticated in `X-SHN-Requester` (§6.1a), as every call within a
provider's PAS request does, and as the HRex Task topic's leg names the payer; the payer's
gateway holds the filter to the provider's attested identifiers whatever the payer's system
does with the header. From shn-gateway v1.16.0 to v1.17.x, the forward names the provider in no
header: the filter, so held, says whose Subscription it is.

A payer's system that does not serve `Subscription` answers for itself, from shn-gateway
v1.16.0: the interaction is carried to it, and its own answer goes back to the provider's
system as sent, held only to the rule every answer on the leg is (it names no patient). The
network adds no refusal for it. A payer's gateway that does not take the leg answers it `422`
on routing, and the Hub routes none to it.

**A provider's Subscription at its own gateway (`pas-subscription-subscribe`, the subscriber's
half).** From shn-gateway v1.16.0 a provider's gateway whose participant sets
`PROVIDER_PAS_SUBSCRIPTION`, with its Da Vinci ingress, serves its own system's topic
Subscription to the PAS topic at a payer's PAS base on the gateway,
`[ingress]/pas/payer/{payer}`, the base it sends that payer's claims to (`/pas/payers` lists
them, and, without `PROVIDER_PAS_SUBSCRIPTION`, none: `{"payers":[]}`, since no base on that
gateway takes a Subscription): the provider's system configures that base as the payer's FHIR
base for `Subscription` and changes nothing else. Every rule of the HRex Task topic's subscriber's half above holds here,
with the roles the other way round: the same interactions at the same paths below the base, the
same three edits (E-18 on a create or an update, E-20 and E-23 on the answer), the search's
sealed `url`, and every refusal in its table, each a network rule at every conformance level,
with a base naming no registered payer refused on routing, `422` for a create and `404`
otherwise, naming `/pas/payers`. The bearer is the provider's ingress's: the provider gateway's
SMART configuration advertises each Subscription scope with no query a client of the
provider's own is registered for, and a provider gateway refuses to start with a client
registered for a Subscription scope SMART does not spell. A gateway without
`PROVIDER_PAS_SUBSCRIPTION` serves none of these routes, so a provider that cannot be delivered
a notification makes no Subscription through the network. The provider's gateway names the
provider in no header of its own; from shn-gateway v1.18.0 the payer's gateway names it to the
payer's system in `X-SHN-Requester` (§6.1a), and it holds the filter to the provider's attested
identifiers in every release. One rule differs: a payer's PAS base serves no CapabilityStatement yet (`GET [base]/metadata` is answered
as any path the gateway does not serve), so it declares no `Subscription`; the provider's system
uses the base without reading one. At the plain base, which names no payer, a Subscription is
refused as above; on a gateway without `PROVIDER_PAS_SUBSCRIPTION`, whose `/pas/payers` lists
none, the refusal says instead that the gateway takes no Subscription to the PAS topic at any
payer's base, with the same status and rule (from shn-gateway v1.16.0).

**A payer's Subscription at its own gateway (`cdex-task-subscribe`, the subscriber's half).**
From shn-gateway v1.13.0 a payer's gateway with its ingress enabled serves its own system's
topic Subscription to a provider's Tasks' changes at that provider's base on the gateway,
`[ingress]/cdex/provider/{provider}`, the base its Tasks are created and read at
(`/cdex/providers` lists them): the payer's system configures that base as the provider's FHIR
base for `Subscription` and changes nothing else. It serves `POST [base]/Subscription`
(create), `GET [base]/Subscription/<id>` (read, with `_elements` and `_summary` carried as
sent), `GET [base]/Subscription/<id>/_history/<vid>` (vread), `PUT [base]/Subscription/<id>`
(update), `DELETE [base]/Subscription/<id>` (delete), `GET [base]/Subscription/<id>/$status`,
`GET [base]/Subscription?url=<endpoint>[&…]` (search) and the search's pages at the links its
answer names, `GET [base]/Subscription?_getpages=…`; a `HEAD` is served as its `GET`. The
gateway carries each interaction to that provider on the leg, as its `subscriptionRequest`,
and makes three registered edits:

| Edit, from shn-gateway v1.13.0 | When | What changes |
|---|---|---|
| E-18 `subscription-header-seal` | from shn-gateway v1.13.0, a create, or an update, once its `channel.endpoint` passes the delivery rule below | the channel is sealed: `channel.endpoint` and `channel.header` are removed from the body the gateway sends, and travel only sealed, in `subscriptionEndpoint` and `subscriptionChannel`, under a key only this gateway holds (an absent header is sealed as an empty set). Neither the payer's endpoint nor its header values cross the network in clear; the provider's gateway writes its own address there (E-19) and names E-18 beside E-19 on its forward. Made even where a signature covers the channel (Signatures, §7a.4). |
| E-20 `subscription-endpoint-restore` | from shn-gateway v1.13.0, every `2xx` answer with a body | each Subscription in it whose `channel.endpoint` ends in a notification address for this payer and the topic (`…/notify/<topic>/<payer>/<kid>/<sealed>`; what comes before is not read), and whose sealed endpoint and sealed headers open under this gateway's key for the provider that answered, reads back the `channel.endpoint` and `channel.header` the payer's system wrote (`channel.header` removed when it wrote none); each search entry's `fullUrl` and each paging link under the base the provider's gateway stated (`statedBase`) is re-keyed to the payer's base for the provider, a page link at that base itself to `[base]/Subscription?_getpages=…`, and a paging link's `url` parameter, which the provider's server echoes as the notification address E-21 wrote, is restored to the payer's own endpoint, so following the link repeats the payer's search, when each address in it leads to that one endpoint: on the answer to a search by `url`, an address that ends in a notification address for this payer and the topic, with a key id and sealed value that are one of the values the payer's gateway sealed that search's endpoint to, leads to the endpoint the payer's system searched by (from shn-gateway v1.14.0, whatever Subscriptions the answer holds, an empty searchset and a key rotation's overlap included); an address that is the `channel.endpoint` of a Subscription in the same answer that E-20 restored leads to that Subscription's endpoint. The gateway's core checks that the restored value is that endpoint and that every other parameter is unchanged; a link `url` that names a notification address, or cannot be read, and is not restored (a link outside the stated base included) is carried as written, and recorded `E-20:link-url-not-restored`. An address whose path below the stated base holds a `.` or `..` segment, raw or percent-encoded, or a segment that decodes to one holding `/` or `\`, is not re-keyed, since it could resolve above the payer's base. A Subscription that does not open (another provider's, tampered, or sealed under a key past its rotation's overlap) is carried as the provider sent it, and why is recorded. Made even where a signature covers what it changes, and named in `X-SHN-Edited` (`subscription-endpoint-restore; signed="<signatures>"` then); the provider's `ETag` is left out. |
| E-23 `subscription-location-rekey` | from shn-gateway v1.13.0, a create's or an update's `2xx` whose answer frame carries `subscriptionLocation` | a `Location` naming the Subscription at the payer's base for the provider, that base then the framed tail (`Subscription/<id>` or `Subscription/<id>/_history/<vid>`). An answer with none framed carries no `Location`; one framed that `ParseSubscriptionLocation` does not read is not written, and why is recorded. Named in `X-SHN-Edited`. It writes a header, never signed content. |

From shn-gateway v1.13.0, a search is read with `ParseSubscriptionSearch`: its one `url` names the payer's own endpoint,
which the gateway seals (under its current key and, during a rotation's overlap, its
predecessor's too, both in `subscriptionEndpoint`), and frames the rest of the query without
`url`, so the payer's endpoint never leaves its gateway and the search finds exactly the
Subscriptions it made, as it would directly. A page is framed in its page form,
`GET ?_getpages=…`, its query as sent. An update's or a delete's `If-Match` is framed as sent;
from shn-gateway v1.17.0 the first return preference in the payer's `Prefer` is framed as sent,
on any interaction, and no other preference. Every rule here is a network rule, the same
at every conformance level, and the gateway refuses, with nothing sent:

| Refusal, from shn-gateway v1.13.0 | Status | Recorded |
|---|---|---|
| from shn-gateway v1.13.0, a bearer whose scopes permit no such interaction on Subscription (create `c`; read, vread or `$status` `r`; update `u`; delete `d`; search or page `s`; v1's `read`, `write` and `*` as SMART defines them; a scope with a query permits nothing): `insufficient_scope`, with a `WWW-Authenticate` challenge | `403` | `authority` |
| from shn-gateway v1.13.0, a `PATCH` | `405` | the fidelity of its own edit |
| from shn-gateway v1.13.0, an instance `_history`; a type-level `$status`; a search with no `url`, a search or page parameter outside its set or with a modifier | `403` | `authority` |
| from shn-gateway v1.13.0, an interaction outside the closed set, an id or version that is not a FHIR id, a read's or vread's query outside its set; a search whose `url` names more than one endpoint (only one sealed endpoint can be carried); a base naming no registered provider (`404`, `422` for a create) | `400` | `routing` |
| from shn-gateway v1.13.0, a read, vread, delete, `$status`, search or page that carries a body; an `If-Match` a frame cannot carry; from shn-gateway v1.17.0, a return preference a frame cannot carry | `400` | `integrity` |
| from shn-gateway v1.13.0, a create or update whose `channel.endpoint` is not an absolute `https` URL with no userinfo, fragment, space or backslash, or states none | `422` | `integrity` |
| from shn-gateway v1.13.0, a create or update whose `channel.endpoint` is itself a notification address (its path holds `notify`, a topic, a registered participant and a key id, in that order), or a search whose `url` is one | `422` | `routing` |
| from shn-gateway v1.13.0, a create or update whose body, judged by its structure and never its `Content-Type`, is FHIR JSON or FHIR XML of another resource type, or a Subscription that holds a resource (a `contained` member, or any object with a `resourceType` below it) | `403` | `authority` |
| from shn-gateway v1.13.0, a create or update whose `channel.header` holds a value the gateway could never present to the endpoint as an HTTP field (`name: value`, a token for the name); the value is never named | `422` | the fidelity of its own edit |
| from shn-gateway v1.13.0, a create or update the gateway cannot read or seal (FHIR XML, a body that is not JSON, no body, JSON that cannot be read one way only or in UTF-16 or UTF-32, a `channel.header` that is not an array of strings, a `channel._header` or `channel._endpoint`, a `channel.header` named in another case, an endpoint too long to seal) | `415` or `400` | the fidelity of its own edit |

From shn-gateway v1.13.0, at the plain base, which names no provider, `POST /Subscription` is refused `422`, and
`GET /Subscription` and `GET /Subscription/<…>` `404`, each with an OperationOutcome naming
`/cdex/providers` and recorded `routing`, once the bearer is admitted, as the plain Task read
is: sending a Subscription to every provider would tell providers the payer never chose that it
subscribes. A provider whose gateway does not take the leg is refused by the Hub (routing), and
its refusal is carried as on every leg; the provider's own answers, and its gateway's refusals,
are carried as sent. Each provider's base declares `Subscription` in its CapabilityStatement
(create, read, vread, update, delete, search-type with exactly `url`, `status` and `_id`, and
the instance `$status`) only when that provider takes the leg; it names no SubscriptionTopic.

**A notification of a payer's CDex Tasks' changes (`cdex-task-signal`).** From shn-gateway
v1.13.0 a provider's gateway that takes `cdex-task-subscribe` mounts the notification route its
system posts each notification of the HRex Task topic to, at the address E-19 wrote into the
payer's Subscription, `POST [ingress]/notify/cdex-task/<payer>/<kid>/<sealed>`, with the two
`channel.header` values E-19 wrote (`Authorization: Bearer <kid>.<tag>` and `X-SHN-Channel`), as
a Subscriptions Backport IG rest-hook posts. The gateway sends the notification, its bytes as the
system posted them, on `cdex-task-signal` to the payer the address names. The request frame
carries `subscriptionEndpoint` (the sealed value the address names, `<kid>.<sealed>`),
`subscriptionChannel` (the `X-SHN-Channel` value) and `statedBase` (the provider's FHIR base, the
base of its Task endpoint). The leg names no patient on either side: every CDex notification is a
handshake, a heartbeat or an `id-only` event notification, which disclose no patient's data. The
answer is the payer's endpoint's own, carried back to the provider's system as it answered, or a
refusal. A retry is a new notification in a new frame, never refused as a replay. On the route,
the provider's gateway refuses, at every conformance level, with nothing sent; it checks the
credential, which the address and the headers carry, before it reads the body, so a sender with
none is refused `401` whatever the body's size or coding:

| Refusal (from shn-gateway v1.13.0) | Status | Recorded |
|---|---|---|
| no `Authorization` or no `X-SHN-Channel`, either given twice, a credential that does not verify for the address and that `X-SHN-Channel` value under the gateway's key or, during a rotation's overlap, its predecessor's, or an address the gateway never writes (another topic, a query) (from shn-gateway v1.13.0) | `401` | `authentication` |
| a body that, judged by its structure, is not FHIR JSON, or not a Bundle whose first entry is a SubscriptionStatus Parameters naming the HRex Task topic, with or without a `\|version` (from shn-gateway v1.13.0) | `400` | `routing` |
| a notification that is not no-content: any object in it, at any depth, other than the Bundle and its SubscriptionStatus Parameters, is a resource (has a `resourceType`, its name compared without case), any object has a `contained` member, or an entry has a `response.outcome` (from shn-gateway v1.13.0) | `403` | `authority` |

From shn-gateway v1.13.0 a payer's gateway takes `cdex-task-signal`, with no setting. It opens
the sealed endpoint and headers under its own key, with this payer, the provider the Hub
authenticated and the topic as their associated data, holds the endpoint to the delivery rule a
Subscription is held to at create, and delivers the notification by `POST` to that endpoint, its
path and query as the payer's system wrote them, with the payer's own header values (each
`name: value` as an HTTP field) and no credential of the network's, by the rules of every forward
to a participant's own system. It makes one registered edit:

| Edit (from shn-gateway v1.13.0) | When | What changes |
|---|---|---|
| E-17 `cdex-task-notification-address-rekey` (from shn-gateway v1.13.0) | every notification it delivers | each absolute address into the provider's server, under the `statedBase` the provider's gateway framed (matched at a path segment's boundary, never as a string prefix), is written at the payer's base for that provider: that base, then the address's path below the stated base in its escaped form (percent-encoding kept, any other byte outside the URL's allowed set percent-encoded), then its query as sent. An address whose path below the stated base holds a `.` or `..` segment, raw or percent-encoded in any case, or a segment that decodes to one holding `/` or `\`, is not under it. The places are the Bundle's `link` `url`s, the SubscriptionStatus's `subscription` reference and each `notification-event` `focus` reference, each entry's `request.url` and `response.location` (an entry carries no `link`: the closed shape refuses one), and each entry's `fullUrl` that is not a `urn:uuid`: every locator the notification's closed shape admits, chosen by element. The shape's identity members (a canonical such as `meta.profile`, and a uri that names rather than locates: `implicitRules`, `meta.source`, a coding's `system`, a reference's `type`) are carried as sent, never re-keyed, never refused and recorded nowhere, since re-keying one would change what it asserts. An `http` or `https` address, or a network-path reference (`//`), at one of these places that is not an absolute URL naming its server plainly, the same server to every URL reader (no host; userinfo; a host other than dot-separated labels of ASCII letters, digits, hyphens and underscores, or a canonical IP address; a trailing dot; a port with a leading zero, an empty port or one above 65535, an IPv4-mapped IPv6 address, a last host label that opens with a digit and is not a canonical IPv4 address; a backslash, a tab or line break, or a space or control character at either end; or a value that does not parse as a URL), is not read one way only, and both gateways refuse the notification `422` on routing, nothing sent or delivered. A notification the payer's gateway could not read one way only at these places (JSON the network cannot read unambiguously, such as a lone surrogate in a string) is refused `400` on the fidelity of SHN's own edit by both gateways, nothing sent or delivered (the payer's gateway before shn-gateway v1.16.0: `502`). An address into the provider's own server (the stated base's scheme, host and port, read from the parsed address) that is not under the stated base (a fragment, a dot segment, or a path outside the base, escaped or not) cannot be written either, and both gateways refuse it `422` on routing. A relative reference, which already resolves against the payer's base for the provider, is carried. An address on another server, every address when no base is stated, and every address when the payer's gateway has no base for the provider, are carried as sent, and why is recorded. Both gateways first hold the notification to the closed shape an instance `$status` answer is held to, as a `history` Bundle: the SubscriptionStatus as its first entry, each later entry carrying no resource, every member at every depth one the Backport SubscriptionStatus defines, no extension and no signature anywhere, each `focus` a Task, no `additional-context`, no reference but the subscription's and each focus's, and no address naming another resource type in a path segment below the stated base (each segment split at every character a FHIR id never holds, so a Task id such as `Patient-1` names nothing); a notification outside it is refused `403` on authority by both gateways, nothing sent or delivered (the payer's gateway before shn-gateway v1.16.0: `502`). A provider that signs its notifications cannot use this leg yet. Named in `X-SHN-Edited`. |

From shn-gateway v1.13.0 the payer's system then reads the Task the notification names at its
base for the provider. A redirect the endpoint answers with is followed only within its origin and
never to `http`; a `301`, `302` or `303` within its origin, which would turn the `POST` into a
`GET`, is not followed, and that `3xx`, with its body, is the endpoint's answer, carried back as any other; a
redirect of the `POST` to another origin, or to `http`, is refused. The endpoint's answer, at every status, is judged by its structure: FHIR passes only as an
OperationOutcome holding no resource, since the leg names no patient, and an answer that is not
FHIR, or has no body, is carried. From shn-gateway v1.16.0 the acknowledgement a FHIR server gives
the transaction a notification is delivered as passes too: a `transaction-response` or
`batch-response` Bundle whose entries hold only their `response`, any `outcome` an
OperationOutcome holding no resource. The payer's gateway refuses, at every conformance level, with
nothing delivered:

| Refusal (from shn-gateway v1.13.0) | Status | Recorded |
|---|---|---|
| a sealed endpoint or sealed headers missing, or that do not open: altered, sealed for another provider, topic or endpoint, or under a key past its rotation's overlap (from shn-gateway v1.13.0) | `403` | `authority` |
| a sealed endpoint that opens to one failing the delivery rule: not an absolute `https` URL with no userinfo or fragment (`integrity`), or itself a notification address (`routing`) (from shn-gateway v1.13.0) | `422` | `integrity` or `routing` |
| a message that is not a notification of the HRex Task topic, or carries content (from shn-gateway v1.13.0) | `403` | `authority` |
| a header value the payer's system wrote that is not an HTTP field (`name: value`); the value is never named (from shn-gateway v1.13.0) | `422` | the fidelity of the delivery |
| an endpoint answer, at any status, that is FHIR other than an OperationOutcome holding no resource (from shn-gateway v1.16.0, or an acknowledgement Bundle holding none), or FHIR that cannot be read one way only (from shn-gateway v1.13.0) | `502` | `authority` |
| its own registered edit of the notification failing its own verification (from shn-gateway v1.13.0) | `502` | the fidelity of its own edit |
| a gateway that holds no subscription keys, so cannot open the sealed values (from shn-gateway v1.13.0) | `500` | its own failure, not a refusal |

A payer's gateway on a release before shn-gateway v1.13.0 does not list the leg, and the Hub refuses the
notification on routing (`422 the recipient does not take cdex-task-signal: …`), as it refuses
every marked leg to a recipient that does not take it.

**A PAS notification (`pas-subscription-signal`).** From shn-gateway v1.16.0 a payer's gateway
that takes `pas-subscription-subscribe` mounts the notification route its system posts each
notification of a provider's Subscription to the PAS topic to, at the address E-19 wrote into that
Subscription, `POST [ingress]/notify/pas/<provider>/<kid>/<sealed>`, with the two
`channel.header` values E-19 wrote (`Authorization: Bearer <kid>.<tag>` and `X-SHN-Channel`), as
a Subscriptions Backport IG rest-hook posts. The gateway sends each no-content notification (a
handshake, a heartbeat or an `id-only` event notification), its bytes as the system posted them,
on `pas-subscription-signal` to the provider the address names. The request frame carries
`subscriptionEndpoint`, `subscriptionChannel` and `statedBase` (the payer's PAS base) as on
`cdex-task-signal`. The leg names no patient on either side. The answer is the provider's
endpoint's own, carried back to the payer's system as it answered, or a refusal. A retry is a new
notification in a new frame, never refused as a replay. On the route, the payer's gateway refuses
as the provider's gateway refuses a CDex notification above, at every conformance level, with
nothing sent, the credential checked before the body is read. A notification that carries
content (a `full-resource` event notification) is not sent on this leg: it rides
`pas-subscription-notify` (below). No address in a PAS notification is re-keyed by either gateway, so none is refused for
where it points. Each `focus` is a `Bundle` or a `ClaimResponse`, as the PAS
topic's pinned definitions declare.

From shn-gateway v1.16.0 a provider's gateway takes `pas-subscription-signal` when its
participant sets `PROVIDER_PAS_SUBSCRIPTION`, from that setting alone. It opens the sealed
endpoint and headers under its own key, with this provider, the payer the Hub authenticated and
the topic as their associated data, holds the endpoint to the delivery rule, and delivers the
notification by `POST` to that endpoint with the provider's own header values and no credential
of the network's, by the rules of every forward to a participant's own system, its bytes as the
payer's system sent them: it makes no edit. It refuses as the payer's gateway refuses a CDex
notification above, at every conformance level, with nothing delivered, but for the refusals of
E-17, which this leg does not make. The endpoint's answer, at every status, is held to the same
rule: FHIR passes only as an OperationOutcome holding no resource, or as an acknowledgement Bundle
holding none. A provider's gateway that
does not take the leg is not listed for it, and the Hub refuses the notification on routing
(`422 the recipient does not take pas-subscription-signal: …`); one that reaches such a gateway
anyway, as when the Hub still holds its earlier declaration, is refused `422` on routing there,
nothing delivered.

**A PAS decision notification (`pas-subscription-notify`).** From shn-gateway v1.16.0 the same
route carries a notification with content: a `full-resource` event notification, whose entry after
the SubscriptionStatus carries the payer's decision (a PAS Response Bundle, or a ClaimResponse).
The payer's gateway decides the leg by the no-content test alone: a notification that passes it
rides `pas-subscription-signal` (above), and one that does not rides `pas-subscription-notify`.
That leg names its patient, as `pas-claim`'s answer does. The request frame carries
`subscriptionEndpoint`, `subscriptionChannel` and `statedBase` as on the signal leg. Before it
sends one, the payer's gateway holds it, beyond the route's own rules above, to:

- **What it reads.** From shn-gateway v1.16.0 the payer's gateway reads every resource the
  notification carries, wherever a FHIR reader could take one: the decision in an entry's
  `resource`, an entry of a PAS Response Bundle at any depth, a SubscriptionStatus parameter's
  `resource`, an entry's `response.outcome`, a contained resource, a `resource` array's elements,
  and any other member, every member name and `resourceType` read in any case. Each is held to the
  rules below as the decision is, and so are the notification's own members outside them (a
  SubscriptionStatus parameter's or part's `valueReference`, an entry's or the Bundle's
  `extension`). The entry members beside a resource (`fullUrl`, `request`, `response`, `search`)
  are read as they are, and the notification is carried as sent.
- **The receiver.** From shn-gateway v1.16.0 every ClaimResponse the notification carries,
  wherever it sits, must name, as its `applicationReceiverCode` (the
  `http://hl7.org/fhir/us/davinci-pas/StructureDefinition/extension-TransmissionIdentifiers`
  extension's, as a `valueString` and no other `value[x]`), an identifier the network attests
  for the provider the address names, by the rule the Subscription's organization filter is held
  to: a value with no system equals the value of an attested identifier, and a `system|value`
  equals an attested pair. That code is the provider's own sending-system code turned round, the value its
  Subscription's filter named. From shn-gateway v1.18.0 a ClaimResponse that names no
  `applicationReceiverCode` is checked no further: PAS 2.0.1 and 2.1.0 define no such extension,
  and at 2.2.1 the receiver code is optional. The notification address the payer's gateway minted
  for the one Subscription holds the notification to its subscriber, and the payer's system chose
  the decision by that Subscription's own filter, as it would talking to the provider directly.
  Before v1.18.0 a ClaimResponse naming none was refused `403` on authority, as was a notification
  carrying no ClaimResponse.
- **The decision.** This leg names its patient, the one its ClaimResponse names, for the leg's
  token and its Audit Plane record, so a notification whose content carries no ClaimResponse
  cannot be carried on it: from shn-gateway v1.18.0 it is refused `422` on authority, the patient
  unidentifiable (PAS 2.2.1 requires each notification to carry a complete PAS Response Bundle,
  its ClaimResponse included).
- **The patient.** From shn-gateway v1.16.0 each ClaimResponse's `patient`, wherever it sits, is
  read by the identity rules a PAS answer is read by: a relative reference resolves against the
  `fullUrl` of its own entry, a `urn:uuid` or `urn:oid` reference to the entry whose `fullUrl` it
  is (FHIR R4's Bundle rule) and names that Patient's id, and one that no entry resolves binds by
  the `Patient/<id>` it names, whatever IG line the pair speaks. The first decision's first
  ClaimResponse's patient is the leg's, bound by the member that id names, in the order every PA
  leg binds one: the payer's own member when its system of record holds it (and, where the
  payer requires known members, refused `400` as unknown when it does not); otherwise the
  identifier derived from the member and the demographics of the Patient entry that
  ClaimResponse's reference resolves to (that entry itself, never another object stating its
  `fullUrl`, nor a resource contained in it), or, where that reference resolves at the payer's
  stated base to `Patient/<id>`, of the one Patient of its decision written under a urn with that
  id, its `resourceType` and `id` read in any case (a urn-written Patient is at the stated base; two such Patients are neither the leg's, and
  both are listed), when that Patient carries a birth date and a family name (`birthDate`, `name` and `family` read as FHIR spells them, as every leg's binding reads them); otherwise (it resolves
  to a Patient without them, or to no Patient entry) the identifier derived from the member id
  alone. Only in that last case is the notification as a whole read, and only for whether the
  member's number is a Coverage party's, which is refused `422` (the patient cannot be
  identified). Every name that Patient is read under (its `fullUrl`, its id and its member
  identifiers) is the leg's patient. Every other patient the notification names, every member
  name and `resourceType` read in any case, is carried on the involved list: every Patient it
  carries, anywhere, a Coverage's party (its `subscriber`, `policyHolder` or `payor`) aside, is
  one person, listed once and bound once from itself (one with no id named by its `fullUrl`, or
  its place in the notification when it has none). A Patient reference, a Coverage's party
  slots aside, names the Patient at its exact identity, or, failing that, the one Patient read
  under the name it states at the base its identity is at (a Patient whose `fullUrl` is a urn
  at the payer's stated base, the server the notification came from), as the leg's own
  Patient's names do
  (a name two Patients answer to names neither); a `urn:uuid` or `urn:oid` reference resolves
  among the entries of the Bundle that holds it, then outward through each Bundle enclosing it,
  never in a sibling Bundle. One that names no Patient, or only a Coverage's party, is an
  identity of its own, bound from the resource it sits in (from the whole notification for its
  own members). Inside a decision (a bare ClaimResponse at the `fullUrl` of the entry carrying
  it when that ends in `/ClaimResponse/<its own id>`, else at the payer's stated base), every
  reference resolves by that decision's own
  graph, as a PAS answer's does and as the leg's patient is bound: a relative reference against
  its entry's RESTful `fullUrl`, under a URN entry to the one entry whose RESTful identity ends
  in it, and, where the graph resolves nothing, by the `Patient/<id>` it names against the
  payer's stated base, the server the notification came from. Outside any decision (a
  SubscriptionStatus parameter, the Bundle's own members, an entry outside any decision), a
  relative reference resolves by FHIR R4's Bundle rule: against the base of the entry it sits in
  when that entry's `fullUrl` is RESTful, and otherwise (a URN `fullUrl`, an entry that states
  none, or outside any entry) against the stated base. A reference is the leg's patient
  exactly when it resolves to the leg's patient's identity (under any name that Patient is read
  under, at that base), and references that resolve to different identities name different
  patients. Two Patients the notification carries under one member id, anywhere
  (another entry, a nested Bundle, a contained resource), are two patients, each bound from its
  own resource and named on the involved list as its own identity.
- **The decision's shape.** From shn-gateway v1.16.0 each decision that is a PAS Response Bundle
  is held to the graph rules a PAS answer is read by (one ClaimResponse, a `collection`, entries
  with usable identities, and every reference resolving as the line requires) at the PAS lines
  the payer declares its own system speaks (its gateway's `PAYER_DAVINCI_CONTRACT_VERSIONS`), or,
  when it declares none, at any line the decision could be on (2.0.1, 2.2 and 2.1, the
  notification stating none). It passes when any of those lines accepts
  it, and is refused only when it meets none; the refusal names each line tried and its failure.

| Refusal (from shn-gateway v1.16.0) | Status | Recorded |
|---|---|---|
| From shn-gateway v1.16.0, a ClaimResponse anywhere in the notification whose `applicationReceiverCode` names an identifier not attested for the provider, or names one by a value that is not a string or with a `value[x]` beside its `valueString` (before v1.18.0, also one that names no `applicationReceiverCode`, and a notification with no ClaimResponse); from v1.18.0 also a ClaimResponse whose extensions, or its TransmissionIdentifiers extension's own, are not an array of objects; or one holding an object whose `resourceType` is not a string with a value, so which resource it is cannot be read. Checked before the patient: a decision that would meet this row and the next is refused here | `403` | `authority` |
| From shn-gateway v1.16.0, a decision whose patient the network cannot identify: from v1.18.0 a notification whose content carries no ClaimResponse; a ClaimResponse, anywhere in the notification, naming no patient or one that resolves to no Patient, an entry after the SubscriptionStatus whose resource is neither a Bundle nor a ClaimResponse, or a defect that touches the binding (a ClaimResponse entry the network cannot read, a patient resolving to an identity an entry it cannot read claims, or two entries claim, a Patient it cannot read carrying the patient's id, or any entry it cannot read that the binding would draw on, given the decision as sent: a Patient carrying the member's demographics, by its id or its member identifier, or a Coverage, contained or not, that would make the member's number a party's) | `422` | `authority` |
| From shn-gateway v1.16.0, a decision larger than the gateway reads within its own limit, so its patient cannot be bound within that limit | `422` | `authority` |
| From shn-gateway v1.16.0, a notification the provider's gateway cannot make E-22 on, since it cannot be read one way only (JSON with a lone surrogate in a string, say), refused `400` on fidelity at both gateways | `400` | `fidelity` |
| From shn-gateway v1.16.0, a notification that names more than one patient, at the levels that refuse `patient.mixed` (`strict`): ClaimResponses naming more than one patient, any patient on its involved list that binds otherwise than the leg's patient, or a decision naming a subject that is not its ClaimResponse's patient by the subject rule a PAS answer is held to at the line the decision is read at; at `none`, `observe` and `structural` it is carried, each other patient on the involved list; a patient on the involved list that the payer's own system of record cannot answer for is no second patient: the check cannot finish, recorded as an unavailable `patient.mixed` finding (at `observe` and `structural`, the notification carried), and at `strict` the notification is refused with that system's failure as its status and message (`503` when it is unavailable, `502` otherwise), not `patient.mixed`'s `422` | `422` | `conformance` (`patient.mixed`) |
| From shn-gateway v1.16.0, a decision that is a PAS Response Bundle and meets the graph rules a PAS answer is read by at none of the PAS lines the payer declares its system speaks, or of any line it could be on (2.0.1, 2.2, 2.1) when it declares none (a Bundle that is not a `collection`, two ClaimResponses, an entry without a usable identity, a nested Bundle, a reference that does not resolve), the refusal naming each line and its failure, at the levels that refuse `answer.shape` (`structural` and `strict`); at `none` and `observe` it is carried | `422` | `conformance` (`answer.shape`) |

From shn-gateway v1.16.0 a provider's gateway takes `pas-subscription-notify` under the same
setting as the signal leg, `PROVIDER_PAS_SUBSCRIPTION`, and delivers it as it delivers a signal,
the sealed values opened and the endpoint held to the delivery rule, with one registered edit,
and carries its endpoint's answer back as the endpoint answered:

| Edit (from shn-gateway v1.16.0) | When | What changes |
|---|---|---|
| E-22 `pas-notified-return-rekey` (from shn-gateway v1.16.0) | every PAS decision notification it delivers, when the payer that sent it takes the documentation submission | E-10's change, on the notified decision: each PAS Task's `payer-url` input written as a `valueUrl`, found by its type coding, becomes the gateway's own documentation return path for that payer, so the documentation the provider sends there stays on the network. Made even where a signature covers the `payer-url` (Signatures, §7a.4); that signature then no longer verifies in the provider's copy. A `payer-url` in any other form, or a payer that does not take the submission, is carried as sent and recorded. A notification it cannot read one way only is refused, never carried. Named in `X-SHN-Edited`, with `; signed="<carriers>"` where a signature covered it. |

From shn-gateway v1.16.0 it refuses a message on the leg that is not a notification of the PAS
topic with content `403` on authority, one reaching a gateway whose `PROVIDER_PAS_SUBSCRIPTION`
is unset `422` on routing, and one it cannot read one way only, so cannot make E-22 on, `400` on
the fidelity of SHN's own edit, as the payer's gateway refuses it, each with nothing delivered.

The Smart Gateway additionally *honors* a well-formed claim it can both
natively build and validate for (native ∩ laned);
this SDK's published `Responder` does not do per-line content negotiation, so
it decodes and tolerates the claim without acting on it.

**A claim the receiver cannot honor.** A Smart Gateway that decodes a
request-frame `contractVersion` claim answers at that line only when it can
*both* build and validate there. From shn-gateway v0.62.0, by default, it
otherwise carries the request to its participant and answers it as it answers a
bare request (below), as if the two participants were integrated directly, and
records the difference (§8.6). It refuses the leg, before any application logic
runs and naming what it does speak, only when its participant sets
`REQUIRE_SHARED_LINE=true`, and a claim on a version-neutral leg is ignored at
every setting. Before v0.62.0 every such claim was refused. The refusals, each
a `422`:

- **Unknown / unbuildable line.** The claimed token is not in the receiver's
  native set for that leg's contract (a token of another contract included;
  from shn-gateway v0.62.0 it is carried like any other) — e.g. a peer claims
  `pa.pas@3.0`:
  `request declares contract version pa.pas@3.0, which this gateway cannot build for leg pas-claim (it speaks pa.pas@2.0,pa.pas@2.1,pa.pas@2.2)`.
- **Native but unlaned.** The receiver *can* build the line but has no
  `$validate` lane configured for it, so it cannot certify its own answer —
  it refuses rather than answer unvalidated:
  `request declares contract version pa.pas@2.2 but this gateway has no FHIR validator lane for line 2.2 — refusing to answer at an unvalidatable line`.
  Releases before shn-gateway v0.57.0 end the reason with an internal reference
  in parentheses.
  One `$validate` server hosts exactly one version of a given IG, so a line
  without its own lane genuinely cannot be validated on another line's.
- **Claim on a version-neutral leg.** `coverage-eligibility` carries no
  contract-version token (§8.6). Before shn-gateway v0.62.0 a frame that
  claimed one on that leg was refused as malformed; from shn-gateway v0.62.0
  the claim is ignored, as an answer's stamp on such a leg is.

From shn-gateway v0.57.0 each of these refusals, like a request frame that
does not decode (`400 request frame decode failed`) or that names an operation
on a leg defining none (`400 operation header is not defined for this
transaction type`), is framed as the gateway's answer, with `200` to the Hub,
as a leg handler's refusal is (§6.2). Earlier releases wrote them bare, and the
Hub reported its failed forward.

A **bare** request (or a framed one carrying no claim) is never refused: the
receiver symmetrically recomputes the line the originator would have selected —
the sender's declared set × the receiver's declared set, highest common line,
falling back to the receiver's own canonical line for a silent sender — so a
pre-request-frame or version-neutral sender is answered exactly as before. A
recomputation that would *refuse* degrades to the receiver's canonical line
instead: the originator already made the routing decision, and refusing an
in-flight leg on the receiving side would break the declared-set change window
described in the gateway's `docs/CONFIGURATION.md`.

---

## 7. Worked example — eligibility round-trip

This example mirrors the canonical round-trip + authorize sequence the Smart
Gateway implements.

### Actors and frames

| Actor | Holder ID | Role | Frame |
|---|---|---|---|
| Provider gateway | `my-provider` | `provider` | Request: `provider-tpo` |
| Payer gateway | `acme-payer` | `payer` | Response: `payer-coverage` |

`transactionType`: `coverage-eligibility`
Request operation: `eligibility-inquiry`
Response operation: `eligibility-response`

### Step-by-step

**Step 1 — Identify the patient**

Obtain the patient's network identifier (the `subjectPCI` of Step 4) from
`shnsdk.ResolvePCI`, passing the member's identifier and demographics as your system of
record holds them; the Smart Gateway does this through its system-of-record connector. Treat
the result as an opaque string: carry it as the SDK returns it and as tokens name it, and do
not parse it, reimplement how it is produced, or depend on its format beyond the `pci:`
prefix. How it is produced is internal to the network and may change. From shn-sdk v1.15.0 a
blank member identifier (empty, only whitespace, or a bare `Patient/`) names no patient:
`ResolvePCI` returns `""` for it, which is no identifier, and `ResolvePCIStrict` refuses it
with `ErrBlankMember`; refuse such a member as a failed read, never as a member your system
of record does not hold. For a member its system of record does not hold, the Smart Gateway
gives the patient an identifier of its own; that is internal to the gateway, and a
participant building its own gateway has no SDK call for it. From shn-gateway v0.55.0 that
identifier never equals the identifier of a member the system of record holds; earlier
releases could give such a member a held member's identifier.

That identifier depends on the member's number and on the birth date and family name of the
member's own Patient the request carries. From shn-gateway v1.17.0, that Patient is the one the
leg's subject reference resolves to inside the request (on this leg, the Patient
`CoverageEligibilityRequest.patient` names), and another Patient the request carries for the
member never changes the identifier. A subject Patient without a birth date and family name is
identified by the member number alone; a request that also carries another person under the
member's number (a coverage's subscriber, policyholder or payor) is then refused `400 cannot
identify the patient: …`. A request whose subject reference resolves to no Patient it carries
is identified from the Patients it carries for the member, as before: one that carries no such
Patient, or several that disagree, is identified by the member number alone. So a payer that
issues family-level member numbers (a dependent sharing the subscriber's number) must expect
such requests, from different members of one family, to share one patient identity on the
network. To avoid it, send the member's own Patient, with its birth date and family name, as the
leg's subject on every leg.

**Step 2 — Generate a correlation ID**

A cryptographically random 32-hex-character string (16 bytes of `crypto/rand`,
hex-encoded). The correlation ID is minted **before** calling `/authorize` so the
token is bound to the exact envelope it will ride in.

```
correlationId = "8f3d9a1c4b7e2d5f..."
```

**Step 3 — Seal the request payload FIRST (seal-then-authorize)**

Look up `acme-payer` in your local registry copy (loaded from `manifest.json`) to
get its `EncPub`. Seal the payload **before** authorizing so the token can bind
THIS exact ciphertext. Build the metadata without `authzToken` for now (you
will set it after the token is minted in Step 4).

```
meta = Metadata{
  sender:          "my-provider",
  recipient:       "acme-payer",
  transactionType: "coverage-eligibility",
  authorityFrame:  "provider-tpo",
  consentRef:      "",             // empty — not a federated query
  authzToken:      "",             // filled in after Step 4
  timestamp:       "2026-06-06T13:55:01Z",
  correlationId:   "8f3d9a1c4b7e2d5f...",
}

envelope    = Seal(meta, cerJSON, acmePayer.EncPub)
payloadHash = sha256hex(envelope.ciphertext)
            → "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
```

Where `cerJSON` is a valid `CoverageEligibilityRequest` FHIR resource (conformant
to US Core; see §8). The `payloadHash` value above is illustrative (it stands in
for the `sha256hex` of the real, randomized sealed-box ciphertext, which differs
every run); the same value reappears in the `/authorize` request and the minted
token below.

**Step 4 — Obtain an authorization token bound to that ciphertext**

```
POST {authz}/authorize
X-Holder-Assertion: base64(json({
  "holderId": "my-provider",
  "audience": "authz",
  "issuedAt": "2026-06-06T13:55:00Z",
  "expiry":   "2026-06-06T14:55:00Z",
  "jti":      "<fresh unique id>",
  "sig":      "<ed25519 sig>"
}))
Content-Type: application/json

{
  "frame":         "provider-tpo",
  "operation":     "eligibility-inquiry",
  "subjectPCI":    "pci:a1b2c3d4e5f6a1b2c3d4",
  "correlationId": "8f3d9a1c4b7e2d5f...",
  "payloadHash":   "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
}
```

Response (200):

```json
{
  "token": {
    "operation":     "eligibility-inquiry",
    "scope":         "eligibility-only",
    "subject":       "pci:a1b2c3d4e5f6a1b2c3d4",
    "frame":         "provider-tpo",
    "correlationId": "8f3d9a1c4b7e2d5f...",
    "holder":        "my-provider",
    "payloadHash":   "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
    "expiry":        "2026-06-06T14:55:00Z",
    "signature":     "<base64>"
  }
}
```

The minted token's `payloadHash` equals the one you sent in the `/authorize` body,
which is `sha256hex` of the ciphertext sealed in Step 3 — the token now binds THIS
payload.

**Step 5a — Stamp the token into the sealed envelope**

Set `meta.authzToken = json(token)` on the envelope you sealed in Step 3 (the
ciphertext does not change — the token rides in the cleartext metadata). The
envelope is now ready to route.

**Step 5b — Route through the Hub**

```
POST {hub}/route
X-Holder-Assertion: base64(json({
  "holderId": "my-provider",
  "audience": "hub",
  "issuedAt": "2026-06-06T13:55:01Z",
  "expiry":   "2026-06-06T14:55:01Z",
  "jti":      "<fresh unique id>",
  "sig":      "<ed25519 sig>"
}))
Content-Type: application/json

<JSON-encoded envelope>
```

**Step 6 — Receive and verify the response envelope (synchronous)**

The Hub returns the payer's response envelope directly in the HTTP body (200 OK).
The response leg seals a *new* ciphertext (the `CoverageEligibilityResponse`), so
the payer sealed-then-authorized it the same way: its token's `payloadHash` is the
`sha256hex` of the response ciphertext, which you recompute and check strictly per
§4.4.

Verify the response token using `VerifyBound`:

```
VerifyBound(
  respToken,
  authzPub,          // from manifest.json
  now,
  wantFrame:         "payer-coverage",
  wantOp:            "eligibility-response",
  wantCorrelationID: "8f3d9a1c4b7e2d5f...",   // same as request
  wantHolder:        respEnv.metadata.sender,   // must be "acme-payer"
  wantSubject:       "pci:a1b2c3d4e5f6a1b2c3d4", // same pci as request (response leg)
  wantPayloadHash:   sha256hex(respEnv.ciphertext), // STRICT — see §4.4
)
```

`wantPayloadHash` is the `sha256hex` you compute over the response ciphertext you
received; `VerifyBound` rejects the leg unless it equals `respToken.payloadHash`
(an empty want or empty token hash is rejected). For the illustrative response
ciphertext here this would be a distinct 64-hex value, e.g.
`b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9`.

From shn-sdk v1.16.0 the same check is `VerifyBoundWant`, with
`SubjectIs("pci:a1b2c3d4e5f6a1b2c3d4")` in place of `wantSubject` (§4.4).

Also assert:
- `respEnv.metadata.sender == "acme-payer"` (the holder we routed to)
- `respEnv.metadata.recipient == "my-provider"`
- `respEnv.metadata.transactionType` names the request's leg: `coverage-eligibility`,
  or, from shn-gateway v1.0.0, `pa.coverage-eligibility` from a requester that sent that name (§4.3)
- `respEnv.metadata.correlationId == "8f3d9a1c4b7e2d5f..."`

**Step 7 — Decrypt and parse the response payload**

```
payload = Open(respEnv, myProviderEncPub, myProviderEncPriv)
```

Validate the decrypted `CoverageEligibilityResponse` against US Core (§8), then
parse the `covered`/`not-covered` disposition.

---

## 7a. Prior-authorization — CRD → DTR → PAS

Prior-authorization is **three network legs in sequence**, each an independent
originate round-trip exactly like the eligibility leg in §7 (resolve → seal →
authorize-bound → route → verify-bound → open). Authority is evaluated **per leg**: a
fresh per-leg correlation id, a fresh `payloadHash`-bound token, per-operation
(no standing capability). The frame is always `provider-tpo` on the
request leg and `payer-coverage` on the response leg.

### 7a.1 The leg sequence

| Leg | `transactionType` | Request `operation` | Response `operation` | What it does |
|---|---|---|---|---|
| **CRD** | `crd-order-select` | `crd-order-select` | `crd-cards` | Provider proposes the order (ServiceRequest + Coverage); payer returns a CDS Hooks response. Da Vinci CRD carries the coverage information as an `update` system action on the order (cards are for text a person reads). If **no PA is required** the round-trip is **terminal here** — DTR/PAS never run. |
| **DTR** | `dtr-questionnaire-fetch` | `dtr-questionnaire-fetch` | `dtr-questionnaire` | Provider fetches the questionnaire the CRD coverage information advertised (by canonical URL); the response is the Da Vinci `$questionnaire-package` output: the output `Parameters` (profile `dtr-qpackage-output-parameters`) whose package parameter (`return` or `PackageBundle` at DTR 2.0.1, `PackageBundle` at 2.1.0, `packagebundle` at 2.2.0) holds the collection Bundle, or that collection Bundle bare (the questionnaire plus its dependent Libraries/ValueSets) — extract the Questionnaire (`ExtractQuestionnaireFromPackage` reads either shape), then fill it **locally** from its own clinical data. |
| **PAS** | `pas-claim` | `pas-submit` | `pas-response` | Provider submits the Claim bundle (the filled QuestionnaireResponse + ServiceRequest); payer adjudicates and returns a ClaimResponse. |

Two guards a conformant client MUST honour:

- **No-PA short-circuit.** If the CRD coverage information says PA is not required, return
  `no-pa-required` and stop. Do not run DTR/PAS.
- **Canonical-substitution guard.** The questionnaire fetched in the DTR leg MUST be
  the exact canonical the CRD coverage information advertised; reject the exchange if the payer
  returns a different questionnaire.

Profiles per leg are in §8.2; the operation/frame rows are the CRD/DTR/PAS entries in
§4.3.

### 7a.2 Outcome vocabulary (`PriorAuthResult.Outcome`)

| Outcome | Meaning | Status |
|---|---|---|
| `approved` | Claim adjudicated approved; a non-empty `PreAuthRef` (and `validUntil`) is returned | Implemented |
| `no-pa-required` | The CRD leg determined no PA is needed (terminal at leg 1) | Implemented |
| `pended` | Adjudication pending (needs review); resume via ClaimUpdate (§7b) | Implemented |
| `denied` | Claim denied (a reviewActionCode `A3` "Not Certified" — the code this network's own PAS producer emits; the parser also accepts the reference payer's observed `A2` denial shape; carries the denial rationale) | Implemented |
| `not-covered` | The CRD leg said the plan does not cover the service, and the request did not set `ProceedOnNotCovered`, so no DTR or PAS leg ran (terminal at leg 1). Distinct from `no-pa-required`; with `ProceedOnNotCovered` the claim is submitted without a questionnaire to obtain the payer's formal determination | Implemented |

A client parsing a ClaimResponse that carries none of the explicit outcome signals
gets an error rather than a silent mis-parse — the parser never infers an outcome
from an ambiguous shape.

An `approved` result may also carry `Partial:true` (+ `Disposition`, the payer's own
disposition/display text): X12 306's `A2` means "Certified – partial", so a
reviewActionCode `A2` that arrives WITH an authorization number parses as an approval,
not a denial — `Partial` distinguishes it from a full `A1` certification. `A2` without a
number still parses as `denied` (the observed reference-payer shape above); `A3` is
always an unconditional denial. No producer on this network emits `A2` with a number
today, so a partner should not expect to observe `Partial:true` from this network's
current deployments — the field exists for spec-conformant callers/payers that do.

### 7a.3 One call vs. the manual leg-by-leg path

The Go SDK runs the whole sequence in one call. This drives `MBR-D-UC04` (a `G0151`
home-health PT order) — the reference payer pends this family on first submit, so this
call returns `pended`, not `approved`; §7b resumes it:

```go
res, err := id.RunPriorAuth(ctx, httpClient, endpoints, payer, shnsdk.PriorAuthRequest{
    Member: "MBR-D-UC04", DOB: "1958-12-19", Family: "Okereke",
    ProcedureSystem:  "http://www.cms.gov/Medicare/Coding/HCPCSReleaseCodeSets",
    ProcedureCPT:     "G0151",
    ProcedureDisplay: "Services of a qualified physical therapist in the home health setting, each 15 minutes",
    DiagnosisICD10:   "I63.9",
    NPI:      orderingNPI,  // the ordering practitioner
    Patient:  patientJSON,  // your Patient resource for the member (its id is the member id)
    Coverage: coverageJSON, // your Coverage search result: the member's Coverage and its payor Organization
    Provider: providerJSON, // your Organization or PractitionerRole record for the requester, with its NPI
    ClaimFacts: facts,      // your statement of the claim's type, priority, category, place of service, request type
    ProceedOnNotCovered: true,
})
// res.Outcome == "pended", res.Resume != nil (resume via ResumePriorAuth, §7b, to reach "approved")
```

Four fields are required, and without any of them `RunPriorAuth` refuses before it sends
anything: `Patient` (your Patient resource for the member, whose id is the member id),
`Coverage` (your Coverage search result: a searchset Bundle with the member's Coverage and the
payor Organization it names), `NPI` (the ordering practitioner, sent as `userId`
`Practitioner/<NPI>`) and `Provider` (your record for the party requesting the authorization).
Your Patient record must also carry an identifier whose value is the member id: its `system`
is the member identifier system the claim carries (`PriorAuthRequest.MemberIDSystem`, when
set, must equal it). A Patient without one is refused at the PAS leg, after the coverage check and the
questionnaire request have been sent.
The coverage check is built from these records with `BuildCRDRequest` and names no FHIR server.
`Hook` chooses its hook: `order-sign` (the default: the order is signed and goes on to prior
authorization) or `order-select` (the order is still being chosen; the request selects it).

**The claim's request facts are yours to state** (from shn-sdk v0.62.0, Breaking).
`ClaimFacts` (`shnsdk.PASClaimFacts`) carries five codings the PAS Claim states and only the
requester can state: `ClaimType` (`Claim.type`, from `http://terminology.hl7.org/CodeSystem/claim-type`),
`Priority` (`Claim.priority`, e.g. `http://terminology.hl7.org/CodeSystem/processpriority` `normal`),
`ServiceCategory` (`Claim.item.category`, an X12 1365 service type), `PlaceOfService`
(`Claim.item.location[x]`, a CMS place-of-service or NUBC type-of-bill code) and `RequestType` (the item's
X12 1525 request type). Each is carried onto the Claim as you state it. The builders hold
no defaults and read none of them from the order: no published mapping derives them from
a ServiceRequest, DeviceRequest or Encounter. Which ones are required follows the PAS
Claim profile at the line: type, priority and category at every line; place of service
and request type from PAS 2.1. At 2.0 both are optional (`Claim.item.location[x]` and the
item's `requestType` extension, `extension-serviceItemRequestType`, are 0..1): each is carried
when you state it and omitted when you do not. A required fact you do not state (or state as JSON `null`) is refused
before anything is sent — `RunPriorAuth` refuses before its first leg — with an error
wrapping `shnsdk.ErrPASClaimFactAbsent` that names the element;
`shnsdk.CheckPASClaimFactsAtLine` answers the same refusal without building anything. Earlier releases wrote the same
constants on every request (`professional`, priority `normal` without a system, X12 1365
`1`, place of service `11`, request type `IN`); a caller that relied on them now states
its own. The discovery descriptor's persona `order` block states each test persona's facts
(`claimType`, `priority`, `serviceCategory`, `placeOfService`, `requestType`), and
`DiscoveryOrder.ClaimFacts()` turns them into `PASClaimFacts`.

From shn-sdk v0.62.0, an amendment (`BuildConformantClaimUpdateBundleExact`) also takes `CertificationType` (the X12
1322 kind of amendment, required from PAS 2.1; at 2.0, where the Claim allows it 0..1 on the
item, carried when stated and omitted when not) and `PriorClaim` (the submission you
recorded, read off the bytes you sent with `shnsdk.PASPriorClaimOf`). From shn-sdk
v1.1.0 the record is your submitted Claim as you sent it
(`PASPriorClaim.Claim`, required): at PAS 2.1 and 2.2 the prior-Claim entry is that Claim,
carried as sent (the same JSON in the bundle's compact encoding, which writes `<`, `>` and
`&` in strings as `\u003c`, `\u003e` and `\u0026`; a submission the SDK built is already in
that form, so its bytes are unchanged; a PAS 2.0 amendment carries no prior-Claim entry),
and at every line the builder derives the PAS `infoChanged` item marker from its items (see
§7b.2); you state no marker. A record that cannot be carried as you sent it refuses the
amendment (`ErrPASPriorClaimNotCarried`, the fidelity of SHN's own edit): one with no Claim
(every record shn-sdk v1.0.0 or earlier wrote), whose Claim has no id or no items or names
another submission, or, from PAS 2.1, whose id is the amendment's own Claim id, which
references what the amendment's bundle does not carry, or whose bytes a step of the build
would change. From shn-sdk v1.3.0, `CheckPASSubmittedFactsCarriedAtLine` reports, before anything
is sent, a reference stated in a submission's facts that no amendment's bundle can resolve. `Pend`
(optional) is the payer's
pended answer: the attached answer is linked to the items it asks the answer for (§7b.2). A submission's certificationType
is X12 1322 `I` Initial, a fact of the operation, written from PAS 2.1. The derived
`infoChanged` marker compares an item's certificationType only when the submitted item and
the amendment's item both state one: a different kind marks the item `changed` (as the PAS
2.2.1 Claim-HomecareAuthorizationUpdateExample marks its cancelled item), and a kind stated
where the submission stated none (a PAS 2.0 submission states none) marks nothing by itself. `ResumePriorAuth` takes the
claim facts and the submission from the resume handle (`claimFacts`, `submission`) and
amends at PAS 2.0, the line `RunPriorAuth` submits at, where an amendment states no
certificationType; a handle written before v0.62.0 lacks them and is refused.

Note there is no `Clinical` field set. The reference payer's verdict for this family is
a function of the order's HCPCS code, not of the DTR answers, and `RunPriorAuth` only
auto-fills the one worked-example questionnaire it ships fixture logic for
(`SupportedQuestionnaireCanonical`, the CPT-coded lumbar-MRI questionnaire from an
earlier worked example — never something a real payer's own questionnaire canonical
matches). For every other canonical — including every questionnaire the reference payer
itself advertises — `RunPriorAuth` submits an honest **zero-answer
`QuestionnaireResponse` shell** (`status: "in-progress"`, no `item[].answer`) naming
exactly the canonical fetched, rather than inventing clinical content. A production
integration puts real fill logic — a clinician or an operated SDC `$populate` engine —
behind that step (see `docs/PREVIEW.md` §3a).

A non-Go participant (or a Go participant that needs to inspect/modify an intermediate
resource) drives the same three legs **manually** using the exported SDK builders and
parsers as the escape hatch. The function below is that path in Go. `send` stands for your
own originate round-trip for one leg (§6.1, §7): seal the body, authorize the leg bound to
that ciphertext, `POST {hub}/route`, verify the answer and open it, framing the request
(§6.3) when the payer declares `requestFrames`. Its `operation` argument, when set, is the
request frame's `operation` header; its `correlationID` argument, when set, is the
envelope's `correlationId` (a fresh one otherwise). The `payloadHash`-bound token is minted
per leg. Every record it takes is your own, read from your system: `coverageJSON` is your
Coverage search result for the member, and `memberCoverageJSON` and `payerOrgJSON` are the
Coverage and the payor Organization it holds.

```go
// legSender is your own originate round-trip for one leg (§6.1, §7).
type legSender func(transactionType, requestOp, responseOp, correlationID, operation string, body []byte) ([]byte, error)

func manualPriorAuth(send legSender, payer shnsdk.Payer, member, memberIDSystem, orderingNPI, hookInstance, claimCorrelation string,
	orderID, entryUUID string, orderJSON, patientJSON, coverageJSON, memberCoverageJSON, payerOrgJSON, providerJSON []byte,
	clinical shnsdk.ClinicalContext, facts shnsdk.PASClaimFacts, now time.Time) (shnsdk.PriorAuthResult, error) {
	patientRef := "Patient/" + member
	coverageRef := "Coverage/" + member

	// LEG 1 — CRD. orderJSON is your ServiceRequest for the order, held under orderID
	// (for example BuildServiceRequestCoded's output, stored with an id). The entry's
	// fullUrl is absolute, as FHIR R4 requires: entryUUID is a UUID you mint for the
	// entry, never the order's id (a payer that parses with HAPI would take
	// urn:uuid:<the order's id> as the order's id).
	draftOrders, err := json.Marshal(map[string]any{"resourceType": "Bundle", "type": "collection",
		"entry": []map[string]any{{"fullUrl": "urn:uuid:" + entryUUID, "resource": json.RawMessage(orderJSON)}}})
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	crdReq, err := shnsdk.BuildCRDRequest(shnsdk.CRDRequestInputs{
		Hook: "order-sign", HookInstance: hookInstance, UserID: "Practitioner/" + orderingNPI,
		DraftOrders: draftOrders, Patient: patientJSON, Coverage: coverageJSON,
	})
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	crdResp, err := send("crd-order-select", "crd-order-select", "crd-cards", "", "", crdReq)
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	obs, err := shnsdk.ParseCRDResponse(crdResp) // every order and coverage-information value, exactly as sent
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	cov, ok := obs.Primary()
	switch {
	case !ok:
		return shnsdk.PriorAuthResult{}, errors.New("the CRD response carries no coverage information")
	case cov.Covered == shnsdk.CoveredNotCovered:
		// RunPriorAuth with ProceedOnNotCovered submits the claim instead, with no questionnaire.
		return shnsdk.PriorAuthResult{Outcome: "not-covered"}, nil
	case !cov.PARequired():
		return shnsdk.PriorAuthResult{Outcome: "no-pa-required"}, nil
	case !cov.NeedsDTR():
		return shnsdk.PriorAuthResult{}, errors.New("the coverage information requires PA but names no questionnaire")
	}
	canon := shnsdk.StripCanonicalVersion(cov.Questionnaires[0])

	// LEG 2 — DTR: the $questionnaire-package input, sent as a framed operation.
	if !shnsdk.SupportsRequestFrameV1Op(payer.RequestFrames) {
		return shnsdk.PriorAuthResult{}, shnsdk.ErrFramedDTRUnsupported // §6.3
	}
	pkgIn := shnsdk.QuestionnairePackageInputs{
		Coverages:      [][]byte{memberCoverageJSON}, // RunPriorAuth sends it with the id coverage-<member>
		Questionnaires: cov.Questionnaires[:1],       // exactly as the payer stated it, |version kept
		Referenced:     [][]byte{payerOrgJSON},       // so the payer can resolve the Coverage's payor
	}
	for _, o := range obs.Orders { // the order Primary read: the payer's updated order, if any, and its assertion id
		if len(o.Coverage) > 0 {
			if len(o.Order) > 0 {
				pkgIn.Orders = [][]byte{o.Order}
			}
			pkgIn.Context = o.Coverage[0].CoverageAssertionID
			break
		}
	}
	pkg, err := shnsdk.BuildQuestionnairePackageParameters("2.0", pkgIn)
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	dtrResp, err := send("dtr-questionnaire-fetch", "dtr-questionnaire-fetch", "dtr-questionnaire",
		"", shnsdk.FrameOperationQuestionnairePackage, pkg.Body)
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	qJSON, err := shnsdk.ExtractQuestionnaireFromPackage(dtrResp)
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	fetched, err := shnsdk.ParseQuestionnaireURL(qJSON)
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	if fetched != canon { // canonical-substitution guard
		return shnsdk.PriorAuthResult{}, fmt.Errorf("the payer returned questionnaire %q, not the advertised %q", fetched, canon)
	}
	qc := shnsdk.QRContext{PatientRef: patientRef, CoverageRef: coverageRef, OrderRef: "ServiceRequest/" + orderID, Authored: now}
	var qrJSON []byte
	if fetched == shnsdk.SupportedQuestionnaireCanonical {
		qrJSON, err = shnsdk.FillQuestionnaire(qJSON, clinical, qc)
	} else {
		qrJSON, err = shnsdk.BuildQuestionnaireResponseShell(qJSON, qc) // an honest zero-answer shell
	}
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}

	// LEG 3 — PAS, made under the payer your own Coverage names.
	payerID, err := shnsdk.ParseCoveragePayer(coverageJSON, nil)
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	bundle, err := shnsdk.BuildConformantClaimBundleExact(shnsdk.ConformantClaimInputs{
		QR: qrJSON, SR: orderJSON, Provider: providerJSON, Coverage: coverageJSON, Insurer: payerOrgJSON,
		PatientRef: patientRef, CoverageRef: coverageRef, MemberID: member, MemberIDSystem: memberIDSystem,
		Corr: claimCorrelation, Created: now, Payer: payerID,
		AbsoluteRefs:  true,  // as RunPriorAuth sends it
		PASClaimFacts: facts, // your own statement of the request; a required one absent refuses the build
	})
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	// The envelope's correlationId is the Claim's own correlation, so the payer keys
	// the authorization on it and an amend's Claim.related binds (§6.1a, §7b.2).
	pasResp, err := send("pas-claim", "pas-submit", "pas-response", claimCorrelation, "", bundle)
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	pended, needed, err := shnsdk.ParsePendedResponse(pasResp)
	if err != nil {
		return shnsdk.PriorAuthResult{}, err
	}
	if pended { // resume per §7b
		return shnsdk.PriorAuthResult{Outcome: "pended", NeededItems: needed}, nil
	}
	return shnsdk.ParseClaimResponse(pasResp) // approved or denied
}
```

`memberIDSystem` is the system of the member identifier your Patient record carries
(`RunPriorAuth` reads it from that record), and `claimCorrelation` a fresh random 32-hex id
(§5.1) that the Claim carries as its `urn:shn:correlation`. `ParseClaimResponse` refuses a
pending decision, so a PAS answer is read with `ParsePendedResponse` first (§7b.1). A payer
that does not declare `"v1op"` cannot receive the `$questionnaire-package` request; for such
a payer `RunPriorAuth` sends the deprecated older request (`BuildQuestionnaireFetchWithCoverage`), which a
Smart Gateway payer refuses (`400`, "names no operation", §6.3). `PreAuthRef` on an approved
outcome is the reference payer's own authorization number, shape `AUTH-NNNN`.

From shn-sdk v0.62.0, `facts` is your own statement of the request: the Claim's type,
priority, item category, place of service and request type, each a coding your system holds.
The build (`BuildConformantClaimBundleExact`, and `RunPriorAuth`) carries them as stated and
holds no default; one the PAS line requires that you do not state refuses the build
(`ErrPASClaimFactAbsent`). The Deprecated `BuildConformantClaimBundle` and
`BuildConformantClaimUpdateBundle` (and their `AtLine` forms) keep their shn-sdk v0.61.1
bytes, ignore these facts, and are removed in a later SDK release, named in that release's notes.

**The Coverage a PAS request carries.** `BuildConformantClaimBundle` and
`BuildConformantClaimUpdateBundle` (and their `AtLine` forms) carry your own Coverage record
for the member. Its `beneficiary` and `payor` name the request's Patient and payer Organization
entries. A `subscriber` or `policyHolder` naming the member is pointed at the same Patient
entry when it and the `beneficiary` name that Patient by a literal reference. From shn-sdk
v0.60.0, a `subscriber` or `policyHolder` naming the Coverage's
party is carried, not re-pointed: a dependent's Coverage often names the parent there, as a
contained `Patient` carrying only an MRN. The slot and the contained Patient travel inside the
Coverage with the same JSON values your record has; the builder re-encodes the Coverage as it
places it in the bundle (compacted, with `<`, `>` and `&` escaped), as it does every record it
carries. A contained Patient is the Coverage's party when its `id` is that of no other resource
in the Coverage's `contained` list, the Coverage's `subscriber` or `policyHolder` (or both)
names it by the slot's own `reference` member (`#<id>`), nothing else in the Coverage
references it (not the beneficiary, the payor, an extension, one inside the slot included,
another contained resource, or the party itself), it holds as a contained resource (it
contains nothing, and its `identifier`, if present, is a list), and every member the rule
reads is spelled exactly (no member of the slot names `reference` in another case, `Reference`
say; none of the party names `resourceType`, `id`, `contained` or `identifier` in another
case; and none of the Coverage names `resourceType`, `contained`, `subscriber` or
`policyHolder` in another case beside its own). `shnsdk.CoverageParty` is
that rule. A Coverage's party may also be a `Patient` entry of its own that only a Coverage's
`subscriber` or `policyHolder` names (`shnsdk.CoverageEntryParties`, from shn-sdk v1.3.0): named
by its exact `fullUrl` or by a relative reference that resolves to it against the Coverage
entry's base, never by id alone, and referred to by nothing else in the Bundle. The rule does not
check that the Coverage's `beneficiary` is the member; the checks of a request and an answer do,
and refuse another member as before. From shn-sdk v1.4.0 and shn-gateway v1.4.0 those checks
read such an entry as they read a contained party (§9, 2026-11-01), and these builders carry
one from `CoverageParties` (below). A reference the party makes to a record the request does not carry is refused. So
is such a reference anywhere else in a slot naming the party (an extension, an
`identifier.assigner`), and anywhere else in the Coverage outside its `contained` list; a
member named `reference` in another case counts as a reference there. From shn-sdk v1.4.0,
when the `beneficiary` names the member by a literal reference, a `subscriber` or
`policyHolder` naming another Patient record by a literal reference (a dependent's parent as a
record of its own) is carried from `CoverageParties`, your own
`Patient` records of the people the Coverage names who are not the member: that person's record
rides as a `Patient` entry of its own, as your record has it less `meta.profile`, and the slot
names that entry, so `shnsdk.CoverageEntryParties` names it the Coverage's party. The request is
refused (`shnsdk.ErrPASCoveragePartyNotCarried`, the fidelity of SHN's own build) when the
record cannot ride as it is: among other reasons, when you supplied no record of that person, or
more than one, when the record makes a reference or contains other resources, when the slot
names another version of the record than the one supplied, when a reference beside the slot's
own names a record the request does not carry, and when anything else in the request names that
person too. The Deprecated `BuildConformantClaimBundle` and `BuildConformantClaimUpdateBundle`
ignore `CoverageParties`. With a `beneficiary` naming no literal Patient, and for any other
`subscriber` or `policyHolder` (a `RelatedPerson`, an `Organization`), the slot is refused as
before. A
contained resource other than the party is carried as your record has it: the references it
makes are not checked. A Coverage record that repeats a member name in any object, exactly or
in another case, is refused, as is one that is not strict JSON. A `beneficiary`, `payor` entry,
`subscriber` or `policyHolder` whose only reference member is spelled in another case
(`Reference`) is refused: a reference is read by its exact name. So is a contained resource
whose `id` member is spelled in another case (`Id`). A request is refused before anything is
sent, naming the element.
A Smart Gateway reads the party as part of the Coverage, and carries and reads the answer to
such a request, from shn-gateway v0.61.0. An
earlier gateway's check of a PAS answer reads the contained parent as a second patient: at
`strict` it refuses an answer that retains the Coverage (as a `shnsdk.Responder`'s answer
does), and below `strict` it relays the payer's answer as sent but records no pend or decision
from it.

**CRD request and response builders.** `BuildCRDRequest(CRDRequestInputs{…})` builds
the CRD request from your own records: the hook your workflow fires (`order-select`,
`order-sign` or `order-dispatch`) and that hook's context, your `Patient` (required),
and your Coverage search result for the patient (a `searchset` Bundle, or `null` when
you hold none). Every resource travels as your exact bytes, and the request names no
`fhirServer` and no `fhirAuthorization`. CRD 2.2.1's request model marks both `1..1`;
the network omits them by design: the payer answers from the context and prefetch, and
the network never hands a payer a route into the provider's system. For an order type
whose patient element is `patient` (`NutritionOrder`, `VisionPrescription`) that element
names your `Patient`. It replaces the deprecated
`BuildConformantOrderSelectRequest` / `BuildConformantOrderDispatchRequest`, which take
no `Patient`: from shn-sdk v0.59.0 they build nothing and return an error naming
`BuildCRDRequest` (earlier releases sent an id-only Patient). A payer participant answers with `BuildCRDResponse(line, …)`:
the order returned in an `update` system action carrying the coverage-information
extension (with the payer's own `coverage-assertion-id`), and `cards: []` unless it
supplies cards for a person to read, each with a `source.label` and `source.topic`.
`CheckCDSHooksResponse(body, line)` certifies any CDS Hooks response against the CDS
Hooks 2.0 response rules and the CRD card rules for the line, and lists every
violation; `CDSHooksRules()` is its rule table with the specification text each rule
enforces. From shn-sdk v1.0.0, `CheckCDSHooksRequest(body, line)` does the same for a
CDS Hooks request: the CDS Hooks 2.0 request rules, the order-select, order-sign and
order-dispatch contexts, and at line `"2.2"` CRD 2.2.1's request model (CRD 2.0.1 and
2.1.0 publish none). A request `BuildCRDRequest` builds from FHIR resources passes it
at every line apart from the `fhirServer` and `fhirAuthorization` that model requires,
which it reports at `"2.2"`; `CDSHooksRequestRules()` is its rule table. Payer gateways
relay the requested hook and a Coverage search result as sent from gateway v0.44.0, so a
payer reached with a request `BuildCRDRequest` builds needs its gateway at v0.44.0 or
later.

### 7a.4 What the network changes in a CRD or DTR message

From Smart Gateway v0.44.0, a CDS Hooks or `$questionnaire-package` message reaches the other
participant as its author sent it. The payer's answer comes back byte for byte (from
shn-gateway v0.62.0, apart from a questionnaire package answer that crosses a DTR line:
its parameter names and its QuestionnaireResponse, below), and the hook is never changed. The only changes are the edits below. Each is made on the
message's own bytes; everything else in the message is unchanged. By default a provider's
gateway makes only the callback removal to a request its EHR sends (and, from shn-gateway
v0.61.0, the coverage carry below, which only follows a removed `fhirServer` it read): the
prefetch, Coverage and Patient edits are the provider's opt-in (`ENRICH_NATIVE_REQUESTS=true`
on its gateway), and without it the request is carried as the EHR sent it. A Coverage a
request leaves out is read from the provider's system of record either way, to choose the
payer; only under the opt-in is it also added to the request (Prefetch obtained, Coverage
obtained, below). From shn-gateway v0.60.0, for a member that system names no patient for
(one it does not hold, or holds but cannot name), a provider's gateway by default reads the Coverage instead through the request's own `fhirServer`, the
provider's own FHIR server, with its `fhirAuthorization` token (a Coverage search, and a read of
each payor Organization a Coverage names only by reference that routing needs: at most one
before shn-gateway v1.9.0, at most five from shn-gateway v1.9.0), to choose the payer.
Before shn-gateway v0.61.0 nothing it read was carried; from shn-gateway v0.61.0, once the
request is routed, the records the payer was chosen by are carried as `prefetch.coverage`
(Coverage carried, below), because the payer cannot read them itself once `fhirServer` is
removed. Likewise, when a coverage the EHR itself sent names its payor Organization
only by reference and the request does not resolve it (an EHR that fulfils the coverage
template exactly sends none), the provider's gateway reads that Organization, only to choose
the payer, on the server whose id the reference is. When the request names a `fhirServer` at
another base than the provider's system of record, the Organization is read once through that
`fhirServer` only, never from the system of record. When the request names no `fhirServer`,
or one at the system of record's own FHIR base (compared with the scheme and host lowercased,
the default port dropped and a trailing slash trimmed), it is read from the system of record
when that system names the patient by `context.patientId`; otherwise, or when that system
holds no such Organization, once through the request's own `fhirServer`, if it names one.
Nothing that read returns is added, and the EHR's coverage is carried byte for byte. The
provider turns the `fhirServer` reads off with `CDS_FHIR_SERVER_READ=off`, and then nothing
is read or carried (from shn-gateway v0.60.0).

| Edit | Made by | What changes |
|---|---|---|
| Callback removed | the provider's gateway, on a CDS Hooks request from the EHR | `fhirServer` and `fhirAuthorization` are removed. The payer never gets a route or a credential into the provider's systems. From shn-gateway v0.60.0 the provider's own gateway may first use them to read the Coverage (and at most one payor Organization it references before shn-gateway v1.9.0, at most five from shn-gateway v1.9.0), or the payor Organization a coverage the EHR sent references by reference alone (always there when `fhirServer` is at another base than the provider's system of record; at the same base only when that system does not resolve it), only to route (on by default; `CDS_FHIR_SERVER_READ=off` turns it off); they are removed all the same. From shn-gateway v0.61.0 the Coverage read through them is then carried (Coverage carried, below); the payor Organization read for a coverage the EHR sent never is. |
| Coverage carried | the provider's gateway, on a CDS Hooks request from the EHR | From shn-gateway v0.61.0, by default (not an opt-in), when the request carries no `prefetch.coverage` key, the provider's system of record names no patient for the member, and the gateway routed the request by the Coverage it read through the `fhirServer` it removed: `prefetch.coverage` is added (and `prefetch` created when the request has none). It is a `searchset` the gateway writes: one `match` entry for each Coverage the payer was chosen by (the active ones, else all of them) and one `include` entry for each payor Organization the payer was chosen by (from shn-gateway v1.9.0, the Organization of every payor routing resolved, a payor with an identifier of its own included; before shn-gateway v1.9.0, each Coverage's first payor's: one the server's search returned, or the one the gateway read), once each even when several Coverages name the same one, each resource exactly as the provider's server returned it (so any reference it holds, an absolute one on that server included, is carried as written), under `urn:uuid:` entry addresses, with `total` the number of Coverages and none of that server's links, entry addresses, Bundle id or meta, or `OperationOutcome` entries. The one exception: an included payor Organization that a carried Coverage names by an absolute reference on the request's `fhirServer` base (compared with the scheme and host lowercased, the default port dropped and a trailing slash trimmed) has that reference, exactly as the Coverage writes it, as its `fullUrl`, so the reference resolves in the `searchset`; the reference is already in the Coverage's own bytes. A payer recognises it by its `urn:uuid:` entries. A coverage key the EHR sends, even `null`, is never changed or replaced, and with `CDS_FHIR_SERVER_READ=off` or no `fhirServer` nothing is read or added. |
| Prefetch obtained (opt-in) | the provider's gateway, on a CDS Hooks request from the EHR | An advertised prefetch key the EHR left out is added from the provider's own system of record, when that system names the patient by `context.patientId`: the Patient as read, a search as a `searchset` of the records exactly as returned (`urn:uuid:` entry addresses, no server links), `null` for no match. Nothing is made up. From shn-gateway v0.60.0 the search uses the status filter of the key's advertised template and keeps the payor Organization (`_include=Coverage:payor`) and device performer (`_include=DeviceRequest:performer`) the template does not ask the EHR for. The payer is chosen as without the opt-in (the active Coverages first): a member with no active coverage, or one whose system of record cannot answer the filtered search, is still routed to its payer, and the request carries `"coverage": null` or leaves the key out. |
| Coverage obtained (opt-in) | the provider's gateway, on a `$questionnaire-package` request from the EHR | One `coverage` parameter is appended from the provider's system of record, only when the request carries none. From shn-gateway v0.60.0 it is read with the coverage template's status filter (`status=active`); when that finds none, or the provider's system of record cannot answer it, nothing is appended and the request is routed by the read that chooses the payer, as without the opt-in. From shn-gateway v0.61.0 the same holds when that system names the patient by another id: nothing is appended and the request is routed as without the opt-in (before, it was refused `422`). |
| Patient obtained (opt-in) | the provider's gateway, on a `$questionnaire-package` request from the EHR | One `referenced` parameter holding the provider's own Patient record is appended, only when the request carries no Patient for the bound patient and the provider's system of record holds the patient under the id the request names. |
| Answer names carried across a DTR line | the provider's gateway, on a payer's `$questionnaire-package` answer to the EHR | From shn-gateway v0.62.0, by default (not an opt-in), only when the provider's gateway declares exactly one DTR line: the answer's parameter names that belong to the other DTR line become its own line's (`PackageBundle` at DTR 2.0.1 and 2.1.0, `packagebundle` at 2.2.0; and toward 2.2.0, `operationOutcome` becomes `outcome`). `outcome`, every line's operation name, and `return` are never renamed. Beside the names, its package's QuestionnaireResponse is carried across the lines by the network's registered DTR steps (the Coverage context's place, `qr-context` at 2.0.1 and 2.1.0 and `qr-coverage` at 2.2.0, and the intended-use code system); every other byte is the payer's. The answer must be valid at its own line first; an answer that is not is carried as the payer sent it. The renamed answer must be valid at the provider's line, or the gateway refuses it at every level, saying the payer answered but its answer cannot be carried into the provider's line (DTR 2.2.0's package requires a QuestionnaireResponse that 2.0.1's does not, and allows one outcome): the gateway never fills. A gateway that declares several DTR lines cannot know which names its EHR reads, and carries the answer exactly. From shn-gateway v0.63.0, a gateway at `none` with no validator for its own DTR line carries the answer exactly too, and so does every gateway not set to translate (`TRANSLATE_IG_LINES=true`, §8.6): from v0.63.0 only a gateway SHN sets to translate for its own testing makes this edit, so a participant's gateway carries the answer exactly. |

From shn-gateway v1.12.0 a payer's gateway carries the payer identifiers a request names (each
Coverage's payor, and a PAS Claim's insurer) to its payer's own system exactly as sent, and its
payer's system handles every payer identifier the payer registers on the network. Registered
edit E-03 is retired and never reused.

- **Signatures.** A signature inside the message (`Bundle.signature`, `Provenance.signature`, a
  `Signature` element) travels untouched, with these exceptions, each at its own place. From
  shn-gateway v1.15.0 a `Signature` element is found by its place as FHIR R4 types it: any place
  R4 types `Signature` (such as `Contract.signer.signature`, a Task input's or a Parameters
  parameter's `valueSignature`, an extension's `valueSignature` at any depth), the member
  names on its path read in any case. An object at a place R4 types as something else (an
  element of another type) is not one, whatever its members. Where no R4 type describes a
  place (outside any resource, in a resource whose type is not an R4 resource type, in a
  member R4 does not define there, or a value of another kind than its place's type), an
  object with a `Signature`'s required members (`type`, `when`, `who`, in any case) is read as
  one. Before shn-gateway v1.15.0 any object with those members, each named exactly, was read
  as one, wherever it was. From shn-gateway v1.15.0, in finding what a signature in a message
  covers, a Bundle's or a Provenance's own signature in that message is read under its member's
  name in any case, as `Bundle.signature` or `Provenance.signature`; before, one named in
  another case was read as a `Signature` in that resource only when its `type`, `when` and
  `who` were each named exactly, and otherwise as no signature; a Provenance's then covered
  only the Provenance, not its targets. From shn-gateway v1.15.0 a signed Provenance that a
  resource contains and that targets `#`, R4's reference to the resource containing it, covers
  that resource; before, `#` named nothing, so an edit there was made without naming that
  Provenance's signature. From a Provenance that is not contained, `#` still names nothing.
  From shn-gateway v1.15.0 the members that say what a Provenance's signature covers are read by
  their names in any case too: the Provenance's `target` and each target's `reference`, and, in
  resolving a reference, a resource's `id`, a Bundle entry's `fullUrl` and `resource`, and a
  `contained` array; before, a reference was resolved only through members named exactly, so an
  edit to a resource it named only through one named in another case was made without naming
  that signature. An object whose `resourceType` is named in another case is read both ways: a
  signature in it is read by its required members and covers the resource enclosing it, and the
  object is also the resource it names, which a target may name and which, as a Bundle or a
  Provenance with its own signature, covers what that signature covers.
  From shn-gateway v1.1.0 a provider's gateway re-keys the `payer-url` of each Task in a PAS
  answer to its own documentation return path even where a signature covers it (§7b.1a), so
  that the documentation the provider sends stays on the network; that signature then no longer
  verifies in the provider's copy, and the answer names the edit and the signature in
  `X-SHN-Edited`. From shn-gateway v1.5.0 it does the same to the one `payer-url` of a payer's
  attachment-request Task (`cdex-attachment-request`) as it carries the Task to its own
  system, and the forward names the edit and the signature in `X-SHN-Edited`
  (`cdex-task-return-rekey; signed="<signatures>"`). From shn-gateway v1.13.0 a provider's
  gateway re-keys a payer's topic Subscription's `channel.endpoint` and `channel.header` (E-19,
  §6.3) even where a signature covers them, so that its system delivers every notification to the
  gateway and never holds the payer's secret, and the forward names the edit and the signature
  (`subscription-endpoint-rekey; signed="<signatures>"`); and the payer's own gateway seals that
  Subscription's channel before it leaves (E-18) and restores it, with the answer's addresses,
  on the answers its system reads (E-20, §6.3), even where a signature covers them, the answer
  naming the restore and the signature (`subscription-endpoint-restore; signed="<signatures>"`).
  A provider's CDex Task notification that carries a signature is refused (§6.3), so E-17, which
  stays in the exempt set, is never made on signed content on that leg. From shn-gateway v1.16.0
  a provider's gateway makes E-22, E-10's `payer-url` re-key, on a payer's PAS decision
  notification it delivers (§6.3) even where a signature covers the `payer-url`; that signature
  then no longer verifies in the provider's copy, and the delivery names the edit and the
  signature (`pas-notified-return-rekey; signed="<signatures>"`).
  Every other edit that would change
  signed content is refused with `422 signed content cannot be edited (<edit>, <signature>)`,
  naming the edit and the signature that covers the content (`Bundle.signature`, `Provenance.signature`,
  `Signature in <resource type>`, or `Signature` for one outside any resource or in one whose
  type is not an R4 resource type; before shn-gateway v1.15.0, one whose type is not a FHIR
  resource type name).
- **No transport signatures.** HTTP-level signatures (signed header fields, a detached JWS)
  are not carried. Each Smart Gateway terminates HTTP, and a message frame (§6.3) carries only
  the headers on its allowlist, none of them a signature. A participant that needs an
  end-to-end signature signs inside the payload.
- **Hooks and services.** The payer's gateway sends each request to the CDS service the
  payer's own `/cds-services` listing offers for the request's hook. A hook the payer does not
  offer is refused before anything is sent, with `422` and the hooks it does offer:
  `{"error":"payer offers no CDS service for hook order-select","offered":[…]}`.
  From shn-gateway v1.11.0 the gateway reads that listing's member names case-sensitively,
  as JSON specifies: the document's exact `services` and each entry's exact `id` and
  `hook`, so an entry that names its id or hook only in another case (`"ID"`, `"HOOK"`)
  names none, and the listing is unreadable, as one with an entry naming no id or hook
  always was.
- **Answers.** The payer's gateway checks a CDS Hooks answer against the CDS Hooks response
  rules at its own level (at `none` it does not check, §8.1). At `strict` it refuses (`502`) one
  that breaks a required rule. At `structural` it refuses one whose structure is broken: it
  cannot be read; it lacks a member CDS Hooks requires or leaves that member empty; it has a
  member of the wrong type or outside its allowed values; or it gives app context to a link that
  is not a SMART app link. A card's summary length, CRD topic and selection behavior (whether it
  is given, its value, and at most one recommended suggestion), and an action's resource, are
  recorded rather than refused there. Otherwise it relays the answer as sent, recording what it
  breaks as a finding at `observe` and `structural`. An answer that repeats a member name is
  refused (`502`) at every level (§8.1). A gateway never repairs an answer. A provider's gateway
  relaying the answer to its EHR checks it again the same way at its own level; an answer it
  does not refuse is returned exactly. From shn-gateway v0.56.0 a provider's gateway applies the
  same rules, at its own level, to the answer on a CRD leg it originates itself (§8.1).
  From shn-gateway v0.57.0 the provider's gateway writes a CDS Hooks answer to the EHR with
  the media type the payer's system stated; one stated `application/fhir+json` (as every
  payer gateway before v0.57.0 frames it), none, or one that does not parse as a media type
  is written `application/json`. From shn-gateway v1.10.0 one stated
  `application/fhir+json` is written as stated when the payer's gateway advertises the
  `v1opsub` request frame, as a payer's gateway does from v1.8.0, and `application/json`
  from any other payer; one no header can carry (§6.3) is written `application/json`.
  Before shn-gateway v1.10.0 it writes a questionnaire package as `application/fhir+json`;
  from it, with the media type the payer's system stated (§6.3).
- **No coverage to route by.** From shn-gateway v0.60.0 a provider's gateway answers a CDS
  Hooks request it cannot obtain a coverage to route by for with `412` (CDS Hooks: the service
  could not obtain the data it needs), where earlier releases answered `422`: `no coverage in
  request or system of record` (a `null` coverage prefetch, or none its system of record
  holds); `no coverage to route by: send prefetch.coverage or fhirServer (…)` for a member its
  system of record names no patient for, when the request names no `fhirServer`; `no coverage to
  route by: send prefetch.coverage (…, and it does not read fhirServer)` when the read is off;
  and each refusal of the read through `fhirServer` (`no coverage to route by: <reason>`). A
  Coverage the read returns about another patient, and an answer that is not the payor
  Organization asked for, are `502`; routing ambiguity stays `422`. DTR and PAS are unchanged.
  From shn-gateway v0.61.0 a request refused for any of these reasons carries nothing: the
  coverage read through `fhirServer` is added only to a request that is routed.
- **The status follows the provider's CRD lines.** From shn-gateway v1.20.0 the status of a
  provider's gateway's own refusal for the request's coverage follows the CRD lines that
  gateway declares (its contract lines, §8.6), never the request: its EHR receives it, and the declaration is
  what that EHR speaks. A gateway that declares only CRD 2.1 and/or 2.2 answers `400` where
  one that declares CRD 2.0 answers `412` or `422`, for no coverage (the EHR's `null`, none
  its system of record holds, none its read through `fhirServer` finds, an empty
  searchset), a coverage naming no payer the network registers or more than one, a payor of
  a coverage the EHR sent that it could not read, and a payor its own read found not there
  (`404` or `410`) or more payors than it reads. CRD 2.1.0 and 2.2.1 (hook-13): a server
  "SHALL return a 400 error" when the primary Coverage names no payer it handles, including
  where "no Coverage is accessible, multiple Coverages are accessible"; and (found-32) a
  `412` "SHALL NOT" be used where the prefetch was provided or the query ran and the record
  lacked the data. A gateway that declares CRD 2.0, alone (the default) or with a later
  line, answers as before: no status is valid at every line it declares, CRD 2.0.1 keeping
  `400` for a request that is not JSON. Every other refusal keeps its status at every
  declaration, `412` included where the gateway could not obtain the data. The reason, the
  `X-SHN-Refusal: routing` mark and the exchange record are the same at every declaration.
- **Member id limitation.** `context.patientId`, and the patient references a request binds
  (each order's subject, each Coverage's beneficiary), must use the patient's network member
  id. A provider's gateway that has opted in obtains prefetch only when its system of record
  names the patient by that id. When the system names the patient differently, a request
  that leaves out `patient` is refused (`422`) at `strict` and sent without it below
  `strict`, and history keys are left out. From shn-gateway v0.61.0 a request that leaves
  out `coverage` is routed as without the opt-in and nothing is added (before shn-gateway
  v0.61.0 it was refused `422`). Without the opt-in nothing is added, and the Coverage read
  to choose the payer is found under the system's own Patient id.
- **Gateway-originated requests.** A request that a provider's gateway builds for its own
  workflow names the patient by the member id. It changes the system of record's `Patient.id`
  and the patient reference on each carried record's patient path, and, from shn-gateway
  v1.6.0, a Coverage's `subscriber` or `policyHolder` naming the patient's own record (the
  member their own subscriber), and nothing else; the change is checked byte for byte.
- **Framed questionnaire requests.** A provider's gateway sends a `$questionnaire-package`
  request only as a framed operation (§6.3). A payer whose registration does not declare
  `"v1op"` therefore receives no questionnaire requests from a v0.44.0 provider gateway, which
  answers its EHR `502 payer gateway does not support framed DTR operations (upgrade
  required)`. A self-registered payer that answers with this SDK's `Responder` must rebuild on
  SDK v0.50.1 or later, and re-declare its frames with `shn rotate` from that build
  (`--request-frames` to choose them) to receive framed questionnaire requests.

---

## 7b. Prior-authorization — pended → amend, and denied

UC-04 and UC-08 extend the §7a CRD→DTR→PAS three-leg sequence with new outcomes
on the PAS leg and, for UC-04, a second exchange. Authority is evaluated per leg
throughout (fresh correlation + `payloadHash`-bound token each leg).

### 7b.1 UC-04: exchange-1 PAS submit returns pended

The initial PAS submit (§7a, leg 3) returns a PAS response **Bundle** for
approval, denial or pending adjudication. Select its single `ClaimResponse` and
inspect the decision: `outcome=queued` or an A4 review-action code means pending.
A retained Task does not make a completed decision pending.

**Detect pended with `ParsePendedResponse`:**

```go
pended, needed, err := shnsdk.ParsePendedResponse(pasRespBytes)
// Check err first: malformed or ambiguous responses are rejected.
// pended==true ⇒ pending decision; needed carries requested Task.input items
// pended==false ⇒ continue to ParseClaimResponse with the same response bytes
```

Both parsers accept a Bundle containing exactly one ClaimResponse, or a bare
ClaimResponse returned by a payer polling read. Missing or multiple responses and
malformed entries return errors. `ParseClaimResponse` rejects a pending decision.

**Read what the payer asks for with `ParsePendedResponseDetail`.** It returns each
PAS pended-response Task exactly as the payer sent it (`PendedTask.Raw`) with the
facts it carries (identifiers, status, code, requester, owner, payer URL) and its
needs grouped by request line (`PendedItem`): `AttachmentCodes` (an
`attachments-needed` CodeableConcept), `QuestionnaireIDs` (a `questionnaires-needed`
Identifier, PAS 2.0.1) and `QuestionnaireContexts` (a `questionnaire-context` string,
PAS 2.1.0 and 2.2.1), with the line number from `extension-paLineNumber` (2.0.1,
2.1.0) or `extension-serviceLineNumber` (2.2.1). An input in any other form is
reported in `PendedTask.Nonconformant` with its exact value, never dropped and
never converted. The reference payer sends its questionnaire as a
`valueCanonical` and its payer URL as a `valueString`; both are reported there. A
Task coded from another code system (for example a CDex data request) is kept
aside in `OtherTasks`.

The `needed` slice `ParsePendedResponse` returns flattens the same needs
(`[]NeededItem{Code, Display}`): each attachment code, questionnaire identifier
value and questionnaire context, then each nonconformant value that has text
(the payer URL excluded). `Display` is the coding's display, else the input
type's display or text. No questionnaire content or clinical answer is inferred.
A hermetic/local mirror names the questionnaire its own seeded adjudication asks
for, as a questionnaire identifier whose value is that questionnaire's canonical.

**Item trace numbers.** The SDK's PAS submit and update builders write one
`Claim.item.extension:itemTraceNumber` per item (system `urn:shn:pas:item-trace`,
value `<correlation>.<item sequence>`), which PAS allows at 2.0.1, 2.1.0 and 2.2.1.
The update builder writes the submission's correlation identifier there
(`OriginalCorr`), not the amendment's own, so a request line keeps one trace number
from submission through amendment and inquiry. A payer echoes it on the matching
`ClaimResponse.item`, so a later answer or an inquiry is matched by request line.
`shnsdk.Responder` echoes it too.

### 7b.1a Pended responses a payer builds (the PAS Task)

A pended PAS response carries a Task for each kind of information the payer asks
for. `shnsdk.BuildPendedTasks(line, …)` builds it and
`shnsdk.BuildPendedClaimResponseAtLineExact(line, …)` builds the whole pended response
(the `ClaimResponse` with one A4 item per request line asked about, then the
Tasks). The facts below are read from the published PAS packages
(`StructureDefinition-profile-task`, `CodeSystem-PASTempCodes`,
`ValueSet-PASTaskCodes`) and the IG's example Task
(`AdditionalInformationTaskExample`).

| Element | 2.0.1 | 2.1.0 | 2.2.1 | Who supplies it |
|---|---|---|---|---|
| `meta.profile` | `…/profile-task\|2.0.1` | `\|2.1.0` | `\|2.2.1` | the builder |
| `identifier` 1..* | required | required | required | the payer (`PendedTaskInputs.Identifier`, system and value) |
| `status` 1..1 (HRex task status: requested, accepted, rejected, in-progress, failed, completed, on-hold) | required | required | required | the payer |
| `intent` | `order` | `order` | `order` | the builder |
| `code` 1..1 (PASTaskCodes) | `attachment-request-code` or `attachment-request-questionnaire` | same | same | the builder, from the kind of need; both kinds give two Tasks |
| `for` 1..1 | required | required | required | the request's `Claim.patient` |
| `requester`, `owner` (identifier only) | **1..1** each ("Payer ID") | 0..1 ("Provider ID") | 0..1 ("Provider ID") | the payer |
| `reasonCode` 1..1 | PASTempCodes `priorAuthorization` | same | same | the builder |
| `reasonReference` 1..1 | Reference(PAS Claim) | same | same | the request Claim (its `fullUrl`) |
| `input:PayerURL` 1..1 | `payer-url`, `valueUrl` | same | same | the payer (absolute http(s) URL) |
| attachments | `attachments-needed`, `valueCodeableConcept` (LOINC class ATTACH or X12 755) | LOINC | LOINC (`valid-hl7-attachment-requests`) | the payer |
| questionnaires | `questionnaires-needed`, `valueIdentifier` | `questionnaire-context`, `valueString` | `questionnaire-context`, `valueString` | the payer |
| line number (1..1 on each need) | `extension-paLineNumber`, `valueInteger` | `extension-paLineNumber`, `valueInteger` | `extension-serviceLineNumber`, `valuePositiveInt` | the item sequence |

Profile invariants, enforced by the builder: a Task coded
`attachment-request-code` has an `attachments-needed` input; a Task coded
`attachment-request-questionnaire` has a `questionnaires-needed` input at 2.0.1
and a `questionnaire-context` input at 2.1.0 and 2.2.1.

`requester` and `owner`: PAS 2.0.1 describes both as "Payer ID"; 2.1.0 and 2.2.1
describe both as "Provider ID - only send the identifier"; the IG's example Task
sends the same NPI identifier as both, at all three lines. The builder therefore
never derives them: the payer supplies both.

A missing or malformed fact is a builder error; nothing is invented. The Task a
payer sent is never rebuilt by the network or the SDK. The CDex data-request Task
(`BuildCDexTaskDataRequest`) is a separate contract with its own profile and codes.

**The `payer-url` the provider receives.** From shn-gateway v1.1.0, by default, the
provider's gateway re-keys the `payer-url` of each Task in a payer's answer to a PAS
submit, update or inquiry it relays to its own system (registered edit E-10,
`pas-pend-return-rekey`). The new value is the gateway's documentation return path for
the payer the exchange was routed to: `{its Da Vinci ingress base}/cdex/payer/{that
payer's participant id}`, rebuilt from the payer's network identity and never read from the
answer. Documentation the provider sends there with `$submit-attachment` reaches that
payer through the network. From shn-gateway v1.3.0 the payer's `ETag` is left out of an
answer so edited, since it named the payer's bytes. Only a `payer-url` input written as a `valueUrl` (the input's
type is `PASTempCodes#payer-url`) is re-keyed; one in any other form is carried as the
payer sent it, and the exchange record says it was not re-keyed. So is the `payer-url` of
a payer whose registry entry does not list `cdex-attachment-submit` (§2.3 `legs`), one that
declares no list, or one the gateway cannot read: the Hub refuses that leg to a payer that
does not take it, so the re-key is made only where it carries the message. Nothing else in the
answer changes, and the payer's answer crosses the network as its system sent it: the edit
is made only on the provider's gateway's forward to its own system. The re-key is made
even where a signature covers the `payer-url` (that signature no longer verifies in the
provider's copy). The forward names the edit in a header, one value per edit:
`X-SHN-Edited: pas-pend-return-rekey`, with `; signed="<signatures>"` added when a
signature covered the address, each signature named once by its carrier, comma-separated
(for example
`pas-pend-return-rekey; signed="Bundle.signature"`). A pend that
names no `payer-url` (a `CommunicationRequest`, as the 2.2 reference payer sends) is
relayed exactly. A provider's gateway that has no return path to write refuses the answer
`502` as a fidelity refusal of its own edit, rather than relay the address off the network;
a gateway serving the ingress refuses to start without an ingress base a return path can be
built under, so a running one always has one.

**`shnsdk.Responder`.** A pended `PASDecision` carries `PendedItems`,
`TaskIdentifier`, `TaskStatus`, `TaskRequester`, `TaskOwner` and `PayerURL` (the
Responder answers at PAS 2.0, where requester and owner are required).
`PayerURL` may be empty when the Responder was built with
`ResponderConfig.PublicBaseURL`, which is then used. A pended decision missing a
fact is refused with `500`, naming it. `PASDecision.NeededItems` is deprecated: a
bare string does not say whether an item is an attachment or a questionnaire, so
a pended decision that sets only `NeededItems` is refused with `500`.
`BuildPendedResponse` / `BuildPendedResponseAtLine` are deprecated and return
`ErrPendedResponseNeedsTaskFacts`.

### 7b.2 UC-04: exchange-2 ClaimUpdate (amend)

Exchange-2 is a second PAS leg using the `pas-claim-update` transaction type. The
provider sends the supplemental evidence, then the payer adjudicates and returns the
final PAS response Bundle containing the `ClaimResponse` and its referenced resources.

Wire contract:

| Field | Value |
|---|---|
| `transactionType` | `pas-claim-update` |
| Request `operation` | `pas-update-submit` |
| Response `operation` | `pas-update-response` |
| Response frame | `payer-coverage` |

**The payer's system decides; the payer gateway's pend ledger records and never
gates.** A Smart Gateway serving a payer forwards every amendment to its payer's system
and relays the answer, whatever its own ledger holds for the authorization (no pend
recorded there, a decision already recorded, or another amendment still with the payer).
The answer checks at the participant's chosen conformance level still apply. The ledger
records the answer only onto the authorization it already holds for the same requester;
anything else is relayed and not recorded. A record the gateway cannot write after the
payer answered does not withhold the answer: it is relayed, and the gateway reports the
failure to its operator. The payer's own `409` (for example a version conflict while
it resolves the same claim) is relayed as its answer; whether to resend is the
requester's decision. From shn-gateway v0.56.0, a provider's Smart Gateway that
builds the amendment for its participant (the scenario flows, and resuming a pended
request with a clinician's or the patient's answers) is that requester: on a `409` it
builds and sends the amendment once more under a new correlation identifier, and
relays the payer's answer to that one, a second `409` included. Each attempt is its own leg with its own audit records;
the gateway's `leg.resent` observer event and log line name the refused attempt's
correlation identifier. A gateway relaying its participant's own amendment (the Da
Vinci ingress) relays the `409` and never resends it on the participant's behalf.

The update Bundle the SDK's builder (`BuildConformantClaimUpdateBundleExact`, and
`BuildConformantClaimUpdateBundleAtLineExact` at another line) produces carries, in this
order: the update `Claim`, the member's `Patient`, the `Coverage`, the `ServiceRequest`, the
`QuestionnaireResponse`, the requesting provider's record, the payer's `Organization`, at
PAS 2.1 and 2.2 a prior `Claim`, the `DiagnosticReport` when there is one, and the
`Provenance`. From shn-sdk v0.63.0, at PAS 2.0 it carries no prior `Claim` (see "One Claim
at PAS 2.0.1" below); earlier releases carry one at every line.

- `Claim` with `related[0].claim` naming the **original submit correlation
  identifier** (`identifier`, system `urn:shn:correlation`) and, at PAS 2.1 and 2.2, by
  `reference` the prior `Claim` entry below (this binds the amendment to the pended
  claim; the payer's system decides what an update whose `related[]` names no
  authorization it holds means, and the reference payer refuses one whose prior it never
  stored). Every item carries the submission's
  item trace number (§7b.1). From shn-sdk v0.62.0, the Da Vinci PAS `infoChanged` item extension is derived
  from the submission you recorded (`PASPriorClaim.Items`; from shn-sdk v1.1.0 the items of
  `PASPriorClaim.Claim`), item by item, as the PAS
  IG's update example shows: an item you sent before exactly as now carries none, an
  item whose sequence the submission had no item for carries `added`, and an item that
  differs from the submitted one carries `changed`. Its context is `Claim.item` at every
  PAS line, so supporting documentation is never marked itself; an amendment that
  re-sends its item unchanged carries no `infoChanged`.
- **The attached answer is linked to the item the payer asked for it about.** From shn-sdk v0.62.0, pass the
  payer's pended answer as `ConformantClaimUpdateInputs.Pend` (`ResumePriorAuth` takes it
  from the handle's `pendedResponse`). When a pended-response `Task` or, from shn-sdk
  v1.2.0, a `CommunicationRequest` names an item's line
  with a need your attached answer meets (the report's `code` carries the requested
  attachment code, or the amended `QuestionnaireResponse` answers the requested
  questionnaire), the Claim gains a `supportingInfo` entry (category PASTempCodes
  `additionalInformation`, a reference to the answer) and that item an
  `informationSequence` pointing at it. The item then differs from the submission only by
  the link, which is new information, so it carries `infoChanged` `added` (PASTempCodes:
  "new information that was not sent previously"; the IG's update examples show no linked
  item). An answer no pended item asks for is linked to nothing and marks nothing. At PAS
  2.2 the `supportingInfo` slice requires an X12 PWK01 report type, which is yours to
  state: from shn-sdk v1.2.0, `ConformantClaimUpdateInputs.ReportType` states it, the
  entry carries it as `extension-documentInformation`'s `reportTypeCode`, and
  `shnsdk.CheckPASReportType` refuses one that cannot be carried before you send anything.
  Without a statement nothing is linked at PAS 2.2. A report type in the payer's pend is
  the payer's and is never copied into your message. `ResumePriorAuth` builds at PAS 2.0
  only and takes none.
  A Smart Gateway building your amendment takes the statement as the `reportType` of an
  amending route's request, from shn-gateway v1.2.0, and refuses a malformed one before any
  leg. The statement is never a reason to refuse an otherwise valid amendment:
  where the amendment cannot carry it (its line has no place for one, its build is bridged
  to another line, or the pend ties the answer to no item), the amendment goes on without
  it and the exchange record's `editsNotMade` names `amendment:report-type-not-carried`.
- At PAS 2.1 and 2.2, a **prior `Claim`** entry so that reference resolves: from
  shn-sdk v1.1.0, your submitted Claim exactly as you sent it, read off
  the bytes you sent (`shnsdk.PASPriorClaimOf`) and carried as sent, in the bundle's compact
  JSON encoding. Its first
  identifier is the submission's correlation identifier, and every reference in it resolves
  to an entry of the amendment's bundle; the SDK never rewrites one to make it resolve.
  shn-sdk v1.0.0 and earlier restated it instead: the submission's correlation identifier,
  `created`, type and priority, and no items.
- The **unchanged** `QuestionnaireResponse` and `ServiceRequest` from exchange-1.
- A **`DiagnosticReport`**: the new clinical evidence, the report your own system holds,
  as it holds it. The SDK builds no report and fills in no value of one: its date,
  category, code and content are your system's. From shn-sdk v1.9.0 the Carried update
  builder (`BuildConformantClaimUpdateBundleCarried`) carries the report as written: under
  the id your system holds it by, with its `meta` (`meta.profile` included), member order
  and whitespace as you sent them, at an entry whose `fullUrl` is built from that id, so
  the references in it resolve in the bundle under FHIR R4's Bundle rules, and so does the
  Provenance that attributes it, its `target` as you wrote it. A report or Provenance it
  cannot carry so is refused (`ErrPASRecordNotCarried`): one with no id (the builder never
  makes one up), one that is not exactly one JSON object (a member named twice or spelled in
  another case among them), one that is not UTF-8 or holds a lone surrogate escape, or one
  past the builder's own limits (16 MiB, nesting 64 deep, 1,000,000 JSON tokens). The
  Deprecated update builder (`BuildConformantClaimUpdateBundleExact`), which
  `ResumePriorAuth` still uses, gives the report its bundle-local id, removes its
  `meta.profile` (so the report travels declaring no profile), with `AbsoluteRefs` makes
  each of its references that names an entry of the bundle absolute against the bundle's
  base, as it does for every entry, and re-encodes it as it places it in the bundle; it
  changes nothing else. From shn-gateway v0.57.0, when a
  provider's gateway builds this amendment itself, it reads the report from the
  provider's system of record exactly as held, and the only change it makes to the
  report's content is registered edit E-06: when that system holds the member's
  Patient under its own id, it re-points the report's `subject.reference` from that
  Patient to `Patient/<member id>`, and only when the report names that Patient. From
  shn-gateway v1.8.0 the gateway builds the amendment with the Carried update builder,
  so the report, and the Provenance the gateway builds for it (whose id is the
  amendment's own, `prov-<the amendment's correlation>` or a digest of it), are carried as written, as
  above; before v1.8.0 the builder gave the report its bundle-local id, dropped its
  `meta.profile` and re-encoded it. The gateway refuses to build the amendment, and
  sends none, when:

  | Status | Error | When |
  |---|---|---|
  | `502` | `no supplemental report` | the provider's system of record holds no supplemental report for the member (from shn-gateway v1.16.0, the fidelity of the gateway's own build; `500` before shn-gateway v1.16.0) |
  | `502` | `supplemental report missing id` | the report the system holds states no `id`, or no `resourceType`, as a string in any case; one that states its `id` only in another case is refused by the build, as below (from shn-gateway v1.16.0, the fidelity of the gateway's own build; `500` before shn-gateway v1.16.0) |
  | `502` | `supplemental report names no subject.reference` | the report has no `subject.reference` (from shn-gateway v1.16.0; `422` before shn-gateway v1.16.0) |
  | `502` | `supplemental report's subject is not the member's patient in the system of record` | the report names any other subject (from shn-gateway v1.16.0; `422` before shn-gateway v1.16.0) |
  | `502` | `signed content cannot be edited (E-06, <carrier>)` | the re-point would change the report and a signature covers it (a `Signature` in the report itself, outside any resource it contains, or a signed `Provenance` it contains that targets it); a report the system already names by the member id is carried exactly as held, signed or not (from shn-gateway v1.16.0; `422` before shn-gateway v1.16.0) |
  | `502` | `supplemental report is not a resource` | the report cannot be read as a resource (from shn-gateway v1.16.0, recorded as the system of record's invalid answer: outcome `upstream-error`, or refusal rule `integrity` when it repeats a member name; under no named rule before shn-gateway v1.16.0) |
  | `502` | `... a participant's record cannot be carried as written ...: the supplemental report <why>` | the build cannot carry the report as written: its id is not a FHIR id, or its `resourceType` names another type (from shn-gateway v1.16.0, the fidelity of the gateway's own build; `422` before shn-gateway v1.16.0; the gateway's own FHIR connector refuses a report with no id or of another type at its read, so through it this is reached by an id that is not a FHIR id, or an `id` or `resourceType` spelled only in another case) |
  | as for any system-of-record failure | as for any system-of-record failure | the read from the system of record fails |
  | `500` | `prepare supplemental report failed` | the gateway cannot prepare the report it read |

  From shn-gateway v1.16.0, a report with no `subject.reference`, one naming any other
  subject, and one a signature covers where E-06 would re-point it are refused `502`: each
  is a report the build cannot carry as read, read from the provider's own system. Each is
  recorded as the fidelity of the gateway's own build (refusal rule `fidelity`, stage
  `build`) at every conformance level, with no `Retry-After`. Before v1.16.0 each was
  refused `422`, under no named rule.

  From shn-gateway v1.7.0, registered edit E-06 also covers the clinical records a
  provider's gateway on the provider-data origination profile
  (`ORIGINATION_PROFILE=provider-data`) reads from the provider's system of record to
  complete a PAS submission or update it builds: each Condition, Observation,
  ClinicalImpression, Goal or DiagnosticReport the request references. When that system
  holds the member's Patient under its own id, a record whose own `subject.reference` is
  exactly that Patient is re-pointed to `Patient/<member id>`, as the gateway names the
  patient in the rest of the request; nothing else in it changes, and a resource contained
  in it is not edited. From shn-gateway v1.12.0, the system's answer to each read is first
  read as a FHIR resource of the referenced type: an answer that cannot be (not a JSON
  resource, longer than 8 MiB, another `resourceType`, a member named twice in an object,
  whatever its case, or, for a Condition, Observation or DiagnosticReport, an element of the
  wrong type such as a `reference` that is not a string) is a failed read of the system,
  `502 PAS evidence linkage failed: system of record returned an invalid response`, recorded
  with outcome `upstream-error`, or as refused on message integrity for a member named
  twice; a read the system fails to answer (a timeout, a `5xx`, no answer at all) is `503
  PAS evidence linkage failed: system of record unavailable`, recorded with outcome
  `upstream-error`; neither is read as absence. Whichever id the system holds the member's
  Patient under, the gateway then decides each record read before the claim is sent. A
  record whose `subject.reference` is not exactly the request's patient (another patient;
  `Patient/<member id>` itself where the system holds the member under its own id; a
  versioned or absolute reference; a `Group` or other non-Patient reference; a contained,
  `urn:`, malformed or empty reference) is refused with `502 a record read from the system
  of record cannot be carried as read: <type>/<id>'s subject is not exactly the request's
  patient`; where the system holds the member under the member id, a record naming the
  request's own Patient `fullUrl` is that patient and is carried. A record naming no
  `subject.reference` (no `subject`, or one with no string `reference`) is refused with `502
  a record read from the system of record cannot be carried as read: <type>/<id> names no
  subject.reference`, as a record that does not say whose it is cannot be filled as this
  patient's; one whose bytes cannot be carried as read with `502 a record read from the
  system of record cannot be carried as read: <type>/<id> is not UTF-8` or `<type>/<id>
  holds a lone surrogate escape`; one a signature covers with `502 signed content cannot be
  edited (E-06, <carrier>)`; and one the system definitely does not hold (its read answers
  `404` or `410`) with `422 a record the request references cannot be filled: <type>/<id> is
  not held by the system of record`, as the build fills evidence only from the system and
  the request named a record it does not hold. Each is recorded as the fidelity of the
  gateway's own build (refusal rule `fidelity`, stage `build`), at every conformance level,
  whatever legs went before, with no `Retry-After`. The `502`s are what the gateway read
  from its own participant's system and cannot carry; before shn-gateway v1.16.0 each was
  refused `422`, with the same reason, rule and stage. A record of the referenced type with another
  `id` is refused with `502 PAS evidence linkage failed: <type>/<id> as the system answered
  it is not that resource`, recorded with outcome `upstream-error`. From shn-gateway
  v1.16.0, a record past the gateway's own carrying limits (nested deeper than the request
  graph's 64 levels, or than 64 levels as the request carries it; holding more than
  1,000,000 JSON tokens, or larger than 16 MiB, as the request carries it; or taking the
  request, with the records read before it, past its 8 MiB bound, its 4096 references, its
  256 resources, or the relay's limits on the request as a whole) is refused with `502 PAS
  evidence <type>/<id> read from the provider's system is past the gateway's own carrying
  limits: it <limit>; the request cannot be sent until that record changes`, with no
  `Retry-After`, recorded as the fidelity of the gateway's own build (refusal rule
  `fidelity`, stage `build`) at every conformance level: what cannot be carried is what the
  gateway read from its own participant's system, so the answer is `502`, where content the
  caller sent or a peer's message past the same limits is a `4xx`. Before, it was refused
  with `502 PAS evidence linkage failed`, recorded as the gateway's own refusal under no
  named rule. Before v1.7.0, a record about the
  Patient the system holds the member under was refused with `502 PAS evidence linkage
  failed`, after the CRD and questionnaire legs had gone out, and one naming
  `Patient/<member id>` while the system holds the member under another id was carried.
  In that system's own numbering `Patient/<member id>` is another record, so it is now
  refused.

  From shn-gateway v1.17.0, the provider-data build also carries each record the provider's
  QuestionnaireResponse names in a DTR `qr-context` beside the exchange's own order and
  Coverage: under PAS spec-13 a record the Claim's supporting information references is an
  entry of the request. A literal `qr-context` reference to a ServiceRequest,
  DeviceRequest, MedicationRequest, NutritionOrder or Encounter is read once from the
  provider's system of record, at that occurrence in the QuestionnaireResponse only, and
  carried as read, never minted:
  - from shn-gateway v1.17.0, the record names its patient in `subject` (a NutritionOrder
    in `patient`), which must be exactly the request's patient. When the system holds the
    member's Patient under its own id, registered edit E-06 re-points that reference, when
    it is exactly that Patient, to `Patient/<member id>`, as it does a clinical record's
    `subject.reference`, and the request names E-06. A record a signature covers there is
    refused `502 signed content cannot be edited (E-06, <carrier>)`;
  - from shn-gateway v1.17.0, the records its `requester` leads to (a NutritionOrder's
    `orderer`) are carried by the rule the exchange's own order's requester is. An
    Encounter's participants, service provider and location are not carried, so an
    Encounter naming one is refused as below;
  - from shn-gateway v1.17.0, a Coverage it references must be the exchange's;
  - from shn-gateway v1.17.0, a clinical record it references is read as above.

  From shn-gateway v1.17.0, the QuestionnaireResponse's own Reference is carried as written.
  A logical context, named by `identifier` alone, names no record and is carried as before.
  So is a context naming a resource the QuestionnaireResponse contains, or a record the
  request already carries.

  From shn-gateway v1.17.0, each of these is refused before the payer, `502`, the fidelity
  of the gateway's own build (refusal rule `fidelity`, stage `build`), at every conformance
  level, with no `Retry-After` and nothing sent on the PAS leg:
  - from shn-gateway v1.17.0, a record the system definitely does not hold: `502 a record
    the request references cannot be filled: <type>/<id> is not held by the system of
    record`. A record the request itself names that the system does not hold stays `422`,
    with the same words: the status follows where the reference came from, the provider's
    own QuestionnaireResponse or the caller's request;
  - from shn-gateway v1.17.0, a record about another patient, one naming no patient, one
    whose bytes cannot be carried as read, and one past the gateway's carrying limits: as
    for the clinical records above, a NutritionOrder naming no patient saying
    `<type>/<id> names no patient.reference`;
  - from shn-gateway v1.17.0, one whose requester's records cannot be carried: `502 a record
    read from the system of record cannot be carried as read: <type>/<id>: <the requester
    rule's reason>`;
  - from shn-gateway v1.17.0, one referencing a record no context carries, such as another
    Coverage, a performer or a medication: `502 a record read from the system of record
    cannot be carried as read: <type>/<id> references <reference>, which a
    prior-authorization request this gateway builds cannot carry`. A `qr-context` of a type
    outside those above, or in another shape (an absolute address, a `urn`) naming a record
    the request does not carry, is refused the same way, naming the QuestionnaireResponse;
  - from shn-gateway v1.17.0, an Appointment, which names its patient as one of its
    participants: `502 a record read from the system of record cannot be carried as read:
    Appointment/<id> is an Appointment, which a prior-authorization request this gateway
    builds cannot carry yet: an Appointment names its patient as one of its participants`.

  From shn-gateway v1.17.0, a read the system fails to answer is the system's failure, as for
  the clinical records.

  From shn-gateway v1.17.0, on the `demo` origination profile, which reads no orders from a
  system of record, a literal context is refused `502 a record read from the system of
  record cannot be carried as read: <type>/<id> cannot be filled: this gateway's demo
  profile reads no orders from a system of record`, recorded the same way.

  Before shn-gateway v1.17.0 the gateway carried such a context unread. On the provider-data
  profile a ServiceRequest or DeviceRequest was sent naming a record the request did not
  carry, which a payer holding the request to spec-13 refuses, and any other type was refused
  `502 PAS evidence linkage failed`, under no named rule. On the demo profile every literal
  context was sent unread.

  From shn-gateway v1.8.0, every PAS submission and amendment a provider's gateway builds
  is checked once, right after the build, for two edits of its own build that cannot be
  made, each refused `502`, the fidelity of the gateway's own build (refusal rule
  `fidelity`, stage `build`), at every conformance level, with no `Retry-After` and nothing
  sent.
  First, a record the build addresses by its own `resourceType` and `id` (the Coverage,
  the payer's Organization, the Claim's provider) that states either only in another
  spelling (`"ID"`, say), or any record whose `resourceType` is spelled so: such a record
  has no FHIR id, and the build would address it by an id the participant never gave (`it
  states its resourceType or id only in another spelling`). Second, a record the build
  gives an id of its own (the order, the QuestionnaireResponse, and the Provenance of an
  amendment with no report) that spells its id another way, alone or beside its own `id`:
  the build's id would sit beside that spelling, in a body the network's message integrity
  does not seal, since it can be read two ways (`the build's own id for it cannot be set
  beside the id it spells another way`). Once the build carries these records as written,
  a lone member spelled so is carried. Each message follows `502 a record read from the
  system of record cannot be carried as read: `. Every record these checks can refuse is
  one the gateway read from the provider's system: on UC-05 the facility's report is taken
  only by its exact `resourceType` and `id`, and a facility Provenance with no exact `id`
  is refused first by the SDK's build (`422`, the fidelity of the gateway's own build).
  Before shn-gateway v1.16.0 each was refused `422`; before v1.8.0, depending on the
  request, such a request was built and sent or answered as the gateway's own `500`. A
  person the Coverage names spelled so is, as before, refused `422` by the build's own
  party read.

  From shn-gateway v1.8.0, the records a provider's gateway adds to a PAS request it built
  (these clinical records, the records the order's requester leads to and a dispatched
  supplier, each where the request does not already hold it, as the Claim's provider,
  which the build re-encodes, say) are spliced into the request's bytes as read. One that
  reaches the splice and cannot be carried as read (one that is not exactly one JSON
  object, is not UTF-8 or holds a lone surrogate escape, or names a member twice whatever
  its case; an order's requester or a dispatched supplier with no `resourceType` or `id`
  spelled exactly) is refused with `502 a record read from the system of record cannot be
  carried as read: <why>`, the fidelity of the gateway's own edit, before the claim is
  sent (`422` before shn-gateway v1.16.0). Most such records are answered earlier, as in
  earlier releases, by the read that takes them from the system or by E-06: the records the
  order's requester leads to are read strictly, and one that cannot be read so is refused
  with `502 system of record returned an invalid response`, recorded with outcome
  `upstream-error`. From shn-gateway v1.16.0, a dispatched supplier that cannot be carried
  as read is refused before the request is built, whether or not the Claim names it as its
  provider: `502 a record read from the system of record cannot be carried as read: the
  dispatched supplier <the order's performer reference> <why>`, the fidelity of the
  gateway's own build, at every conformance level, with no `Retry-After`. From shn-gateway
  v1.16.0, as before, the gateway's own FHIR connector (`fhirsor`) refuses a supplier that
  names a member twice, or is not exactly one JSON object, at its read (`502 system of record
  returned an invalid response`), so through it this refusal is reached by one that is not
  UTF-8 or holds a lone surrogate escape; a connector that returns the bytes as held reaches
  it with each. Before shn-gateway v1.16.0, a supplier the Claim named as its provider that
  reached the build was refused `502 PAS evidence linkage failed` under no named rule, or, if
  it named a member twice, `500` as the gateway's own failure. From shn-gateway v1.16.0, a
  requesting provider the system names that is an Organization with the payer
  Organization's id is refused before the build too: the request carries each as an entry of
  its own, so it is `502 a record read from the system of record cannot be carried as read:
  the requesting provider is an Organization with the payer Organization's id ...`, the
  fidelity of the gateway's own build, at every conformance level, with no `Retry-After`.
  Before shn-gateway v1.16.0 the SDK's build refused it, answered `500` as the gateway's own
  failure.

  From shn-gateway v1.8.0, when a provider's gateway builds the UC-05 amendment
  itself, the `DiagnosticReport` is the facility's report the gateway read on the
  federated-query leg, with the `Provenance` that attributes it. Once the gateway's
  check shows the report and that Provenance are about the Claim's patient (the
  report's subject names the member directly, or through a Patient the facility
  carried with the member identifier), the only change it makes to the report's
  content is registered edit E-14 (`facility-report-subject-rekey`): it replaces the
  report's `subject.reference` with the Claim's patient reference, when the two
  differ. The rest of the subject (`display`, `identifier`, `type`) and of the
  report is the facility's as it reaches the build. A subject naming the member by
  identifier alone, with no `reference`, is carried as the facility wrote it. A
  report a signature covers (a `Signature` in the report, a signed `Provenance` it
  contains that targets it, or the facility's signed `Provenance` that attributes
  it) is refused when E-14 would change it, `422 signed content cannot be edited
  (E-14, <carrier>)`, and no amendment is sent; a report about anyone else is
  refused `422`, with no edit made. From shn-gateway v1.15.0 a facility `Provenance`
  signed under its own signature member named in any case (such as `Signature`), not
  only `signature`, refuses E-14. From v1.8.0 the gateway's Carried update builder
  then carries the report and the facility's Provenance as written: under the
  facility's own ids, each at an entry whose `fullUrl` is built from its own id, with
  their `meta`, and the Provenance's `target` exactly as the facility wrote it, never
  rewritten or judged by the build (whether it names the report is the payer's content
  check, `pas.update-provenance`; a `target` written as the facility's own `fullUrl`
  names no entry of the amendment, where the report rides under its own id at the
  amendment's base). A report or Provenance the build cannot carry so is
  refused `422`, the fidelity of the gateway's own build, and no amendment is sent.
  From shn-gateway v1.16.0 that holds too for a records Bundle that holds reports
  (entries whose exact `resourceType` is `DiagnosticReport`) none of which states an id
  exactly, so the gateway can pick none to carry: `422 build update bundle failed: the facility's report
  on the federated-query leg cannot be the claim update's evidence: it states no id exactly
  ...`, recorded as the fidelity of the gateway's own build. Before shn-gateway v1.16.0 it
  was refused `502 federated response parse failed: records Bundle holds no report`; a
  Bundle that holds no report keeps that answer.
  Before v1.8.0 the gateway replaced the report's whole `subject` with
  `{"reference":<the Claim's patient>}` and named no edit, and the builder gave the
  report and the Provenance bundle-local ids (the Provenance's `target` rewritten to
  match) and no `meta.profile`, and re-encoded them, so a signature over either no
  longer verified in the amendment.

  An amendment the provider's own client sends is carried as sent, never edited this
  way.
- A **`Provenance`** attributing the DiagnosticReport to its source. The payer's
  gateway checks that a Provenance with an agent targets the supplemental resource
  (from shn-gateway v1.8.0 by the SDK `Responder`'s rule, `ProvenanceTargetNames`:
  exactly `<type>/<id>` or exactly the entry's own `fullUrl`, version-specific only at
  the resource's own `meta.versionId`; before v1.8.0 by spelling, exactly `<type>/<id>`
  or any reference ending in `/<type>/<id>`, and no version-specific one):
  at `strict` it refuses an amendment without one (`403`); at `observe` and
  `structural` it records the defect, and at `none` it does not check; below `strict`
  the amendment reaches the payer, whose own system decides. `ResumePriorAuth` validates that `supp.ProvenanceAgent` has a
  recognized holder/NPI system and nonblank value before calling any builder, so you
  meet that requirement as a named precondition rather than a refusal three legs
  deep.

**One Claim at PAS 2.0.1.** PAS 2.0.1's request Bundle profile
(`profile-pas-request-bundle`) slices its entries by resource type and allows one `Claim`
(`Bundle.entry:Claim` 1..1; 1..2 from PAS 2.1.0), and its update names the prior through
`Claim.related` without carrying it. So at PAS 2.0.1, send one `profile-claim-update` Claim
whose `related[0].claim` names your submission by its identifier, and do not include the
prior Claim. From PAS 2.1.0, include the prior Claim as the IG requires, named by
`related` with relationship `prior`. From shn-sdk v0.63.0, the SDK's update builder
sends exactly that at the line it builds at, as does `ResumePriorAuth`; the SDK declares no
Bundle or Claim profile. A provider's Smart Gateway builds its own amendments (the scenario
flows) with the shn-sdk it is built on: shn-gateway v0.63.0 is built on shn-sdk v0.62.0, so
at PAS 2.0 its amendment still carries the prior Claim, and a later gateway release built on
shn-sdk v0.63.0 sends the update alone. An amendment a gateway builds at PAS 2.1 or 2.2 for
a 2.0.1 payer still carries the prior Claim: one carried at the gateway's own line because the
two share none (§8.6). The Da Vinci reference payers at PAS 2.0.1 (routes `00001` and `00300`) look a prior
named this way up in their own records, and still accept an update that carries it. An
amendment your own client sends is carried as you sent it.

From shn-gateway v0.62.0 and shn-sdk v0.62.0, `ResumePriorAuth` also refuses, before anything is sealed, a `supp.Report`
that is absent, is not a `DiagnosticReport`, or names any `subject.reference` other than the
resume handle's `PatientRef`, `Patient/<member id>` (the authorization's patient): the
bundle it builds names that patient, so a report about any other subject would point at
nothing in it. If your system names the patient by its own id, re-point the report's
`subject.reference` to `PatientRef` before you send it. A report needs no `id` of its
own: the builder gives it the bundle-local one.

**One-call path** (`ResumePriorAuth`):

```go
// resume is the PriorAuthResume written by RunPriorAuth when outcome=="pended".
// supp carries the DiagnosticReport your system holds, as JSON, and the required
// ProvenanceAgent. Read the report from your system: the SDK builds none. Its subject
// must be resume.PatientRef (re-point it if your system names the patient by its own id). For a network test persona, discovery states the report its
// synthetic system holds (DiscoveryPersona.SupplementalReport). The G0151 family's
// resolution itself is NOT evidence-driven — the payer re-pends and its own
// pend-resolution timer is what later flips the same claim to a decision, independent of
// this report's specific content. Provenance is required because the network's own rule
// says supplemental data must carry attribution — not because either payer's verdict
// reads it.
report, err := readDiagnosticReportFromYourSystem(resume.MemberID) // your own read
supp := shnsdk.SupplementalReport{Report: report}
supp.ProvenanceAgent = shnsdk.ProvenanceIdentifier{System: "http://smarthealth.network/ids/holder", Value: "acme-7f3a"} // required
res, err := id.ResumePriorAuth(ctx, c, ep, payer, resume, supp)
// res.Outcome == "pended" against the reference payer: it accepted the amendment and is
// still holding the request. res.Resume carries the continuation.

// Ask for the decision, with your own records for the member, the coverage, the
// requesting provider and the payer.
var records shnsdk.PASInquiryRecords
got, err := id.Inquire(ctx, c, ep, payer, *res.Resume, records)
// got.Outcome is the payer's own latest word: "pended" while pended, "approved" with
// got.PreAuthRef (shape AUTH-NNNN) once it has decided.
_ = got.PreAuthRef

// Or let the client ask for you, for a bounded time you state:
//   id.ResumePriorAuthWith(ctx, c, ep, payer, resume, supp,
//       shnsdk.WithWait(20*time.Second), shnsdk.WithInquiryRecords(records))
```

From shn-gateway v0.62.0 and shn-sdk v0.62.0, `ResumePriorAuth` validates `supp.ProvenanceAgent` and `supp.Report`
before touching the wire — either one missing or unusable returns an error immediately rather than a cryptic
payer rejection.

**What an amendment does, and what decides — measured directly against the reference
payer.** The amendment CARRIES evidence. It does not decide. The reference
payer resolves a pended request by its own internal timer and by nothing else, and an
amendment that lands while the request is pended is answered `200` with a fresh pend (`A4`)
and that timer re-armed — when the amendment's items carry the PAS `infoChanged` extension,
which is what its update path re-evaluates. An amendment whose items carry none (its item
re-sent exactly as submitted, its new evidence outside the items) is answered with the
decision the payer already holds for each item: the pend while its timer has not run, its
resolution after. From shn-sdk v0.62.0, `ResumePriorAuth`'s bundle carries a `Provenance` entry, `infoChanged`
only on items that differ from the submission or that it links the attached report to (the
items the payer's pend asks the report for), and `Claim.related[0].claim` with the original
submission's `identifier`, and at PAS 2.1 and 2.2 also a `reference` to the prior `Claim`
entry the bundle carries; none of those choices changes the payer's verdict. `ResumePriorAuth`
builds at PAS 2.0, so from shn-sdk v0.63.0 its amendment names the prior by the identifier
alone (§7b.2, "One Claim at PAS 2.0.1").

**How the decision reaches you.** By asking. `Identity.Inquire` (or `POST /Claim/$inquire`
through your gateway's ingress) is built from the request you sent and the answer you
received, plus your own records, and reports the payer's own latest word — pended while
pended, decided once decided. Your gateway never holds a leg open waiting for a better
answer, and it never re-queries on your behalf unasked.

If you would rather your own call waited a little, `RunPriorAuthWith` / `ResumePriorAuthWith`
take `WithWait(d)` (with `WithInquiryRecords`), and the originator routes take
`?wait=<seconds>`. Both make a small, bounded number of inquiries and then stop; reaching
that bound is not an error — the result is "pended, and here is the continuation". The
default is no wait, because how long you are willing to wait is yours to state.

**What this bounded wait is not.** Prior Authorization names **Subscription** as the way a
requester learns a decision made later, and states it as a `SHALL`; an inquiry is the
permitted manual status check, and at the 2.2.1 line the guide says it `SHOULD NOT` be used
while waiting for final results. This network offers no notification path yet, so the
bounded wait stands one in. For a payer that decides in seconds it is convenient; for one
that decides in hours or days, keep the continuation and inquire when you are ready.

**Proven scope.** `Identity.ResumePriorAuth` is proven live against the reference payer: the
amendment is accepted and answered, and the payer's answer reaches you as the payer wrote it.
The determination that follows is proven through `Identity.Inquire` on the handle the
amendment's answer returns. The reference payer never answers an amendment
`422 "amendment still insufficient"`; an earlier version of this section said it did.

**Manual leg-by-leg path:**

For a non-Go participant or a Go participant that needs to inspect intermediates:

```
# The supplemental report is the DiagnosticReport your system holds (its id is reportID);
# build only its Provenance:
drJSON   = <your system's DiagnosticReport, as JSON>
provJSON = BuildProvenanceRecord(ProvenanceInputs{Target: "DiagnosticReport/"+reportID,
    AgentIdentifier: &provenanceAgent, Recorded: now})                      # an id of its own: prov-<reportID>, or set ID

# Build the update bundle (Claim.related[] → originalCorrelationID); it carries your
# report and this Provenance as written (from shn-sdk v1.9.0):
updateBundle = BuildConformantClaimUpdateBundleCarried(ConformantClaimUpdateInputs{
    QR: qrJSON, SR: srJSON, DiagnosticReport: drJSON, Provenance: provJSON,
    PASClaimFacts: facts, CertificationType: certType,                         # your own statement (from shn-sdk v0.62.0)
    PriorClaim: PASPriorClaimOf(submittedBundle), Pend: pendedResponse,        # the submission you recorded; the payer's pend
    Provider: providerJSON, Coverage: coverageJSON, Insurer: payerOrgJSON,   # the records the submission named
    PatientRef: patientRef, CoverageRef: coverageRef,
    MemberID: memberID, MemberIDSystem: memberIDSystem,                        # both required
    Corr: updateCorrID, OriginalCorr: originalCorrID, Created: now, Payer: payer})

# Route as pas-claim-update (single originate round-trip, §7):
updResp ← route(pas-claim-update / pas-update-submit → pas-update-response, updateBundle)

# Parse the update response, decision check first (§7b.1):
pended, needed = ParsePendedResponse(updResp)
# pended: the reference payer answers an amendment this way (a fresh pend, A4) —
#         keep the continuation and follow up with $inquire (§7b.2a)
# else:   result = ParseClaimResponse(updResp)   # approved or denied
```

From shn-gateway v0.62.0 and shn-sdk v0.62.0, the SDK has no DiagnosticReport builder: a report's date, category and content are facts
only your system holds. `MemberIDSystem` is the namespace your own records name the
member under; the builder refuses an amendment without it.

`originalCorrID` is the correlation identifier from exchange-1 — the value the
envelope carried when the submit leg was routed (the payer's ledger key for the
pended claim). The `PriorAuthResume` struct persists it as `OriginalCorrelationID`.

The payer answers an amendment with its own decision: approved, denied, or pended
again (with the Task of what it still needs). `ResumePriorAuth` returns that
decision; a pended result carries a usable `Resume`. `shnsdk.Responder` answers an
amendment with its `Adjudicator`'s decision likewise: an approval or a denial
decides the claim (a later amendment of it is refused with `409`), and a re-pend
keeps it pended for a later amendment.

### 7b.2a Following up a pended decision: `$inquire`

A pended decision is followed up with a Da Vinci PAS inquiry (`Claim/$inquire`),
transaction type `pas-claim-inquire`, request operation `pas-inquire`, response
operation `pas-inquire-response` (frames `provider-tpo` → `payer-coverage`, contract
`pa.pas`). **The inquiry leg is served by Smart Gateway v0.45.0 and later**; an older
payer gateway refuses it. (Framed DTR operations, §6.3, need Smart Gateway v0.44.0
and later.)

- **The request.** `shnsdk.BuildPASInquiryBundle(line, …)` builds the inquiry: a
  collection `Bundle` (identifier and timestamp; no `entry.request`, `response` or
  `search`) whose first entry is the inquiry `Claim` (status, type,
  `use=preauthorization`, patient, created, insurer, provider — an Organization or
  PractitionerRole — priority, insurance, and the items asked about with their trace
  numbers), followed by your Patient, Coverage, provider and insurer records, each
  embedded as your exact bytes. From shn-sdk v1.6.0, a dependent's Coverage that names
  a parent (its subscriber or policyHolder) as a Patient record of its own carries that
  parent too, as a Patient entry of its own from your own record
  (`PASInquiryInputs.CoverageParties`), as the submission does. The inquiry carries your
  Coverage as its own bytes, so the parent's entry takes the fullUrl the Coverage's own
  reference to it resolves to. A parent whose record you do not supply, or that cannot ride
  as an entry of its own, is refused (`ErrPASCoveragePartyNotCarried`) and no inquiry is
  built. Where the Coverage names such a parent, so is one whose reference resolves to no
  entry, a Coverage whose beneficiary does not resolve to your Patient's entry (or names
  another version of it), and a subscriber, policyHolder or beneficiary that spells its
  reference member in another case. A Coverage naming no one beside the member is built as
  before. The payer matches on the member identifier plus the
  provider identifier, so the Patient must carry the member id as an identifier with
  a system, typed `MB` (v2-0203) at every line: PAS 2.1.0 is the one line that slices
  it, but the reference payer refuses an untyped member identifier at 2.0 as well, and
  the builder refuses a Patient without one rather than typing it for you. The inquiry
  names at least one item: the builder refuses one with none. The inquiry `Claim.identifier` is the inquiry's own trace number (required
  from 2.1.0; optional in PAS 2.0.1, but send it whenever your system has one:
  a payer may require it, and the Da Vinci 2.0 reference payer refuses an inquiry
  without it). Authorization and administration reference numbers are item
  extensions at every line: PAS 2.2.1 also declares `Claim`-level slices for them,
  but both extension definitions allow only item contexts, which validators
  enforce.
- **The answer.** A `Bundle` of `ClaimResponse`s at 2.0.1 and 2.1.0; a `Parameters`
  with `return` Bundles at 2.2.1. Your gateway relays it to you exactly as the payer
  wrote it, in either shape, with the payer's own media type from shn-gateway v1.10.0
  (earlier releases write it `application/fhir+json`, §6.3).
- **Through the Da Vinci ingress.** A system connected to a gateway's Da Vinci
  ingress sends the inquiry to `POST /Claim/$inquire` on its own gateway, the same
  way it sends a submission to `POST /Claim/$submit`. The request is carried to the
  network as sent, bound to the one member every patient reference in it names — a
  Bundle naming two members is refused — and routed by the Coverage it carries; a
  Coverage naming no payer the gateway can resolve is refused rather than defaulted.
  No SHN state is involved: the inquiry names the authorization, so your system is
  the only thing that has to remember it.
- **Who certifies it.** Neither gateway profile-validates your inquiry or the
  payer's answer; both travel as written. The payer's own system certifies the
  inquiry it receives, so a request that does not meet the prior-authorization
  profile for its line comes back as that payer's refusal, not the network's. This
  matters for one cardinality in particular: PAS 2.0.1 requires the inquiry Claim
  to name at least one item (`Claim.item` 1..\*) and 2.1.0 and 2.2.1 do not
  (0..\*), so an inquiry by authorization number alone that your own system sends
  through the Da Vinci ingress is carried at every line and answered — or refused — by
  the payer. An inquiry built by `BuildPASInquiryBundle` (and so by `Identity.Inquire`)
  always names at least one item.
- **The continuation handle.** A pended `PriorAuthResult.Resume` carries
  `Continuation` (`PriorAuthContinuation`): the PAS line, the payer holder, the
  submitted Claim's identifiers, type and priority, the member id, the provider NPI,
  the items (sequence, product code, service date, trace number, and the numbers the
  payer gave), and the payer's `ClaimResponse` identifiers and authorization
  reference. It holds no clinical content. `NewPriorAuthContinuation` records it
  from a request and its answer.
- **`Identity.Inquire(ctx, client, endpoints, payer, resume, records)`** builds the
  inquiry from the handle and your `PASInquiryRecords`, sends it to the payer the
  handle names, matches the answer to your request by item trace number (or the
  payer's identifiers), and returns the payer's decision. No match or more than one is
  an error (`ErrInquiryNoMatch`, `ErrInquiryAmbiguous`); a handle without
  continuation facts is refused (`ErrNoContinuation`).
- **Waiting.** `RunPriorAuthWith` / `ResumePriorAuthWith` accept `WithWait(d)` and
  `WithInquiryRecords(records)`. The default is no wait (`RunPriorAuth` and
  `ResumePriorAuth` never wait). With a wait, the first inquiry runs 2 s after the
  pend and later ones back off (4 s, then 5 s steps); at most 6 inquiries are sent
  (`MaxPriorAuthInquiries`) and the wait is capped at 30 s (`MaxPriorAuthWait`). The
  cap is the schedule's own reach rather than a round number: the sixth and last
  inquiry falls due at 26 s, so a longer bound would only hold your call open with no
  inquiry left to make. Reaching the bound returns the pended decision, not an error;
  cancellation follows the context. A decision you expect hours from now is not a
  longer wait — it is a continuation you keep and use when you are ready.
- **Keeping the handle.** The continuation is the durable result of a pend: it is what
  you hold between the payer's pend and the payer's decision, and it is yours to
  persist. A participant driving the SDK keeps `PriorAuthResult.Resume` (and with it
  the `PriorAuthContinuation`) in its own system; it holds no clinical content, so it
  can be stored beside your own record of the request. If instead you use a gateway's
  own originator routes, that gateway keeps the continuation for you: it survives a
  restart when the gateway is configured with a database, the answer says which
  (`continuationDurable`), and an id a gateway minted and could not keep is refused
  with `410` — never reported as an id that never existed. See CONFIGURATION.md in the
  gateway module.
- **Payers.** `shnsdk.Responder` answers an inquiry when its `Adjudicator` also
  implements `InquiryAdjudicator` (`Inquire(PASInquiry) (PASDecision, error)`),
  with that decision as a PAS response; otherwise it refuses with `501`. An inquiry
  does not change the Responder's pended-claim state.
- **Standards note.** Prior Authorization's mechanism for learning a decision made
  later is **Subscription**, stated as a `SHALL`, and **this network does not offer
  it**: no gateway on this path subscribes, notifies, or accepts a subscription, and
  no partner integration should be built expecting one. PAS 2.2.1's guidance on the
  inquire operation (`spec-9`) accordingly says a client `SHOULD NOT` use it to wait
  for final results, while PAS 2.0.1 says the client can use it to query for the
  final result. What this network offers is the inquiry: the manual status check, made
  when you choose to make it, plus an opt-in bounded wait that stands in for the
  notification path — never a claim that the bounded wait is what the guide
  prescribes. From shn-gateway v1.13.0 the network carries the Subscriptions Backport
  IG's topic Subscription and its rest-hook notifications for one topic only, CDex's HRex
  Task topic (a payer following the attachment-request Tasks it created, §6.3); PAS's
  Subscription is still not offered.
- **Updating an authorization the payer has already decided.** Not supported here. An
  amendment is for a request the payer is still holding: `shnsdk.Responder` refuses an
  update to a decided claim with `409` and its reason, and a payer that behaves
  otherwise is stating its own policy — the reference payer, for one, accepts such an
  amendment, pends the authorization again and later issues a **different**
  authorization number that replaces the earlier one, so a requester that amends a
  decided authorization must re-read the number rather than assume the one it holds.
  To change a decided authorization, submit a new request.

### 7b.3 UC-08: denied PAS response

`MBR-D-UC08`'s order (`J3490`, an excluded-service family) already comes back
**not covered** on the CRD card — with `ProceedOnNotCovered` set, the flow submits the
PAS claim straight through for the payer's formal determination, with **no DTR leg** at
all (a not-covered card carries no questionnaire).

A denial is a PAS response **Bundle**, like every other PAS answer, whose single
`ClaimResponse` has `outcome=complete` and the Da Vinci PAS reviewActionCode extension
carrying a code. X12 306 defines `A3` as "Not
Certified" — the conformant denial code, and the one this network's own PAS producer
emits. A
`role=payer` holder that native-forwards to the real reference payer (the live preview
network's `conformance-payer`) instead returns `"A2"` on this leg with display "Not
Certified" — a code/display self-contradiction in that reference implementation, not a
different conformant code; this network only ever PARSES it, never emits it. The parser
accepts both `A3` and this observed `A2` shape as a denial signal. There is **no**
`preAuthRef`. The rationale is in `ClaimResponse.disposition` when the payer gave one,
and any notes the payer supplies (an appeal window, a review instruction) are in
`ClaimResponse.processNote[].text`. A payer that gives neither sends neither: the network
adds no rationale or note of its own.

**Parse with `ParseClaimResponse`:**

```go
result, err := shnsdk.ParseClaimResponse(claimRespBytes)
// result.Outcome == "denied"
// result.Denial.ReasonCode == "A3" (or "A2" from the reference payer)
// result.Denial.Rationale == "…" (ClaimResponse.disposition, else the review-action display)
// result.Denial.AppealNote == the payer's own notes, if any (ClaimResponse.processNote[].text)
```

`ParseClaimResponse` navigates
`item[].adjudication[].extension[reviewAction].extension[reviewActionCode]` for the
A3/A2 code. `A3` is a denial, unless another item's `A4` makes the whole response
pended (an `A1` and an `A3` on the same item, or two authorization numbers, are refused
as an error). `A2` is read by whether the response carries an authorization number (a
`number` sub-extension): without one it is the observed reference-payer denial shape
(`denied`); with one it is X12's "Certified – partial", so the result is `approved`
with `Partial` true, `PreAuthRef` from that number, and `Disposition` the payer's own
`disposition`, else the review action's display (no payer this network reaches has been seen sending that shape).
It fails loud on an ambiguous shape — an outcome that is neither `approved`
(`outcome=complete` with an authorization number: a non-empty `preAuthRef`, or a
review action's `number`) nor `denied` (reviewActionCode A3, or the observed
reference-payer A2 denial shape) returns an error rather than a silent mis-parse; so
does a pended decision (read it with `ParsePendedResponse`).

On an approval or a denial the result also carries the payer's decision detail as sent:
`ProcessNotes`, the deciding `ReviewAction` with its X12 886 reasons, and `DenialReasons`,
the CARC and RARC codes on the item adjudications' reasons. From shn-sdk v1.10.0 an
approval's `ReviewAction` is its `A1` action, else its `A6` ("modified") action, where
earlier releases stated none for an `A6` approval; and `OtherReasons` holds every other
reason coding, a reason the payer codes in its own system among them, in the payer's order
and each with its own system, where earlier releases dropped them. `DenialReasons` is
unchanged: CARC and RARC codes only.

**Response shape summary:**

| Outcome | Response shape | Key field |
|---|---|---|
| `approved` | PAS response `Bundle` | Completed ClaimResponse with an explicit authorization number |
| `pended` | PAS response `Bundle` | ClaimResponse `outcome=queued` or reviewActionCode `A4`; Task inputs describe requested items |
| `denied` | PAS response `Bundle` | `outcome=complete` + reviewActionCode `A3` (or the observed reference-payer `A2` denial shape); no `preAuthRef` |

Use `ParsePendedResponse` first (decision check), then `ParseClaimResponse` on
the same bytes when the decision is not pending — this is the dispatch `parsePASOutcome` implements internally
and `ResumePriorAuth` / `RunPriorAuth` call for you.

---

## 8. FHIR conformance obligations

### 8.1 Two-gate posture

All FHIR resources exchanged through the network must conform to their
applicable IG profiles. The network enforces a **two-gate** posture:

1. **Runtime validation** — at the enforcement levels that run checks, a gateway
   validates FHIR resources on egress (before sealing) and on ingress (after
   decrypting) with its FHIR `$validate` endpoint. What each check covers:

   - A resource is checked against the profiles it declares in its own
     `meta.profile`, and otherwise against its base FHIR R4 definition. A
     resource that declares no profile is checked for base R4 shape only, with
     no Da Vinci or US Core profile applied, with one exception: from
     shn-gateway v1.12.0, at `structural` and `strict`, a payer's PAS answer that
     declares no profile is checked against its line's own PAS profile at each
     candidate line, and is valid when any of those lines accepts it. A
     `$submit` or update answer's response Bundle is checked against
     `profile-pas-response-bundle` and a bare ClaimResponse against
     `profile-claimresponse`; an inquiry answer's against
     `profile-pas-inquiry-response-bundle` and `profile-claiminquiryresponse`. From shn-gateway v1.8.0, a profile a
     payload declares that the gateway's validator does not hold (no line the
     gateway consulted holds it) is a check that could not run, `unavailable`,
     never a pass and never a defect of the payload: recorded at `observe` and
     `structural`, and refused at `strict` with the gateway's own `500 profile
     could not be checked: <profiles>`, each profile named by its size and
     SHA-256 as the finding's `unresolvedProfiles` names it. Earlier releases
     read it as a structural defect, refused `422` at `structural` and
     `strict`. A payload module 2 translated between IG lines that declares such
     a profile is refused with the gateway's own `500` at every level, where
     earlier releases refused it `422`. A profile the gateway asks for by name stays a structural defect
     when the validator does not hold it.
   - A few resources a gateway builds are checked against a named profile,
     whatever they declare: the DTR QuestionnaireResponse it sends, against the
     DTR QuestionnaireResponse profile of the leg's IG line; a
     QuestionnaireResponse it populates, against the base R4
     QuestionnaireResponse (one its own engine filled is also checked against
     each profile it declares, which from shn-gateway v1.8.0 it asks for by
     name, so a profile the validator does not hold stays a structural defect
     there, as in earlier releases); a PAS inquiry it builds, against the PAS inquiry
     request-bundle profile of the line; and, from shn-gateway v1.9.0, the CDex
     data-request Task a provider's gateway builds for a facility (UC-05),
     against the `cdex-task-data-request` profile its builder pins, on the lane
     that checks the facility's answer, before it is sent. Earlier releases sent
     that Task unchecked.
   - Of a CDS Hooks request, the draft order is validated, and on `order-select`
     and `order-sign` the Coverage too. A successful (2xx) CDS Hooks answer is
     checked against the CDS Hooks response rules by each gateway at its own
     level: by the payer's gateway, for its own system's answer, and again by a
     provider's gateway that relays it in answer to a request its participant's
     system sent through its Da Vinci ingress. The payer's gateway also
     validates each resource the answer embeds (in a system action or a card
     suggestion's action); the result is recorded, never refused. From
     shn-gateway v0.56.0, a provider's gateway that originated the leg itself
     checks the answer against the same rules at its own level before it reads
     the payer's coverage information from it; earlier releases do not apply
     these rules there. Either way, an answer it cannot read, or one without
     coverage information, stops the exchange (`502`) at every level.
   - A PAS request carried from the participant's own system (the `$submit`
     ingress) is not `$validate`d by the requester's gateway; only the content
     checks and the network rules below apply to it there. From shn-gateway
     v1.13.0, the payer's gateway at `structural` or `strict` checks a carried
     `$submit`, update or `$inquire` before its system sees it, at the payer's
     own level: against what it declares, or, declaring none, its line's request
     Bundle profile (`profile-pas-request-bundle`, or
     `profile-pas-inquiry-request-bundle` on an `$inquire`), valid when any
     candidate line accepts it. It refuses `422 ingress validation failed` with
     the issues (`500` when its check cannot run at `strict`), and never changes
     the request. A PAS submit or update a gateway
     builds from its participant's records is validated: the Bundle for base R4
     shape, and its QuestionnaireResponse attachments against the DTR profile.
     From shn-gateway v1.8.0 the records it builds in keep the profiles your
     system declared (the orders, the Coverage, the persons it names, the
     payer's Organization and an attached report), so each is checked against
     them too; earlier releases dropped those profiles before the check (your
     supplemental report was, as before, also checked on its own).
   - From shn-gateway v0.55.0, a payer's answer to a leg a provider's gateway
     originates itself on its `ORIGINATION_PROFILE` lane (a provider gateway
     that declares one; before shn-gateway v1.0.0, unset meant `demo`), not to a
     request relayed through its Da Vinci
     ingress — the DTR `$questionnaire-package` and `$next-question` answers and
     the PAS ClaimResponse answer to a submit or update — is validated by the
     provider's gateway on ingress, at that gateway's level, against the IG
     lines the gateway supports: first
     the line the leg was sent at (the payer's declared line, or the gateway's
     own line when the payer declared none), then the lines the answer's
     versioned `meta.profile` names, then the lines its structural markers
     claim, then 2.2, 2.1 and 2.0. What the answer claims is read as claims,
     each a set of lines met when any one of them is judged: a versioned
     `meta.profile` claims its line, and a structural marker (`qr-context`,
     `qr-coverage`, `extension-certificationType` or
     `extension-serviceItemRequestType`) claims the lines whose IG packages
     define it where it sits. From shn-gateway v1.0.0, `qr-coverage` claims 2.2
     and the other three claim every line, so they decide nothing on their own;
     no other extension claims a line. The answer is valid if it conforms to any
     line (from shn-gateway v1.0.0, not while the line the leg was sent at, or
     a claim none of whose lines was judged, has a default validator lane that
     has not qualified yet: the check is then unavailable) and is refused only
     when it conforms to none; the finding records
     the line the leg was sent at and each line tried with its verdict, and a
     finding that the answer was valid only on another line is not a defect. If
     no line is valid and the line the leg was sent at could not be checked, or
     a claim the answer makes was met by none of its lines (its validator was
     unavailable, or the gateway has none for any of them), the check is unavailable rather than a refusal
     for structure: recorded at `observe` and `structural`, refused at `strict`.
     Each line beyond the one the leg was sent at gets at most 2 seconds; one
     that does not answer in time is recorded as unavailable for that line. An
     answer that names a supported line the gateway has no validator for is
     recorded rather than refused at `structural`, because that line could not
     be checked. When the gateway has no validator for the line the leg was sent
     at, the first line it actually checks gets the same 2-second bound. At `strict`, an answer whose check cannot run (the validator
     is unavailable) is refused like any other such check. Judging a payer's
     confirmed line alone, more strictly, may be introduced later. From
     shn-gateway v1.0.0 no payer is exempt. A gateway that lists in
     `CONFORMANCE_TOLERATE_PEERS` every payer an exchange was routed by records
     a defect this check finds in that exchange's answer that its level would
     refuse, marked `tolerated: true`, and carries the answer. Only this check
     is tolerated: a check that cannot run is still refused `500` at `strict`,
     and the content rules are not tolerated.
     The list covers the answers the gateway relays through its Da Vinci ingress
     (below) as well. Before shn-gateway v1.0.0, SHN's reference payers were
     exempt, identified by the payer identity the member's Coverage names
     (`urn:oid:2.16.840.1.113883.6.300` `00001`, `00300` and `00301`, and SHN's
     two bridging-demo payers under `urn:shn:demo-payer`, which front `00001`),
     answering a provider gateway that relays their bytes (`ORIGINATION_PROFILE`
     `provider-data` or `demo`): their answers were not validated, because
     their packages did not yet conform (the 2.0 reference payer's DTR package
     fails DTR 2.0.1). Before shn-gateway v0.55.0, a provider gateway on the
     `provider-data` or `demo` lane validated none of these answers.
   - From shn-gateway v0.63.0, a payer's answer that a provider's gateway relays
     to a PAS submission, amendment or `$inquire` its participant's own system
     sent through its Da Vinci ingress is validated at the gateway's level,
     against the same lines as the answers above, for every payer (no reference
     payer is exempt). Where an answer to a leg the gateway originates would be
     refused, it is refused `502` ("ingress validation failed"); a check that
     cannot run is refused `500` at `strict`. From shn-gateway v1.12.0 either
     carries `X-SHN-Delivered: yes` and states it in its OperationOutcome (§6.1),
     since the payer answered. Before shn-gateway v0.63.0 such an
     answer was checked only by the content rules (its answer graph and its
     patient linkage).
   - From shn-gateway v1.0.0, a payer's answer to a DTR `$questionnaire-package`
     request that a provider's gateway relays for its own participant's system
     through its Da Vinci ingress is validated at the gateway's level too, for
     every payer. It is judged at the lines its parameter names claim (a line of
     each family when it uses both families' names, every line when it uses
     neither; §7a.4 maps the names to lines), and is valid when it is valid at
     one of them (at each family, when it uses both). Before shn-gateway v1.0.0
     it was relayed as received at every level, unless the gateway carried it
     into its own DTR line's names (from shn-gateway v0.62.0; from v0.63.0 only
     with `TRANSLATE_IG_LINES=true`, §7a.4). That
     carried it when it was valid at a line of its names, and otherwise judged
     it at one of them (the routed line when it is one of them, else the first
     of them: 2.0, or 2.2 for `packagebundle`). Its refusal is the PAS answer's,
     `502` or `500`, and from shn-gateway v1.12.0 carries `X-SHN-Delivered: yes`
     too, as does a refused answer to a DTR next-question round.
   - No release of a provider's gateway validates, at its level, an `$inquire`
     answer on a leg it originates (it is checked for its shape, not against a
     profile). At `observe` and above, a relayed PAS or inquiry
     answer may also be sent to the validator as certification evidence (the
     gateway's `certify:` log lines); nothing is decided from that. Each line's
     verdict there is `valid`, `invalid`, `unavailable` or `expired`, and only a
     `valid` line is certified. From shn-gateway v0.57.0 a line whose validator
     could not check the message's terminology (a code system it does not hold,
     such as X12's), with nothing else wrong, is `unavailable` and names that
     code system, never `invalid`; so is a 2.1 or 2.2 line whose validator has
     not yet passed its readiness qualification, or stopped answering after
     passing it (a lost connection, or no answer within the certification's
     time) and is being qualified again ("lane not qualified"). From
     shn-gateway v1.8.0 so is a line whose validator does not hold a profile the
     payload declares that no line consulted holds, with nothing else wrong
     (`profile unavailable: <profiles>`); a line that lacks a profile another
     line's validator holds stays `invalid`. A CDS Hooks
     answer relayed through the ingress is checked against the CDS Hooks
     response rules, as above.
   - Of coverage eligibility, both gateways validate the request and the answer:
     the answer the payer's gateway builds from its participant's records or,
     when the payer declares its own endpoint (`PAYER_ELIGIBILITY_URL`), the
     payer system's answer.

   A level applies only to what these checks cover: `strict` refuses a defect a
   check finds, and `structural` refuses broken structure a check finds. Neither
   checks a resource or a profile the list above leaves out.

   Whether those checks run, and what an invalid result *does*, is each gateway's
   own configured choice (`CONFORMANCE_ENFORCEMENT`), not something the network
   imposes. At `none` (from shn-gateway v1.0.0, the default when the value is
   unset) no payload conformance check runs and no finding is recorded; at
   `observe` (the default when unset before shn-gateway v1.0.0) every check
   runs, each defect is recorded as a conformance finding and the message is
   carried as sent, apart from the gateway's registered edits (§7a.4). From
   shn-gateway v0.60.0, a check at `observe` that can only record does not hold the
   message: it is queued and its finding written when the validator answers. The
   queue is bounded, so a check that finds it full is dropped, unrecorded, and the
   gateway logs `gateway: observe check dropped`; the check of a payload the gateway
   itself translated between IG lines still waits, and before shn-gateway v0.63.0 so did
   a payer gateway's checks of the decision ExplanationOfBenefits it built (see the
   gateway's `docs/CONFIGURATION.md`). At `structural`
   every check runs, a message whose structure is broken is refused and every
   other defect is recorded as at `observe`; at `strict`
   the message is refused and the refusal names the rule and the issues behind it.

   At `structural`, broken structure is: a missing required element, an element the
   resource does not define, a value of the wrong JSON type, a value that cannot
   be read (a malformed date, or a code outside a core FHIR code list such as
   `Claim.status`), a CDS Hooks answer that cannot be read, lacks a member CDS
   Hooks requires or leaves it empty, has a member of the wrong type or outside
   its allowed values, or gives app context to a link that is not a SMART app
   link, and a request or answer the gateway
   cannot read. A FHIR validation issue is read by the validator's own message id,
   and only two kinds of FHIR issue are recorded rather than refused: invariants,
   and a code outside its code list (a code the bound value set or code system
   does not contain, or a code system the validator cannot check, licensed ones
   included), as the validator's recognized code-list issues report it. From
   shn-gateway v0.55.0 that includes a code system the validator does not know
   (`Terminology_TX_System_Unknown`). From shn-gateway v1.18.0 it also includes
   a code system a validator on HAPI FHIR 9.0 cannot check, which it reports as
   `UNKNOWN_CODESYSTEM` with diagnostics saying the code system is unknown and
   can't be validated, or that a value set could not be expanded because the code
   system could not be found; at error severity, that message id in any other
   wording is not included. Every other FHIR profile issue —
   cardinality, fixed and pattern values, slicing, extensions, lengths, any
   other terminology issue, or an issue the gateway cannot classify — and every
   fatal issue refuses at `structural` (from shn-gateway v1.8.0, a profile the
   payload declares that no line consulted holds, and that the gateway did not
   ask for by name, is not such an issue but a check that could not run,
   above). Outside FHIR validation
   these are recorded, not refused: CDS Hooks summary length, topic, selection
   behavior (whether it is given, its value, and at most one recommended
   suggestion) and an action's resource, another patient in one message, and the content business rules
   (QuestionnaireResponse attestation, amendment provenance, the EOB decision rules,
   an unresolvable `Claim.insurer`, prefetch the participant's system cannot
   supply). A validator that cannot run is
   recorded at `structural`, not refused. On a PAS 2.1 or 2.2 request Bundle that
   declares the PAS request-bundle profile, the Claim entry may match either of
   two candidate profiles; when only a deeper rule fails the Claim's own profile,
   the validator's reports that the Claim matched neither candidate, and the other
   candidate's own requirements, are recorded as consequences of that deeper
   failure, not refused.
   Your obligation above is unchanged at every level: a gateway that relays your
   non-conformant resource has not accepted it, and the peer you sent it to may be
   configured to refuse it.

   Some checks refuse at every level, because none of them is a statement about
   a peer's conformance: authentication, authority (including a token
   presented with a request other than the one it was issued for), consent, the
   patient binding (each gateway identifies the member the request names by its
   own system), routing, replay, a repeated member name in any body, and the check of a
   payload that gateway itself translated between IG lines. From shn-gateway v0.62.0 an
   answer stamped with another contract line than its leg was routed at is relayed, and
   refused only under `REQUIRE_SHARED_LINE=true`. An answer the
   gateway cannot read is a conformance defect: refused at `structural` and `strict`,
   relayed as sent below them. An answer about another patient is refused at
   `strict` and relayed as sent below it.

2. **Da Vinci gap-report contract** — Da Vinci CRD/DTR/PAS-specific profile gaps
   are tracked in the network's conformance gap report (maintained upstream).

### 8.2 Profiles by transaction type

| Transaction type | Profiles |
|---|---|
| `coverage-eligibility` | `CoverageEligibilityRequest` / `CoverageEligibilityResponse` (base FHIR R4; US Core profiles neither) |
| `crd-order-select` / `crd-order-dispatch` | Da Vinci CRD `CDSHooksRequest` / `CDSHooksResponse` |
| `dtr-questionnaire-fetch` | Da Vinci DTR `$questionnaire-package` input `Parameters` (or the SDC `$next-question` input) / the `$questionnaire-package` collection `Bundle`: the `Questionnaire` plus its dependent Libraries and ValueSets (§7a.1) |
| `pas-claim` / `pas-claim-update` | Da Vinci PAS `Claim` bundle / `ClaimResponse` bundle |
| `pas-claim-inquire` | Da Vinci PAS inquiry request `Bundle` / a `Bundle` of `ClaimResponse`s at 2.0.1 and 2.1.0, a `Parameters` at 2.2.1 (§7b.2a) |
| `federated-query` | Da Vinci CDex `cdex-task-data-request` `Task` (request) / completed CDex `Task` whose `output` contains a US-Core searchset `Bundle` (`DiagnosticReport`/`DocumentReference` records, the facility's identity-binding `Patient`, one `Provenance` per record) (response); from shn-gateway v1.16.0 on the facility's gateway, a request `Task` whose status does not allow it to be fulfilled is answered `422` with an `OperationOutcome` whose issue is a `business-rule`, the facility's own answer — CDex + HRex + US Core |
| `patient-dtr` | Da Vinci DTR `QuestionnaireResponse` |

### 8.3 Terminology

Codes (LOINC, SNOMED-CT, ICD-10-CM, CPT) must be validated against the
network's curated value sets or a terminology service. Do not synthesise or
hallucinate codes; the FHIR validation gate — not the implementation — certifies
conformance.

### 8.4 CapabilityStatements

A provider gateway's Da Vinci ingress and the Hub publish a `CapabilityStatement` at
`GET /metadata`. From shn-gateway v1.12.0 a payer's gateway whose ingress is enabled publishes
its CDex ingress statement: at `GET /metadata`, declaring Task `create` only, and at each
provider's base, `GET /cdex/provider/{provider}/metadata`, declaring Task `create`, with `read`
and `vread` where that provider serves them and, from shn-gateway v1.13.0, `Subscription` where
it takes the payer's Subscription (§6.3). A facility's or a PHG's gateway publishes none. Participants implementing any of these surfaces must
conform to the declared IG canonicals and profiles. (Before shn-gateway v0.63.0 a
payer's Smart Gateway also published the CMS-0057 Patient Access statement there,
declaring `ExplanationOfBenefit` `read` and `search-type`; later releases serve no
Patient Access API.)

- **Provider ingress `GET /metadata`** — the Da Vinci ingress statement for
  foreign EHR/CDS clients calling into the Smart Gateway's ingress edge.
  `implementationGuide` lists one versioned canonical for each `pa.crd`,
  `pa.dtr` and `pa.pas` line the deployment **declares** (§8.6), not every line
  the build can produce. With the default declaration (`pa.crd@2.0` /
  `pa.dtr@2.0` / `pa.pas@2.0`) that is:
  ```
  http://hl7.org/fhir/us/davinci-crd/ImplementationGuide/hl7.fhir.us.davinci-crd|2.0.1
  http://hl7.org/fhir/us/davinci-dtr/ImplementationGuide/hl7.fhir.us.davinci-dtr|2.0.1
  http://hl7.org/fhir/us/davinci-pas/ImplementationGuide/hl7.fhir.us.davinci-pas|2.0.1
  ```
  and the `Claim` resource's `supportedProfile` names the PAS Claim profile
  (`profile-claim|<package version>`) once per declared PAS line.
  `rest[0].resource` declares the FHIR-REST operations the ingress edge
  actually serves: `Claim.$submit` and `Claim.$inquire` (PAS),
  `Questionnaire.$questionnaire-package` (DTR) and
  `CoverageEligibilityRequest.$submit`. From shn-sdk v1.9.0 and
  shn-gateway v1.8.0 it also declares SDC's `Questionnaire.$next-question`
  (`http://hl7.org/fhir/uv/sdc/OperationDefinition/Questionnaire-next-question`),
  an adaptive questionnaire's rounds, which the ingress serves from that gateway
  release on the package fetch's leg and credential. A round is called at the
  adaptive address the package's answer names. Where the gateway re-keyed that
  address to its own ingress, a round sent to the plain
  `Questionnaire/$next-question` endpoint is routed by it, found in the round's
  QuestionnaireResponse's contained Questionnaire. From shn-gateway v1.18.0 a round
  sent there that carries no such address is routed to the payer whose questionnaire
  package, carried by the gateway, issued the Questionnaire it names, and refused when
  no one payer did; before v1.18.0 it was refused. A round carrying more than one
  distinct address is refused. From shn-gateway v1.19.0 it also declares FHIR R4's
  `ValueSet.$expand` and DTR's `Questionnaire.$log-questionnaire-errors`, the calls a DTR
  client makes to its payer beside the package and its rounds (the `dtr-valueset-expand`
  and `dtr-questionnaire-error-log` legs, §4.3), as shn-sdk v1.20.0's
  `WithDTRExpandAndErrorLog` states them. Each is served at the payer's own DTR base on the
  gateway, `/dtr/payer/{payer}/ValueSet/$expand` and
  `/dtr/payer/{payer}/Questionnaire/$log-questionnaire-errors` (the base the adaptive
  addresses the gateway issues for that payer are under), and at the plain
  `ValueSet/$expand` and `Questionnaire/$log-questionnaire-errors` endpoints. A call at a
  plain endpoint is routed to the payer whose questionnaire package, carried by the gateway,
  issued the ValueSet or Questionnaire it names: a canonical named with its version by that
  url and version, and one named with none by its url, across every version the gateway
  recorded for it. It is refused `422` (routing), naming the payer's base, when no one payer
  did, and a gateway that cannot read its record answers `503`. Routing by issuer knows only
  the issuers the gateway has recorded: a url that a second payer also issues, whose package
  the gateway never carried, is routed to the payer whose package it did carry. The
  gateway's exchange record states how each call was matched (`canonical` or `url`). A
  base naming no registered payer is refused `422` (routing). Each call is carried to the
  payer as sent and delivered under its system's own DTR base, and its answer, an expansion
  held to the same answer bound as a questionnaire package's (§4.3), reaches the client as
  the payer's system wrote it, never parsed, apart from a `Location` it states, removed as
  on every DTR answer (E-24); neither call nor answer is judged for its
  conformance at any level. Neither leg names a patient. A `$log-questionnaire-errors`
  report must carry no PHI (DTR-oper-2b): the network never reads it for any, and audits it
  under its own leg. On a provider gateway SHN runs for its own testing behind the hosted
  edge, at that gateway's own host, the plain `ValueSet/$expand` endpoint is not reachable
  yet: a client calls `$expand` there at the payer's DTR base. The provider test endpoint, a
  separate front door to SHN's test provider gateway, forwards both calls at both bases. **CRD is CDS Hooks, not FHIR
  REST** — it is named in `implementationGuide` and the descriptive text only;
  its own discovery document is served separately at `/cds-services`. The
  statement's `implementation.description` reads `(CRD 2.0.1, DTR 2.0.1, PAS
  2.0.1)` whatever the deployment declares; `implementationGuide` is the
  authoritative list. Version-specific endpoint codes for every declared line
  are published at `/.well-known/davinci-configuration` (§8.5).
- **Hub `GET /metadata`** — deliberately **IG-free and resource-free**: the
  Hub is the payload-blind routing plane, so its statement declares
  no `implementationGuide`, no profiles, and no `rest[0].resource` entries —
  only that a JSON service exists here and where its real surface is
  documented. The Hub's two routes (`POST /route`, `GET /transport-key`) are
  network wire contracts, not FHIR REST, and are described in
  `implementation.description` / `rest[0].documentation` instead.

### 8.5 Da Vinci well-known configuration (`GET /.well-known/davinci-configuration`)

The provider gateway's Da Vinci ingress edge (§8.4's provider-ingress
statement) also serves the HRex 1.2.0
[`.well-known/davinci-configuration`](http://hl7.org/fhir/us/davinci-hrex/StructureDefinition/hrex-wellknown)
document — plain TLS, no auth (HRex requires the document be readable without
mTLS; it names public base URLs only). It is absent (404) when the ingress
edge is disabled.

```
GET {provider-ingress}/.well-known/davinci-configuration
```

```json
{
  "identifier": { "system": "urn:shn:participant-id", "value": "acme-provider" },
  "endpoints": {
    "davinci_crd_hook_endpoint#2.0": "https://acme-provider.example.com/fhir",
    "davinci_dtr_qpackage_endpoint#2.0": "https://acme-provider.example.com/fhir",
    "davinci_pas_submission_endpoint#2.0": "https://acme-provider.example.com/fhir"
  }
}
```

- **`identifier`** (REQUIRED, 1..1) — namespaces the holder id under
  `urn:shn:participant-id`. SHN has no FHIR `NamingSystem` for participant ids
  yet, so a URN is used; additive to replace with a resolvable canonical
  later.
- **`endpoints`** — a `<code>#<major.minor>` → base-URL map (HRex endpoint
  values are operation **base** URLs; callers append the actual operation
  path, e.g. `/Claim/$submit`). Each code line derives from the ingress
  edge's own declared `contractVersions` (§2.3) — a build that natively
  speaks a contract earns the matching HRex code with zero new code once the
  contract-to-code mapping exists. Today's mapping:

  | Contract | HRex code |
  |---|---|
  | `pa.crd` | `davinci_crd_hook_endpoint` |
  | `pa.dtr` | `davinci_dtr_qpackage_endpoint` |
  | `pa.pas` | `davinci_pas_submission_endpoint` |

  `pa.pdex` has **no** HRex code here: no gateway declares a `pa.pdex` line
  (from shn-gateway v0.62.0), because no gateway builds a PDex resource: before
  shn-gateway v0.63.0 the payer gateway's decision EOB was base FHIR R4 and did not meet
  PDex, and from shn-gateway v0.63.0 no gateway builds one. The connectivity checks still read a peer's own
  `davinci_pdex_patient_endpoint` as `pa.pdex`.

### 8.6 Version-matched routing

At origination, the Smart Gateway selects — for every contract-mapped leg
(the `pa.crd` / `pa.dtr` / `pa.pas` families named in §8.4) — the highest
contract line **both** the originating build and the recipient share,
deterministically; when they share none, it tries native reach, and otherwise
carries the leg as sent (the order is below). Selection happens entirely at the originating gateway
edge; the Hub stays version-blind — it never inspects `contractVersion`,
which lives inside the seal (§6.3).

**From shn-gateway v0.62.0 a pair that shares no line is carried by default.**
When selection reaches no line of the recipient's, the leg is carried at the
originating gateway's own highest declared line, exactly as built, as if the
two participants were integrated directly. The gateway records the carry: the observer event
`contract.line-carried`, and `request` in the exchange record's `LineCarried`
(`answer` when an answer is stamped with another line than the leg routed).
The same default applies, from shn-gateway v0.62.0, to a request frame claiming
a line the receiver cannot answer at (§6.3), an answer stamped with another
line than the leg routed, the foreign Da Vinci peer filter below, and a CDS
Hooks request from a provider's own system whose walk to the payer's line
would change its bytes (carried as sent, at the line it is in); and, from
shn-gateway v1.8.0, at a payer's gateway, a `$next-question` round framed at
another line than its address names, delivered at the address's line
(recorded, and not refused for the difference; one whose frame claims a line
the payer cannot answer at is refused under `REQUIRE_SHARED_LINE=true`, as
above). The refusals
this section describes are the participant's own opt-in from shn-gateway
v0.62.0: a gateway whose participant sets `REQUIRE_SHARED_LINE=true` refuses
such a pair as `routing`. The setting never changes the line a pair that
shares one routes at.

**Translation between IG lines is not offered.** A gateway translates only under
`TRANSLATE_IG_LINES=true`, a setting kept for SHN's own testing and off unless set (from
shn-gateway v0.63.0; before it, every gateway translated). A gateway that does not translate
never renames a questionnaire package answer (§7a.4): a pair that shares no line is built
natively at a line the recipient declares where the gateway can, and otherwise carried as sent
and recorded, as above.

- **A silent recipient** (no `contractVersions` declared at all — the default
  for a holder that has never registered the field, §2.3) is not treated as
  incompatible: the leg routes at the originating gateway's own highest
  **declared** line for that contract (its `contractVersions` declaration — the
  build's default declaration when none is set — never the highest line the
  build could natively produce). Silence is not disagreement.
- **A non-empty declaration is exhaustive.** Once a recipient declares *any*
  contract-version tokens, that declaration is read as its complete
  capability across every contract, including ones it never mentions. A
  recipient that declares tokens but shares no declared line with this build
  for the leg's contract — or omits the contract entirely from a non-empty
  declaration — gets no shared-line route; the leg then goes to native reach
  (below), and fails closed when it does not reach the recipient (a recipient
  that omits the contract offers no line for it to reach); from shn-gateway v0.62.0 it fails closed only under
  `REQUIRE_SHARED_LINE=true`, and is carried by default (above). This is deliberately **stricter** than the
  operator connectivity-check drift rule, which treats silence on
  one contract as "not drift": routing compares two parties' capabilities to
  decide whether a leg can run at all, drift compares two descriptions of the
  *same* endpoint after the fact.
- **Refusal is a legible `422`** (from shn-gateway v0.62.0, under
  `REQUIRE_SHARED_LINE=true` only), never the Hub's generic `502`/`"hub routing
  failed"`. It names the failing contract, the leg, and both parties'
  declared tokens; a duplicate declared token (admission validates shape only
  and tolerates duplicates by design — the same `messageFrames` precedent)
  collapses to one entry; a recipient whose declaration omits the contract is
  shown as declaring `(contract not declared)`. A participant's gateway, which
  does not translate, ends the message at `no bridge available`. Verbatim
  example — this gateway declares `pa.pas@2.0` only, and `acme-payer` has
  declared `pa.pas@3.0` only:

  ```json
  {"error":"no shared contract line for pa.pas (leg pas-claim): this gateway speaks pa.pas@2.0; recipient \"acme-payer\" declares pa.pas@3.0 — no bridge available"}
  ```

  A gateway SHN sets to translate for its own testing adds, for a leg routed to a
  registered recipient that declares a line of the contract, a parenthetical
  naming the missing bridge ingredient (see "Refusal grammar" below). Even there
  the message ends at `no bridge available`, with no parenthetical, in three
  cases: the foreign Da Vinci peer filter below (the recipient is named
  `"partner Da Vinci endpoint"`), a recipient whose declaration omits the
  contract, and a gateway that itself declares no line of the contract.

- **A pended exchange pins its line at origination.** A PAS submit that
  returns `pended` (§7b) selects its contract-version line once, at the leg
  that ran to `PENDED`, and every resume leg (the ClaimUpdate amend, §7b.2)
  reuses that exact line — it is never re-selected. The pin lives beside the
  already-pinned `recipient` in the provider's in-memory pend state, not the
  durable exchange store — the store is metadata-only by its own invariant and
  gates nothing, so a routing decision cannot live there. A `$inquire` the
  gateway sends for a continuation (§7b.2a) likewise runs at the line the
  continuation records, the submission's line, never re-selected. These are the
  follow-ups the gateway builds itself on its participant's behalf; your system's
  own amendment (`POST /Claim/$submit`) or inquiry (`POST /Claim/$inquire`) is
  carried exactly as sent, never rebuilt. From
  shn-gateway v0.63.0, when nothing reaches that line any more at resume (its
  lane was removed or the line is no longer declared, or, after a restart, a
  default lane has not yet qualified again), the follow-up still goes to the
  same payer about the same pend: it is built at a line the gateway declares
  (one the payer also declares, else the gateway's highest) and carried as
  sent, and the difference is recorded. Only `REQUIRE_SHARED_LINE=true`
  refuses it, as routing, with the message below. A pend or payer the gateway
  cannot resolve is refused as before.
- **The frame stamp verifies the routed line**, not the reverse — see §6.3: a
  responder's framed 2xx answer carries the line it actually built at; the
  originator rejects a stamp that disagrees with the line it routed the leg
  to, and tolerates an absent one. From shn-gateway v0.62.0 it rejects it only
  under `REQUIRE_SHARED_LINE=true`, and otherwise relays the answer and records
  the difference.
- **The foreign Da Vinci peer** (native-forward payer mode, `PAYER_DAVINCI_*`)
  is filtered by the same rule, sourced from the operator's declared
  `PAYER_DAVINCI_CONTRACT_VERSIONS` instead of the registry: a leg whose
  contract shares no line with the operator's declaration is refused
  **before** anything is sent to the partner — zero bytes leave the gateway.
  From shn-gateway v0.62.0 that refusal needs `REQUIRE_SHARED_LINE=true`; by
  default the leg is forwarded as sent and the carry recorded.
  Leaving `PAYER_DAVINCI_CONTRACT_VERSIONS` unset leaves native-forward legs
  unfiltered (today's default). See the gateway's `docs/CONFIGURATION.md`.

**Native capability vs. the declared set — two separate axes (2026-08-11).**
"What a build *can* produce" and "what a deployment *advertises* it speaks" are
deliberately different sets. Selection starts from the second; the first
matters only when two declared sets share no line:

- **Native set.** The Smart Gateway and this SDK build every PA contract at
  **three** lines — `pa.crd@{2.0,2.1,2.2}`, `pa.dtr@{2.0,2.1,2.2}`,
  `pa.pas@{2.0,2.1,2.2}` (before shn-gateway v0.62.0, also `pa.pdex@2.1`, which
  shn-sdk v0.62.0 still names and shn-sdk v0.63.0 does not). Each line's payloads are built
  against that line's own IG package pins and validated against a `$validate`
  lane loaded with *that line's* packages (one validator per line — a single
  server cannot host two versions of the same IG). `shnsdk.NativeContractVersions()`
  is the machine-readable list.
- **Declared set.** What a deployment publishes — in its registration /
  rotation `contractVersions`, its `CapabilityStatement`s' versioned
  `implementationGuide` canonicals, its `.well-known/davinci-configuration`, and
  the `/holders` feed peers select against (§1a, §2.3, §8.4, §8.5). It defaults
  to the canonical `2.0` line (`pa.crd@2.0`, `pa.dtr@2.0`, `pa.pas@2.0`, and before
  shn-gateway v0.62.0 also `pa.pdex@2.1`, which shn-sdk v0.62.0's default still names and
  shn-sdk v0.63.0's does not) and
  is operator-configurable to any **subset of the native set**. From shn-gateway
  v0.62.0 no set names `pa.pdex@2.1`: no gateway builds a PDex resource (before
  shn-gateway v0.63.0 the payer gateway's decision EOB was base FHIR R4, not PDex; from
  shn-gateway v0.63.0 no gateway builds one), so a declaration must not claim it, and a gateway
  whose declared set still names it refuses to boot, saying to remove it. From shn-gateway v0.59.0, a payer's gateway that forwards to its own
  system and declares that system's versions (`PAYER_DAVINCI_CONTRACT_VERSIONS`)
  but leaves its own declaration unset derives it from them: the system's
  `pa.crd`, `pa.dtr` and `pa.pas` lines (before shn-gateway v0.62.0, plus `pa.pdex@2.1`). Declaring a line the build cannot produce is a configuration error that
  fails at boot, not a routing outcome; so is declaring a line with no
  `$validate` lane configured for it, at every conformance level that checks a
  payload. From shn-gateway v0.63.0 a gateway at `none`, which checks none, needs
  no validator: it serves every line it declares with or without a lane for it,
  and, with no validator, never translates between lines (selection, below). All four surfaces read one accessor, so a
  deployment cannot declare one set locally and a different one to its peers.
- **Selection, in order.** (1) The highest common line between the
  *originator's* declared set and the *recipient's* declared set, exactly as the
  rules above describe (a silent recipient: the originator's highest declared
  line). (2) **Native reach**, only when they share none: the highest line the
  recipient declares that this build can natively build and has a `$validate`
  lane for (a default lane counts once it has passed its readiness
  qualification), even though this deployment does not declare it. (3) A
  transform chain, only when native reach finds no line, and only on a gateway
  set to translate for SHN's own testing (above). (4) The
  legible `422` refusal above; from shn-gateway
  v0.62.0, only under `REQUIRE_SHARED_LINE=true`, and by default the carry at
  the originator's own highest declared line. Steps (2) and (3) need a `$validate`
  lane at every level, so a gateway at `none` with no validator never takes
  them: a pair that shares no declared line is carried as sent, or refused under
  `REQUIRE_SHARED_LINE=true`.
- **Honoring an inbound claim is wider than the declared set.** A receiver
  honors a request-frame `contractVersion` claim (§6.3) whenever it can both
  natively build and validate at that line — *native ∩ laned*, which is a
  superset of its declared set. From shn-gateway v0.63.0 a gateway at `none` also
  honors a claim at any line it declares, with or without a lane for it. That is what makes a declared-set change benign:
  a peer still holding the receiver's previous, smaller declaration keeps routing
  legs at the old line and they still complete.
- **A declared set may grow, never swap or shrink.** Adding a line is safe in
  either order (the sender's stale view simply keeps selecting the older line
  until the feed converges). Removing one can strand a pended exchange that
  pinned the removed line at origination and must resume on it verbatim — a
  breaking operation that requires draining pends first. From shn-gateway
  v0.63.0 such a pend's follow-up is carried at the gateway's own line instead,
  and recorded; under `REQUIRE_SHARED_LINE=true` it is still refused, so drain
  pends first there. From shn-gateway v0.63.0, at `none`, a follow-up whose
  builder is certified at the pinned line at build time (today the inquiry) is
  instead built at that line even with no validator lane for it, and is neither
  carried nor refused. See the gateway's
  `docs/CONFIGURATION.md` for the opt-in procedure and the change window.

**Refusal grammar, verbatim.** Each parenthetical names a bare **line**, never a
repeated `contract@line` token, so it cannot duplicate a token already named
earlier in the same message:

- `"no configured validator lane for line …"` — only on a gateway SHN sets to
  translate for its own testing: a no-bridge outcome to a registered recipient
  names this ingredient for the highest line the recipient declares when the
  gateway has no `$validate` lane for that line. A gateway has lanes only for
  lines this build speaks natively, so a line no build speaks, such as
  `pa.pas@2.3` or `pa.pas@3.0`, ends here. A participant's gateway ends the
  message at `no bridge available` instead (the example above).
- `"no bridge to the pinned line … remains available"` — on every gateway, on a pended exchange's
  resume leg only: the pin's original bridge stopped existing between origination
  and resume. From shn-gateway v0.63.0 only under `REQUIRE_SHARED_LINE=true`; by
  default the follow-up is carried at the gateway's own line. From shn-gateway v0.63.0 a gateway at `none` resumes at a pinned line it
  declares with or without a lane for it.

**Ingress does not translate.** A non-native inbound line is a legible 422
(§8.6's earlier "native capability vs. declared set" rules). See the gateway's
`docs/CONFIGURATION.md` for the operator-facing lane configuration.

### 8.7 Extension preservation (carry survivability)

Translation between IG lines is not offered (§8.6), so a participant's gateway
sends no carried content. This section applies only where a gateway SHN sets to
translate for its own testing bridges two lines with a transform chain (§8.6). A downcast that has no
target-line slot for an element **carries** it, byte-faithfully, inside a
registered extension —
`http://smarthealth.network/fhir/StructureDefinition/shn-carried-content` — so
a later upcast can restore it instead of the element being dropped.

That restoration depends on you. **A participant that receives a payload MUST
preserve every extension it does not recognise, and MUST return it unmodified
on the corresponding response.** This is ordinary FHIR extension etiquette — a
receiver ignores extensions it does not understand; it does not strip them —
stated explicitly because the round trip closes only if the intermediate
system honours it. A peer that filters to profile, or that round-trips the
payload through a model that drops unknown extensions, loses the carried
content, and the gateway **cannot detect the loss**: on upcast the only
evidence that anything was carried is the carry wrapper itself, so a stripped
wrapper and a payload that never carried anything are byte-identical. No
in-band signal can fix this (a count or manifest extension is dropped by the
same filter), and the exchange is stateless by design, so nothing out-of-band
remembers what was sent.

Today the obligation is latent: every published line is native on both sides,
so no downcast leaves a gateway. It becomes load-bearing with the first peer on
a line the gateway does not build natively; at that point the partner
self-conformance harness gains a round-trip probe — a payload with a carried
element that must come back intact — as the onboarding check for this
property. Until then, build to the rule: preserve what you do not recognise.

---

## 9. Status and roadmap

### Changelog

- **2026-12-05 — From shn-gateway v1.20.0, a provider's gateway answers its own CDS Hooks coverage refusals at the status its declared CRD lines require (§7a.4).**
  Changed: a provider's gateway that declares only CRD 2.1 and/or 2.2 answers `400` where it
  answered `412` (no coverage; a payor of a coverage the EHR sent it could not read; a payor
  its own read found not there) or `422` (a coverage naming no payer the network registers, or
  more than one; more payors than it reads), as CRD 2.1.0 and 2.2.1 require (hook-13,
  found-32). A gateway that declares CRD 2.0, alone (the default) or with a later line,
  answers as before. The reason, the mark and the exchange record are unchanged.
- **2026-12-05 — From shn-sdk v1.21.0, the message frame's allowlist adds `refusal`, a Smart Gateway's own refusal's rule on an answer frame (§6.3).**
  Added: `refusal` (`FrameHeaderRefusal`), an answer-frame header naming the rule the answering
  Smart Gateway refused on (a network rule, or `conformance` for a check its participant opted
  into), framed only on a refusal it made itself, never on its
  participant's answer; `FrameRefusalRules` lists the rules it may name, and `ParseFrameRefusal`
  reads it by structure. It is that gateway's own sealed claim, read only on a non-2xx answer and
  never passed to the requester's system. A value the frame's JSON would change is refused where
  it is made, and a decoder from before it drops it without error. No Smart Gateway frames it
  yet.
- **2026-12-05 — From the network's deploy, the Hub states `limit` for its refusal of an answer for its size or for room; from shn-gateway v1.19.0, a gateway carries a questionnaire package or value set expansion answer up to 16 MiB and records each refusal of an answer for its size or for room on `limit` (§5.3, §6.1).**
  Changed: the Hub's `502` refusals of an answer over its limit (`response body too large`) and of
  one it has no room to hold (`large envelope budget exhausted`), both marked
  `X-SHN-Delivered: yes`, state `rule` `limit`, where they stated `routing`; its `503` refusal of a
  request it has no room for stays on `routing`. No gateway reads these refusals by the rule the
  Hub states, so what a caller is answered is unchanged.
  Added: from shn-gateway v1.19.0 a requester's gateway states `X-SHN-Answer-Max-Bytes` on every
  leg (22 MiB on `dtr-questionnaire-fetch` and `dtr-valueset-expand`, whose answer body may be up
  to 16 MiB; 8 MiB on every other leg) and holds the opened body to the leg's body limit; a
  recipient's gateway reads its system's answer to the limit the Hub states. An answer over 8 MiB
  takes the gateway's budget for large envelopes, and with no room is refused `502` with
  `Retry-After`, marked delivered.
  Changed: a gateway from v1.19.0 records and attests each refusal of an answer for its size or
  for room on `limit`, where earlier releases recorded `routing`. A requester's gateway before
  v1.19.0 reads a size refusal only on `routing`, so behind a recipient's gateway from v1.19.0 it
  answers its caller its own delivered refusal where it answered `response body too large`:
  still delivered, never sent again.
- **2026-12-05 — From the network's deploy, the Hub can require a custodian on a consent-gated leg, behind a network setting off in every environment (§4.2, §6.1).**
  Added: with the setting on, the Hub refuses `403` a federated query whose token, or an
  involved patient's token, names no custodian (`authz token names no custodian on a
  consent-gated leg`, and `an involved patient's authz token names no custodian on a
  consent-gated leg`), on per-leg authority at every conformance level, recorded `refused`.
  The setting is off in every environment, so nothing changes yet. An environment turns it on
  only where its Authorization Framework mints the custodian, and only after this changelog
  says so one release ahead; then a federated query routes only between a requester and a
  facility that both declare the `custodian` token claim (§2.4), which a Smart Gateway does from
  shn-gateway v1.18.0.
- **2026-12-04 — From shn-gateway v1.19.0, a DTR client's ValueSet `$expand` and `$log-questionnaire-errors` reach its payer's own system through both gateways (`dtr-valueset-expand`, `dtr-questionnaire-error-log`; §2.3, §4.3, §6.1, §8.4).**
  Added: the leg taxonomy gains `dtr-valueset-expand` (`pa.dtr-valueset-expand`) and
  `dtr-questionnaire-error-log` (`pa.dtr-questionnaire-error-log`), each a provider's request to
  a payer, naming no patient, with its own scope (`terminology-only`,
  `questionnaire-error-report`), marked since 1.19.0, so the Hub routes each only to a payer
  whose gateway declares it. A provider's gateway serves each at the payer's own DTR base and
  at the plain endpoint, where a call is routed by the payer that issued the ValueSet or
  Questionnaire it names, and refused `422` (routing) when no one payer did (§8.4); its
  provider ingress statement declares both. A payer's gateway takes both unconditionally and
  delivers each, as sent, under its system's DTR base; the system's answer is carried as it
  wrote it. Neither is judged for its conformance at any level. Before v1.19.0 neither call
  reached a payer through the network.
- **2026-12-04 — From shn-gateway v1.19.0, a requester's `Prefer` reaches the recipient's system, and the answering gateway's edits reach the requester's system, between gateways that declare `v1hdr` (§2.3, §6.1, §6.3).**
  Changed: a payer's and a provider's gateway each declares `"v1hdr"`. A requester's gateway
  frames its system's `Prefer` as sent, only to a recipient that declares it, on every leg (one
  framed for nothing else is framed for it alone), and the recipient's gateway sends it to its
  system on the leg's forward. A `Prefer` stating `return` or `respond-async` is never
  carried, and neither is an `Accept` or a `_format`, on any leg: each is recorded
  (`requestHeadersNotCarried`: `answer-form-not-carried`, `answer-not-carried-async`), never
  refused, and the recipient's system is asked for the answer it gave before. A `Prefer` a
  subscriber's channel names on a notification the recipient delivers wins, and the framed one
  is recorded; `PAYER_DAVINCI_BACKEND_HEADERS` cannot set one. A recipient that answers from
  its own records records each preference framed to it (`recipient-answered-from-records`). A
  `Prefer` framed on a leg other than a subscribe leg is now carried, where v1.17.0 and v1.18.0
  refused it. Added: three refusals, each `400` on message `integrity`, of a framed `format` on
  a leg whose frame carries its query, of one
  that is not one query parameter value, and of a framed `Prefer` or `Accept` that is not an
  HTTP field value; a requester's gateway frames none of them, so they bite only a
  nonconforming gateway's frame. Added: the answering gateway frames `edited` on a `2xx` to a
  requester that declares `"v1hdr"`, and the requester's gateway names those edits in
  `X-SHN-Edited` before its own (`answerEditsStated`, `answerEditsUnregistered`); an `edited`
  that is not a list of tokens, or is over 1024 bytes, is answered `502` on message
  `integrity`, and a list of tokens the gateway cannot read as edit ids is disclosed as
  stated, after its own (`answerEditsNotParsed`). A pair with an older gateway on either side
  is unchanged.
- **2026-12-04 — From the network's deploy, the Hub's error answers state their outcome, the refusing party and the rule beside the error text (§5.1, §6.1, §6.1a, §6.1c).**
  Added: every error body the Hub's `POST /route` and the requester-side binding route answer
  also states `outcome` (`refused`, `unreachable`, `upstream-error` or `other`), and, on a
  refusal, `refused_by` (`hub` or `recipient`) and `rule`, the network rule it rests on, left out
  when the refusal named none. The `error` text, which is for people, is unchanged; a gateway
  should read the members. Every combination the Hub's `POST /route` answers, with the outcome a
  gateway records for it, is pinned in the gateway's `engine/testdata/hub-refusals.json`.
  Changed: the Hub still fails closed when it cannot reach its replay record, and its
  `503 {"error":"replay guard unavailable","outcome":"other"}` now states no `rule`: the Hub's
  own fault, no longer a refusal on `replay`.
- **2026-12-04 — From the network's deploy, the Hub relays the wait a recipient's gateway states when it refuses its own system's answer (§5.3).**
  Added: a recipient's gateway that refuses its system's answer and attests it (a raw `502`
  marked `X-SHN-Delivered: yes`) may state a wait in `Retry-After`, a whole number of seconds from
  1 to 60, for a refusal that passes, such as having no room to hold the answer now. The Hub
  relays that wait beside its own reason and the attested rule, still marked delivered: the wait
  never says a resend is safe. Any other value is not relayed.
- **2026-12-04 — From the network's deploy, a requester states the largest answer it reads, and the Hub holds the answer to it (§5.3, §6.1).**
  Added: `X-SHN-Answer-Max-Bytes` on `POST /route`, a number of bytes in decimal digits and nothing
  else. A value under 8 MiB, none, or one that is not decimal digits reads as 8 MiB, and one above
  the leg's own answer limit reads as that limit (the SDK's `EffectiveAnswerLimit` and
  `MaxResponseBytesFor`). The Hub holds a recipient's `2xx` answer to the limit the value reads as
  and states that limit to the recipient's gateway in the same header; a recipient's gateway that
  does not read the header answers to 8 MiB. An answer over its limit is refused
  `502 {"error":"response body too large"}`, marked `X-SHN-Delivered: yes`; one over 8 MiB is held
  in the same bounded number of large envelopes as a request over 8 MiB, and with no room for it
  is refused `502 {"error":"large envelope budget exhausted"}` with `Retry-After`, still marked
  delivered. Before, the Hub held every answer to 8 MiB and stated none. From shn-sdk v1.20.0 the
  SDK's requesters state their leg's limit and fail an answer over it as too large.
- **2026-12-04 — From the network's deploy, a holder's declared token claims lapse unless its system renews them, and a refused older declaration that states other claims clears them (§2.3, §2.4, §2.5, §4.2).**
  Changed: `GET /holders` serves a holder's `tokenClaims` only while the capabilities
  declaration that holds them is younger than 24 hours, by the registrar's clock against the
  declaration's issue time, and serves an older one's as none, the key absent; the network
  reads them the same way from its next read of the feed (keeping the feed it last read while
  the registrar cannot be reached), so it names a custodian in a token only for holders whose
  declarations are live. A Smart Gateway from shn-gateway v1.18.0 re-declares every 6 hours
  while it runs, so a running one never lapses, and a system rolled back to a release that
  never declares has its claims lapse within 24 hours without a Trust operator's clear. The
  registrar keeps the claims and their time, and the operator view adds
  `tokenClaimsDeclaredAt`, `tokenClaimsAgeSeconds` and `tokenClaimsLapsed`.
  Changed: a declaration refused `409` as not newer than the one held clears the held token
  claims when its own are not them (compared as sets, absent and `[]` alike), recorded as
  `token-claims-cleared` with `scope` `older-declaration-with-other-claims`; it is still
  answered `409`. One stating the held claims keeps them, and a declaration refused before
  this (a replayed assertion, for one) clears nothing, except an older declaration replayed
  within its assertion's lifetime once the registrar no longer remembers the assertion, as
  after a restart, which is refused `409` and
  clears the held claims as any such declaration does.

- **2026-12-04 — From shn-sdk v1.20.0, the message frame's allowlist adds `Accept`, `format` and `edited`, and the capability `v1hdr` declares a holder reads them (§2.3, §6.3).**
  Added: `Accept` (`FrameHeaderAccept`) and `format` (`FrameHeaderFormat`), request-frame headers
  for the `Accept` field and the `_format` parameter a requester's system sent, carried exactly as
  sent; and `edited` (`FrameHeaderEdited`), an answer-frame header naming the registered edits the
  answering side's gateway made, by id, which `ParseFrameEdited` reads by structure in the
  network's edit-id shape (`IsEditID`), at most 16 (`MaxFrameEdits`; `ErrFrameEdited`
  otherwise). Added: the `requestFrames` token `"v1hdr"` (`RequestFrameV1Hdr`):
  a holder's gateway that declares it reads `Prefer`, `Accept` and `format` on a request of any
  leg, and `edited` on an answer. This SDK does not stamp it. A value the frame's JSON would
  change is refused where it is made, and a decoder from before them drops all three without
  error. No Smart Gateway frames them yet.

- **2026-12-03 — From shn-gateway v1.19.0, a payer's system is told which provider the network authenticated as the sender of each CRD hook call (§6.1a).**
  Added: each CRD hook call a payer's gateway makes to its participant's own system within a
  provider's order-select, order-sign or order-dispatch request, and each read of its system of
  record within it, carries `X-SHN-Requester`, as within the provider's other requests. The read
  of the payer's CDS service listing serves every CRD request and names no one, and the CDS
  client JWT the payer's gateway signs a hook call with is unchanged by it. It is on by default,
  with no setting, and changes no body.
  Changed: on these legs a sender the network cannot state reaches nothing of the payer's system,
  answered as on the provider's other requests: the gateway's own `500`, recorded as its own
  failure and never as a refusal, or `403` on `authority`, at every conformance level. Before
  v1.19.0 such a request was carried, naming no sender.

- **2026-12-03 — From shn-gateway v1.19.0, a payer's backend headers never carry a header the gateway sets itself (§6.1a).**
  Changed: a `PAYER_DAVINCI_BACKEND_HEADERS` entry naming `X-SHN-Requester`, `X-SHN-Edited`,
  `If-Match` or `Prefer` is dropped, with a boot warning naming it, and never sent; the rest of
  the setting is kept. Each is the gateway's or the network's statement, so a configured value
  never rides on a call where the gateway sets none.

- **2026-12-03 — From shn-gateway v1.19.0, a PAS request keeps the media type its sender declared, and a payer's `Location` on a `2xx` is removed under a registered edit (§6.3).**
  Changed: a provider's gateway frames a PAS submit, update or inquiry from its system with the
  FHIR JSON media type the system declared (`application/fhir+json` or `application/json`, with
  its parameters), as it frames a DTR operation, and the payer's gateway sends the payer's system
  that type as `Content-Type`, with the matching `Accept` (never the provider's own: the network
  reads a PAS answer as FHIR JSON, §6.3). Before v1.19.0 every PAS request was
  framed and sent `application/fhir+json`. Every published payer's gateway that accepts request
  frames, as each does by default, already sends the framed type, so the change needs only the
  provider's gateway at v1.19.0. Also from v1.19.0, a payer's
  gateway removes the `Location` its system states on a `2xx` answer to a CDS Hooks request, a
  DTR operation, a PAS request, a coverage eligibility request or a CDex attachment submission
  as registered edit E-24 (`answer-location-remove`), recorded in its exchange record: the address
  is in the payer's own system, and earlier releases left it out without a record. What reaches
  the provider's system is unchanged. On a notification delivery's answer and a CDex Task read's
  answer the `Location` is still left out without a record.

- **2026-12-03 — From shn-sdk v1.20.0, the leg table names `crd-visit`, a CRD client's `appointment-book`, `encounter-start` and `encounter-discharge` calls, ahead of its taxonomy row (§4.3, §7a).**
  Added: the leg table names `crd-visit` (with the `pa.` prefix), one leg for a CRD client's
  `appointment-book`, `encounter-start` and `encounter-discharge` CDS Hooks calls to a payer. It
  is marked with the shn-gateway release planned to carry its taxonomy row
  (`TransactionTypeSince`), and has the answer envelope `json`, as the other CDS Hooks legs. Its
  answer limit is the network's 8 MiB. Until its taxonomy row, the network routes it nowhere, and
  no gateway frames or serves it; §4.3 lists the leg once its row lands.

- **2026-12-03 — From shn-gateway v1.19.0, a payer's system is told which provider the network authenticated as the sender of each eligibility, DTR and documentation submission request (§6.1a).**
  Added: each call a payer's gateway makes to its participant's own system within a provider's
  coverage eligibility request (the forward to the payer's declared eligibility endpoint, or each
  read of its system of record the answer is built from), its DTR questionnaire requests
  (`$questionnaire-package` and each `$next-question` round) and its documentation submission
  (`$submit-attachment`) carries `X-SHN-Requester`, as within a provider's PAS request from
  shn-gateway v1.18.0. It is on by default, with no setting, and changes no body.
  Changed: on these legs a sender the network cannot state reaches nothing of the payer's system.
  One the payer's gateway does not hold when the leg opens is answered with that gateway's own
  `500`, its own failure, recorded as such and never as a refusal; one it holds in a role the
  leg does not take as its sender's is refused `403` on `authority`, at every conformance level.
  Before v1.19.0 such a request was carried, naming no sender.

- **2026-12-03 — From shn-gateway v1.18.0, the closed shape of a topic Subscription does not read its `meta.profile`, and carries a `channel.payload` left out whose content is stated (§6.3).**
  Changed: on the PAS topic's and the HRex Task topic's subscribe legs, a Subscription is held to
  its topic by its `criteria` alone. One whose `meta.profile` names PAS's own Subscription
  profile alone (PAS 2.1.0's, as its example writes it), any other profile, or none reaches the
  notifier's system as sent, the network adding no profile, and the notifier's own answer
  reaches the subscriber as sent. A Subscription that states no `channel.payload` value, its
  content stated on `_payload`, is carried too. Before v1.18.0 either was refused `403` on
  authority.
  Changed: the refusal of an extension outside the Backport IG's allowlist, still `403` on
  authority, says why: the network cannot tell whether an extension it does not know widens
  what the notifier's system sends, or to whom.
  Unchanged: a `criteria` other than the topic's canonical, a payload stated as anything but
  `application/fhir+json`, a content outside the topic's, a channel stating no payload and no
  content at all (its notifications would carry no body, which the notification leg cannot bind
  to a subject), a Backport channel-type extension on `channel.type` (it would deliver around
  the network's notification address), and a `modifierExtension` are refused `403` on
  authority; the refusals of those two channels now say why.

- **2026-12-03 — From shn-gateway v1.18.0, a payer's error answer reaches the provider's system with its `ETag`, `Last-Modified` and `Retry-After` (§6.3).**
  Changed: a payer's `4xx` or `5xx` keeps its status, media type and body, as before, and now
  its `ETag`, `Last-Modified` and `Retry-After` too, as its `2xx` has since v1.3.0, on every Da
  Vinci ingress route, so a provider can honour a payer's back-off on `429` or `503` as it would
  directly. Each is carried as sent; one a frame cannot carry is left out and recorded. A refusal
  a gateway writes itself states none of the payer's headers, and the network's own `503`s keep
  their own `Retry-After`. No other header of an answer is carried: a `WWW-Authenticate`
  challenge on a payer's `401` or `403` is about its gateway's own credential to its system and
  names an address inside that system. Before v1.18.0 a non-`2xx` carried none of these headers.

- **2026-12-03 — Hosted gateways and translation between IG lines are not offered (§2.3a, §2.4, §6.3, §7a.4, §8.6, §8.7).**
  Documented, with no change in behaviour. The sections that presented translation between IG
  lines as a participant's opt-in are removed: §8.6 now says it is not offered and that
  `TRANSLATE_IG_LINES` is kept for SHN's own testing, and §8.7 applies only to a gateway SHN sets
  to translate. Where this document described hosted tenants, it now describes gateways SHN runs
  for its own testing; hosted gateways are not offered to participants. The §7a.4 row for answer
  names carried across a DTR line says a participant's gateway carries the answer exactly. Across
  IG lines the network carries every message as sent (§8.6), as before.

- **2026-12-03 — From shn-gateway v1.18.0, a PAS Subscription may name another filter parameter beside its organization filter (§6.3).**
  Changed: a payer's gateway carries another parameter beside the organization filter as
  written, with a modifier, a comparator or a value list, and the payer's system answers it.
  Before v1.18.0 it refused any other parameter `403` on authority. A parameter a payer's system
  could read as the organization filter (`org-identifier`, `orgIdentifier` or `identifier`, any
  case, hyphen or underscore variant of these, or one with a modifier or after a resource type)
  counts as the organization filter, so beside it is refused `403` on authority as the filter
  twice. The organization filter listed for a resource other than `ClaimResponse` is refused
  `403` on authority.

- **2026-12-03 — From shn-gateway v1.18.0, a facility's Smart Gateway refuses a federated query whose token names another custodian (§4.2).**
  Added: the facility's gateway refuses `403`, on per-leg authority at every conformance level,
  a federated query whose token names a custodian other than the facility, an OperationOutcome
  naming `authz token's custodian is not the recipient`, the Hub's sentence for the same rule.
  It refuses before it reads a record or asks the consent service. A token naming the facility,
  or naming no custodian, is answered as before. The network mints no custodian yet, so no
  exchange meets it until it does.

- **2026-12-03 — From shn-gateway v1.18.0, a PAS decision notification's ClaimResponse that names no `applicationReceiverCode` reaches the provider; one with no ClaimResponse is refused on its patient (§6.3).**
  Changed: a payer's gateway checks a ClaimResponse's `applicationReceiverCode` only when it
  names one. PAS 2.0.1 and 2.1.0 define no such extension, and at 2.2.1 the receiver code is
  optional; the address the payer's gateway minted for the one Subscription holds the
  notification to its subscriber. Before v1.18.0 a ClaimResponse naming none was refused `403` on
  authority. A code naming another provider's identifier, or one the gateway cannot read, is still
  refused `403` on authority. A notification whose content carries no ClaimResponse is refused
  `422` on authority, its patient unidentifiable: the leg names the patient its ClaimResponse
  names, for its token and its Audit Plane record. Before v1.18.0 it was refused `403`. A
  ClaimResponse whose extensions, or its TransmissionIdentifiers extension's own, are not an
  array of objects is refused `403` on authority, its receiver unreadable; before v1.18.0 an
  element that was not an object was passed over.

- **2026-12-03 — From shn-sdk v1.20.0, the leg table names a DTR client's `ValueSet/$expand` and `$log-questionnaire-errors` legs, ahead of their taxonomy rows, and `WithDTRExpandAndErrorLog` states the two operations (§8.4).**
  Added: the leg table names `dtr-valueset-expand` and `dtr-questionnaire-error-log` (each with
  the `pa.` prefix), each marked with shn-gateway v1.19.0, the release planned to carry its
  taxonomy row (`TransactionTypeSince`), and each with the answer envelope `fhir`. The expand leg
  carries a DTR client's `ValueSet/$expand` to a payer, the error-log leg its
  `Questionnaire/$log-questionnaire-errors` report; neither names a patient. Until a leg's
  taxonomy row, the network routes it nowhere, and no gateway frames or serves it; §4.3 lists
  each leg once its row lands. The expand leg's answer limit is the questionnaire answer's,
  16 MiB for the body and 22 MiB for its envelope (`MaxResponseBodyBytesFor`,
  `MaxResponseBytesFor`): the value sets a package leaves out for their size are the ones a
  client expands. The error-log leg's is the network's 8 MiB.
  Added: `WithDTRExpandAndErrorLog` returns a provider ingress statement with
  `$log-questionnaire-errors` (the DTR OperationDefinition, one canonical at every DTR line)
  after its `Questionnaire` entry's operations, and `$expand` (FHIR R4's `ValueSet-expand`)
  after its `ValueSet` entry's, the entry added when it has none. Each is documented as reaching
  the payer whose questionnaire package, carried by the gateway, issued what the call names, and
  refused when the call names no one such payer; a report of errors must hold no PHI. A gateway
  states them only from the release that serves them; `BuildProviderIngressCapabilityStatement`
  alone states neither. It refuses, as `ErrDTRExpandAndErrorLog`, a statement it cannot add to
  without losing or repeating something, an operation already stated among them.
  Changed: `BuildProviderIngressCapabilityStatement`'s `$next-question` documentation says how
  shn-gateway v1.18.0 routes a round with no address the gateway re-keyed (the shn-gateway
  v1.18.0 `$next-question` entry).

- **2026-12-03 — From shn-gateway v1.18.0, a `$next-question` round sent to the plain endpoint with no address the gateway re-keyed is routed to the payer that issued its Questionnaire (§8.4).**
  Changed: such a round is routed to the payer whose questionnaire package, carried by the
  gateway, issued the Questionnaire it names, and refused `422` (routing) when no one payer did;
  a gateway that cannot read its record answers `503`, as its own failure. Before v1.18.0 every
  such round was refused. A gateway records, from each questionnaire package answer it carries,
  which payer issued each Questionnaire and ValueSet canonical in it, at which line: no
  questionnaire content and no patient value. A gateway on v1.18.0 still documents the old
  refusal in its provider ingress statement (`GET /metadata`), whose text comes from the shn-sdk
  release it pins; the text says the new routing from shn-sdk v1.20.0.

- **2026-12-03 — From shn-gateway v1.18.0, a Smart Gateway declares the `custodian` token claim, and declares its capabilities again while it runs (§2.4).**
  Added: a gateway declares, with its capabilities, the token claims its SDK understands
  (`tokenClaims`), today `"custodian"`. The network names a custodian in a token only for a
  pair whose holders both declare it, and names none yet. Changed: a running gateway declares
  its capabilities again every 6 hours, each wait moved by up to a tenth either way, so the
  network can treat a declared claim that is not renewed as none. A renewal that fails is
  retried until the next is due and never stops the gateway, and a `409` waits for the next
  renewal, where before it was not resent until the next start. A gateway rolled back to a
  release from shn-gateway v1.1.0 on clears the claim at its first start, since that release
  declares without it; one rolled back to a release that never declares stops renewing it.

- **2026-12-03 — From shn-gateway v1.18.0, a PAS Subscription's organization filter is named `org-identifier` or `orgIdentifier` (§6.3).**
  Changed: a payer's gateway takes `orgIdentifier`, the name the PAS topic's `canFilterBy` and
  the IG's example Subscriptions use, as the same organization filter as `org-identifier`, the
  PAS specification's name, at every PAS line, under the same rule for its values, and carries
  it as written. Before v1.18.0 it refused `orgIdentifier` `403` on authority. A filter naming
  both is the filter twice, refused `403` on authority. `identifier`, 2.0.1's narrative name,
  stays refused `403` on authority: the leg settles no IG line, so nothing in the message tells
  the gateway a Subscription is 2.0.1's.

- **2026-12-02 — This document's scope is both SHN networks, preview and production.**
  Documented, with no change in behaviour: the scope line read "Preview environment — synthetic
  data only … Not for production deployment" and named PDex among the worked flows. It now names
  both networks, preview (synthetic data only) and production; no gateway builds or declares
  PDex.

- **2026-12-02 — From shn-gateway v1.12.0, §8.4 names the payer's CDex ingress statement.**
  Documented, with no change in behaviour: §8.4 said a payer's gateway publishes no
  `CapabilityStatement`. From shn-gateway v1.12.0 a payer's gateway whose ingress is enabled
  publishes its CDex ingress statement at `GET /metadata` and at each provider's base, as the
  shn-sdk v1.11.0 entry's `BuildPayerCDexIngressCapabilityStatement` describes and §6.3 already
  said of each provider's base.

- **2026-12-02 — From shn-sdk v1.19.0, §4.3 names five legs as the payer's requests.**
  Documented, with no change in behaviour: §4.3's account of which legs are a payer's requests
  named three, `cdex-attachment-request`, `cdex-task-status` and `cdex-task-subscribe`. It now also
  names `pas-subscription-signal` and `pas-subscription-notify`, the payer's requests since
  shn-gateway v1.16.0, as the leg table and the leg taxonomy already had them.

- **2026-12-02 — From shn-gateway v1.18.0, a payer's system is told which provider the network authenticated as the sender of each PAS request (§6.1a).**
  Added: each call a payer's gateway makes to its participant's own system within a provider's
  PAS request (the submission, its update, the inquiry, and each interaction of a Subscription to
  the PAS topic, the gateway's own read before an update, a delete or a `$status` included), and
  each read of its system of record within those legs, carries `X-SHN-Requester: <provider
  participant id>; identifiers="<system>|<value> …"`, naming the provider and the NPIs the
  network's registry attests for it, in the form a provider's system receives naming the payer
  on the CDex legs. It is on by default, with no setting, and changes no body: a payer's system
  that ignores it receives what it received before. A claim whose provider organization is not
  one the network attests for the sender is carried, and raises the observer event
  `pas.requester-differs`; it is never refused. The headers a gateway sets on its calls to its
  participant's own system are a closed list, stated in §6.1a.
  Changed: on these legs and on the CDex legs a payer sends a provider, a sender the network
  cannot state reaches nothing of the participant's system. One the recipient's gateway does
  not hold when the leg opens is answered with that gateway's own `500`, and one it holds in
  a role the leg does not take as its sender's is refused `403` on `authority`, at every
  conformance level. Before v1.18.0, on the CDex legs, each was carried with a header naming the
  sender and no identifiers; on the PAS legs, a Subscription create or update was refused on its
  filter, and every other request was carried with no header.

- **2026-12-02 — From shn-gateway v1.18.0, a code system a validator on HAPI FHIR 9.0 cannot check is read as before (§8.1).**
  Changed: a validator on HAPI FHIR 9.0 reports a code system it cannot check as one
  `UNKNOWN_CODESYSTEM` issue, with diagnostics saying the code system is unknown and can't be
  validated, or that a value set could not be expanded because the code system could not be
  found, where HAPI FHIR 8.12 passed the same verdict through under another message id. From
  shn-gateway v1.18.0 the gateway reads that issue as it read the old one: a code outside its
  code list, recorded at `structural`, and part of a terminology gap when every error in the
  result is a code the validator could not check or a slice-match consequence of one, as
  from v1.12.0.
  An error-severity `UNKNOWN_CODESYSTEM` issue in any other wording, such as the validator's own
  `A definition for CodeSystem '…' could not be found`, refuses at `structural`, as before. A
  gateway before v1.18.0 reads the 9.0 issue as `structural`: run the validator tag the gateway
  release's notes name.

- **2026-12-02 — From the network's deploy, the Global Person Consent service answers a facility's consent check only about the facility's own records, under the key the registry holds for it (§3.1).**
  Changed: a facility's `POST /check` (its own consent backstop before a disclosure) is
  verified under the signing key the network's registry holds for the holder its assertion
  names, and only a holder registered as a `facility` is answered, about a check whose
  `custodian` is its own holder id. A facility registered after the network was founded is
  answered once the consent service has read the registrar's holder feed (within seconds of
  its start); until that first read it is refused `503 {"error":"registry not yet loaded"}`
  with `Retry-After: 3`, and may retry. Any other caller, a holder of another role, or a
  signature under another key is refused `401`; a facility asking about another custodian's
  records is refused `403 {"error":"caller is not the custodian it asks about"}`. The
  Authorization Framework's checks are unchanged. A gateway's backstop already asks about its
  own holder id, so nothing you send changes.

- **2026-12-02 — From the network's deploy, a federated query whose token names a custodian goes only to that custodian, and a Trust operator's clear of the declared token claims reaches a founding holder's (§2.4, §4.2, §6.1).**
  Added: the Authorization Framework can sign `custodian` into a consent-gated operation's
  token (`federated-query-submit`) and into each of its involved-patient tokens, behind a
  network setting that stays off until participants run a release that knows the field; even
  then only for a pair whose requesting holder and custodian both declare the `custodian`
  token claim (`tokenClaims`), the custodian the request named. Every other token is minted as
  before. The Hub refuses `403`, on per-leg authority and at every conformance level, a
  consent-gated leg whose token names a custodian other than its recipient (`authz token's
  custodian is not the recipient`), one where an involved patient's token names a custodian
  other than the leg token's, or names one when the leg token names none (`an involved
  patient's authz token names another custodian`), and a token naming a custodian on any other
  leg (`authz token names a custodian on a leg that is not consent-gated`), each marked
  `X-SHN-Delivered: no`, recorded `refused` under the token's patient and each involved
  patient, and never forwarded. It refuses an answer whose token names a custodian as it
  refuses any answer whose token does not authorize it (`502 response leg authorization
  failed`). A token naming no custodian, a leg's own or an involved patient's, is routed as
  before, so with the mint off nothing changes. A gateway that names the leg's
  recipient as the custodian, as the Smart Gateway does, never meets these refusals. A later
  change will refuse a consent-gated token that names no custodian, and this changelog will say
  so one release ahead.
  Changed: `DELETE /admin/holders/{id}/declared-token-claims` clears a founding holder's
  declared token claims, and nothing else of its record or declaration, where it refused a
  founding holder `409`: a founding holder's claims are its own system's declaration, never the
  manifest's. The clear of the declared request frames still refuses a founding holder `409`.
  The network reads a founding holder's declared claims as it reads a registered holder's.

- **2026-12-02 — From shn-sdk v1.19.0, a holder's system declares the token claims it understands, and from the network's deploy, the registrar stores and serves them (§2.3, §2.4).**
  Added: a capabilities declaration (`PUT /register/{id}/capabilities`) may carry
  `tokenClaims`, the claims of the network's per-leg token the holder's running system
  understands, beyond those every release knows. A release that does not know a claim cannot
  verify a token that carries it, so the network will add a claim to a token only where the
  holders it concerns declare it; it adds none today. The SDK's `CapabilityDeclaration` gains
  `TokenClaims`, sent only when set, and `SupportedTokenClaims` lists the claims the library
  understands, today `TokenClaimCustodian` (`"custodian"`). `DeclareCapabilities` refuses a set
  of more than 8 tokens, a token that does not match `^[a-z0-9]{1,16}$`, or one named twice,
  before anything is sent. Absent declares none and `[]` declares that the system understands
  none; neither declares a claim. The registrar stores the set as declared and serves it in
  the holder's row on `GET /holders` (`tokenClaims`, absent when none is declared), a founding
  holder's included. A declaration without `tokenClaims` clears them, so a system rolled back to
  a release that does not declare them clears, at its first start, the claims a later release
  declared. A registration may not carry them, and a rotation keeps them. A registrar that
  predates the field ignores it, and a holder then has none declared. `Holder` and
  `RegistryEntry` gain `TokenClaims` and `DeclaresTokenClaim`, which reads a row without the
  field, or with `[]`, as declaring no claim. A Trust operator clears a holder's claims with
  `DELETE /admin/holders/{id}/declared-token-claims`, the remedy for claims its system can no
  longer replace (§2.4), audited as `token-claims-cleared`. A Smart Gateway declares them once
  its release pins an SDK that knows them.

- **2026-12-02 — From shn-sdk v1.19.0, `Token` carries an optional `custodian`, which the network does not mint yet (§4.2).**
  Added: `Token` gains `Custodian` (`custodian`, `omitempty`), signed after `involvement`. It
  will name the holder whose records a consent-gated operation discloses, so a federated
  query's recipient can be held to the custodian the patient's consent was selected by. Every
  token minted today carries no custodian, so its signed bytes are unchanged and it verifies as
  before. A participant on an earlier release drops the field whenever it decodes and
  re-encodes a token, to verify one or to carry its own, and the signature then fails, so take
  this release before the network mints it. The network will
  mint it only after participants run a release that knows it, and this changelog will say so
  one release ahead.

- **2026-11-30 — From shn-gateway v1.18.0 and shn-sdk v1.19.0, a DTR `$next-question` round and its answer are read under every name the DTR lines and SDC publish (§6.3).**
  Fixed: a round is read bare or under `in` or `questionnaire-response-in` (DTR 2.1.0) or
  `questionnaire-response` (SDC 3.0.0, which DTR 2.0.1 uses, and DTR 2.2.0), whatever its line,
  on the provider's DTR ingress, at the payer's gateway and by `shnsdk.Responder`. Before, a round
  under `in` or `questionnaire-response-in` was refused `400 parse next-question input failed` at
  every level, recorded as `authority`. An answer is read bare or under `out` or
  `questionnaire-response-out` (DTR 2.1.0), `return` (SDC 3.0.0 and DTR 2.2.0) or
  `questionnaire-response` (the name the Da Vinci reference payer answers under). Before, any other
  answer was one the payer's gateway could not read (`answer.shape`), recorded at `observe`,
  refused `502` at `structural` and `strict`, and never compared for its patient; a provider's
  gateway driving the round itself refused it `502` at every level.
  Changed: a round or an answer carrying its QuestionnaireResponse under more than one of those
  names can be read two ways and is refused at every level on message integrity: a round `400`,
  an answer `502` (at the payer's gateway, with the payer's answer recorded `malformed`).
  Whether a name fits the round's line is the validator's judgement, at the participant's own
  level. Answers not noted are unchanged.

- **2026-11-28 — From the network's deploy, the registrar admits route-bound assertions (`htm`, `htu`), and from shn-sdk v1.19.0 `Assertion` carries them (§3.1).**
  Added: a `registrar`-audience assertion may name its route, `htm` (the method) and `htu`
  (the path as sent, with no scheme, host or query), inside the signed payload. The registrar
  admits a bound assertion only on that route, refuses a half-bound one, and checks the
  binding before it uses the `jti`. Its refusal is `403` on a holder-self route and `401` on a
  Trust-admin route, its `type` ending `route-binding`, on authentication. An assertion that
  names no route is admitted as before. `Assertion` gains `Method` and `Path`, `omitempty`,
  so an unbound assertion's signed bytes are unchanged. Nothing sends them yet. A registrar
  from before this change refuses a bound assertion, which its signature check reads as
  forged. A later release will require them, and this changelog will say so one release
  ahead.

- **2026-11-28 — From shn-gateway v1.18.0, a PAS request a gateway cannot read whole is refused on its network primitive on both sides, and an entry after the Claim is the request's own shape (§7a.1).**
  Changed: on the provider's PAS ingress and the payer's PAS inbound, a `Claim/$submit` Bundle
  that is not one JSON document, not a `Bundle`, or whose `entry` is not a list, and a Claim naming
  no patient, are recorded as `authority`; one that repeats a member name or names one in another
  case, as `integrity`; and one past the relay's carrying limits is refused `400 PAS request is past
  the relay's carrying limits: it …` (`limit`), where these recorded `other`. Entries are read in
  document order: one that cannot be read before the first Claim is refused at every level
  (`authority`); one after it is the request's own shape (`request.shape`: carried at `none`,
  recorded at `observe`, refused `400 parse bundle entry failed` at `structural` and `strict`),
  where before each was refused at every level. On the provider's ingress, which routes the request
  by its first Coverage's payor, an entry that cannot be read and could itself be a Coverage,
  before the first readable Coverage or in a Bundle where none can be read
  (`400 PAS bundle's Coverage cannot be read: …`), and a Bundle with no Coverage
  (`400 PAS bundle carries no Coverage`) are refused at every level (`routing`), in that order: a
  Bundle whose only Coverage cannot be read is never told it carries none. An unread entry that
  cannot be a Coverage is read by its place. A payor named by reference beside
  a part that cannot be read is held to the DTR ingress's payor rule (`422 the coverage's payor
  cannot be resolved: …`, `routing`). An entry that cannot be read after the first Claim and could
  itself be a Claim may carry `related[]`, so which leg the request takes cannot be read (`400 PAS
  bundle has an entry that cannot be read and may be a Claim: …`, `authority`); one that cannot be a
  Claim leaves the leg to the entries read. A first Claim whose `related[]` cannot be read is refused
  `400 parse update Claim entry failed` at every level (`authority`), where before it was carried as a
  submission. On the payer's update leg an entry that cannot be read
  before the operative update Claim (the first Claim carrying `related[]`) is refused `400 parse
  update bundle entry failed` at every level (`authority`); after it, it is the request's own shape.
  A Claim whose `patient` is a `urn:` reference beside an entry whose `fullUrl` is neither a string
  nor null names no single Patient, refused `400 cannot identify the patient: …` at every level
  (`authority`); `pas-claim` and the provider's ingress bound and carried it before. Where two network rules refuse one
  request, the first met in reading order records.
  A network rule this gateway decides before the request is sealed and sent decides before an
  opt-in check: the request's own shape, its patient consistency
  (`patient.mixed`) and a member not held where known members are required wait for the network
  rules decided before the request is sealed and sent (on the provider's ingress, the line the
  request is carried at included, where the gateway requires a shared one), and the first of them
  answers only a request none of those refuses. On the provider's ingress, the recipient's key, the
  envelope's size and the Authorization Framework's decision on the leg are judged after them, as
  the request is sealed and sent, and the Hub decides once it is sent. The QR attestation check
  (`qr.attestation`, refused at `strict`) is not held: on the payer's side it is judged after the
  checks every inbound leg makes (the Hub's assertion, the envelope and the leg's token) and before
  the PAS request's own network rules (its read and the patient's binding), and on the provider's
  ingress, where nothing else is held, before the line the request is carried at. An entry the request's subject read cannot read, after the first Claim, is held
  before the others: its shape is that entry (`400 parse bundle entry failed` at `structural` and
  `strict`), never a missing order or Coverage it may be, and at `strict` it answers before
  `403 inconsistent patient`. On the payer's update leg, an entry only the update's own read leaves
  unread is held after them (`400 parse update bundle entry failed`).
  On the provider's DTR ingress, a request without coverage for which the system of record
  supplies no one payer is now recorded as `routing` with its reason; answers are unchanged.

- **2026-11-27 — From shn-gateway v1.18.0, a provider's DTR ingress and a payer's `$next-question` refuse a request they cannot read whole on its network primitive, and an operation the payer does not serve is routing (§7a.1).**
  Changed: on the provider's DTR ingress, a `$questionnaire-package` body that is not one JSON
  document or not a `Parameters`, or whose top-level parameter list cannot be read, is recorded as
  `authority`; one that repeats a member name, as `integrity`; and one past the relay's carrying
  limits is refused `400 questionnaire-package request is past the relay's carrying limits: it …`,
  saying which, recorded as `limit`. A coverage parameter that carries no resource or whose
  resource is not a Coverage is recorded as `routing`, since the Coverage names the payer the
  request is addressed to; a coverage resource that is not an object now answers
  `questionnaire-package coverage parameter is not a Coverage`. An order the ingress cannot read
  before the patient is bound is `authority`; after a coverage, or an earlier order, binds the
  patient, it is the request's own shape, as is a nested `part` it cannot read: carried as sent
  at `none`, recorded at `observe`, refused `400` at `structural` and `strict`, where before each
  was refused at every level. What it cannot read is passed over, never a stop: every resource
  after it is still read, for the payer's lookup and the patient fence alike; and a payor
  Organization reference of any coverage (the EHR's or the system of record's, whether or not
  that payor carries an identifier too; not a contained `#id` one), in a request part of which
  could not be read, is refused `422 the coverage's payor cannot be resolved: …` at every level
  (`routing`) when the request's readable resources do not resolve it, or when it is written
  relative (`Organization/id`), which an Organization of that id in the unread part would answer
  too; one resolved by its Bundle entry's exact `fullUrl` is routed as before, unless what could
  not be read holds a possible twin of that entry (an object whose `fullUrl` is the same, or is
  neither a string nor null; a carried Bundle's entries that are read are never twins), which is
  refused too. A resource that is
  not an object (a string or a list), and a carried Bundle whose entries cannot be read whole (an
  entry that is not an object or null, an entry whose resource is neither an object nor null or whose `fullUrl`
  is neither a string nor null, an `entry` that is not a list or is named in another case),
  count as unread for this rule alone: the patient fence judges them as before, and they are never
  the request's own shape. The payor may
  be in such a part, so the system of record is not asked. A routing rule decides before an opt-in
  check: every opt-in check is held behind the routing rules, so a request a routing
  rule refuses is refused on `routing` at every level, also where an opt-in check would refuse it
  (its unread part or a patient id that is not a FHIR id, `request.shape`; an order naming no
  patient, another patient named or the patient fence, `patient.mixed`; a member the system of
  record does not hold where known members are required). Those refuse only a request no routing
  rule refuses, the first one met in the order the request is read answering. The rules on this
  gateway's own edits (the fill fence, signed content) are judged after them, and the recipient's key,
  the envelope's size and the leg's authorization as the request is sealed and sent, and what the Hub
  decides once it is sent. Under enrichment the
  Patient record is read and appended only once every routing rule has judged the request (none
  for a request a routing rule refuses; the record appended and the request sent are unchanged), and
  a failure to read it refuses at `strict` only such a request. On the payer's
  side, `$next-question` input it cannot read is recorded as `authority` (`integrity` when it
  repeats a member name), input past the relay's carrying limits is refused `400 next-question
  request is past the relay's carrying limits: it …` (`limit`), and a request frame naming no
  operation, or one its DTR leg does not serve, is recorded as `routing`. Answers not noted are
  unchanged.

- **2026-11-27 — From shn-gateway v1.18.0, a payer's gateway refuses a DTR questionnaire-package request it cannot read whole on its network primitive, and carries one whose only unread part is the request's own shape (§7a.1).**
  Changed: a body that is not one JSON document or not a `Parameters` is recorded as
  `authority`, and one that repeats a member name as `integrity`; the answer to both is
  unchanged. A body past the relay's carrying limits is refused `400` saying which limit it
  passed (nesting depth or JSON tokens), recorded as `limit`. A `parameter` or `part` list that
  is not a list, an element of one that is not an object, a resource or coverage resource that
  is not an object, or a `Bundle` whose `entry` is not a list of objects, stops the gateway's
  read of the request. Met before a coverage binds the patient, the request is refused at every
  level, recorded as `authority`, with the first problem in document order: a coverage past it
  could name another patient. Met after a coverage binds the patient, it is the request's own
  shape: carried as sent at `none`, recorded at `observe`, and refused `400` at `structural`
  and `strict` (`conformance`); before, each but the `Bundle` was refused at every level. Fixed: a `Bundle` whose
  `entry` could not be read was carried unexamined, even at `strict`; and a `coverage`
  parameter inside a nested `Parameters` was taken as the request's coverage, so it could choose
  the patient the request was bound to: only a top-level one is the request's now, and a nested
  one is not judged as a coverage (one that is not a Coverage, or has no beneficiary, is carried
  at every level), though a patient it names is another patient the request names. A `Parameters` with no
  `parameter` is read as empty: nested, it is carried; at the root, the request is refused
  `400 questionnaire-package request has no coverage` (`authority`), where it was `400 parse
  questionnaire-package parameters failed`.

- **2026-11-27 — From shn-sdk v1.18.0, `Identity.RenewLease` and `shn renew` renew a holder's registration (§2.4).**
  Added: `Identity.RenewLease` sends a holder's own renewal, `PUT /register/{id}/lease`, signed
  with its current key, and returns a `LeaseRenewal`. Its `Outcome` is `RenewalRenewed`,
  `RenewalRefused` (the registrar's own `403 not-self` or `409 founding-holder`) or
  `RenewalUnknown` (no answer, a redirect, `404`, `405`, a `5xx`, any other `403` or `409`, any
  other status, or an answer it cannot read), and only a renewed outcome comes without an error.
  It follows no redirect. `shn renew` sends it from the CLI and exits `0`, `1` or `3`. Against
  a registrar from before the renewal, the outcome is unknown.

- **2026-11-27 — From shn-sdk v1.18.0, the SDK follows no redirect on a request that carries an assertion, and `DeclareCapabilities` signs at the identity's clock (§3.4).**
  Changed: `Identity.Authorize`, `Identity.DeclareCapabilities`, the originators' Hub sends,
  `PostRaw`, `PostJSON`, and the `shn` CLI's `register`, `rotate` and `send-test` send through
  a copy of the given client that follows no redirect, and read a `3xx` as a failure: `PostRaw`
  and `PostJSON` answer it as a `*StatusError` with its status, and the CLI commands exit `1`.
  Earlier releases followed a redirect and re-sent the assertion to the host it named. The
  given client is not changed. `Identity.DeclareCapabilities` signs its assertion at the
  identity's `Clock`, as `Identity.Authorize` does; earlier releases signed at the wall clock,
  so a registrar on a fixed clock, as in a test, refused it.

- **2026-11-26 — From shn-gateway v1.17.0, a subscribe leg delivers any answer shape that names no patient, whatever the interaction, and carries the subscriber's return preference (§6.3).**
  Changed: the notifier's gateway passes a `2xx` answer that holds nothing but a Subscription,
  an OperationOutcome, no body, or a searchset of Subscriptions and OperationOutcomes, whatever
  the interaction it answers, and a `$status` Bundle naming the Subscription on an interaction
  that names one by id; a
  delete answered with the deleted Subscription, for one, was refused `502` and is delivered.
  The ownership test still decides each Subscription an answer carries: a read's or vread's
  answer that carries no Subscription is now the network's `404`, not `502`, and a delete's or
  `$status`'s answer carrying another's Subscription is the network's `404`. Every containment
  refusal stands. Added: the subscriber's gateway frames the first return preference in its
  system's `Prefer` as sent (`FrameHeaderPrefer`), and the notifier's gateway sends it to its
  system on the interaction's own forward, never on its own read before it. No other preference
  is carried. A return preference a frame cannot carry is refused `400` (`integrity`) at the
  subscriber's gateway, and a framed `Prefer` that is not exactly one return preference at the
  notifier's. Against a notifier's gateway before shn-gateway v1.17.0, the preference is dropped
  and its system answers by its own default, as before.

- **2026-11-26 — From shn-gateway v1.17.0, a PAS request's `Claim.patient` that names a Patient it carries by `#<id>` or `urn:` is identified as that Patient's member (§7b.1, §7b.2).**
  Fixed: a Smart Gateway binds a PAS submission or update whose `Claim.patient` is a `#<id>`
  naming the one Patient the Claim contains, or a `urn:` naming the one Patient entry with that
  `fullUrl`, to that Patient's member, as it binds `Patient/<id>`. It does so on the requester's
  gateway and the payer's, at every conformance level, whether or not the system of record holds
  the member. A contained Patient's member is its member identifier; an entry's member is its id,
  else its member identifier. The request's other subjects that name the same Patient so name the
  same member, so a gateway at `strict` carries such a request, and its involved list names that
  member as the request's patient. Earlier releases bound such a request to an identifier made
  from the reference's text, the same for every request that named its patient so, and at
  `strict` refused it `403 inconsistent patient in PAS bundle`.
  Changed: a PAS submission, update or inquiry whose `Claim.patient` names, by `#<id>` or `urn:`,
  a Patient that holds no member key (a contained Patient with no member identifier or two
  different ones, or an entry with neither an id nor a member identifier) is refused `400 cannot
  identify the patient: the request names its patient by a reference to a Patient it carries that
  holds no member identifier; name the patient by Patient/<id>, or give that Patient one member
  identifier`, recorded as `authority`, at every conformance level, before anything is read from
  the system of record. Earlier releases bound such a submission or update to an identifier made
  from the reference's text below `strict` and refused it `403 inconsistent patient in PAS bundle`
  at `strict`, and refused such an inquiry `400 PAS inquiry Bundle missing Claim.patient`.
  A `Responder` reads `Claim.patient` the same way from shn-sdk v1.18.0. It
  answers a submission or update that names its patient's entry by `urn:`. It refuses one that
  names a contained Patient `400 incomplete PAS request graph` before its Adjudicator is asked,
  because its answer cannot yet restate a contained Claim patient, and one naming a Patient that
  holds no member key with the text above. Earlier releases refused each `403 inconsistent
  patient in PAS bundle`. It refuses an inquiry naming a Patient that holds no member key with
  the text above too, where shn-sdk v1.17.0 refuses it `400 cannot identify the patient: the
  request names its patient by a reference that names no one`, and earlier releases `400 PAS
  inquiry Bundle missing Claim.patient`.

- **2026-11-25 — From shn-sdk v1.17.0, the message frame's allowlist adds `Prefer`, a subscribe leg's return preference (§6.3).**
  Added: `Prefer` (`FrameHeaderPrefer`), a request-frame header for a subscription's subscribe
  leg: the first return preference the subscriber's system sent in its `Prefer` field, carried
  exactly as sent. No other preference crosses the network. A value the frame's JSON would
  change is refused where it is made. A decoder from before it drops it without error.

- **2026-11-23 — From shn-gateway v1.17.0, a CDex attachment submission is identified as the attachment request it answers, and that request from its own subject Patient (§7).**
  Changed: a Smart Gateway identifies the patient of the CDex attachment request
  (`cdex-attachment-request`), on the payer's gateway and the provider's, from the Patient its
  `Task.for` names among the resources the Task contains, as the other legs identify theirs (§7):
  for a member the system of record does not hold, from that Patient's birth date and family
  name, whatever system the Task names the member's number under, else from the member number
  alone; a Task whose `Task.for` names no Patient it contains is identified as before. A Task
  whose subject Patient has neither, and that also carries another Patient for the member with
  both and another person under the member's number (a coverage's subscriber, policyholder or
  payor), is refused `422 cannot
  identify the patient: the request's own Patient for its member has no birth date and name, and
  its member number is shared with another person it carries (a coverage's subscriber,
  policyholder or payor)`, recorded as `authority`, at every conformance level. Each gateway that
  carries an attachment request records its tracking identifier (the `Task.identifier` typed
  `cdex-temp#tracking-id`, its system and value) with the other participant, the member and the
  patient it identified, for six months from the record's last change. A `$submit-attachment`
  (`cdex-attachment-submit`) for a member the system of record does not hold, sent between the
  same two participants, whose `TrackingId` names that tracking identifier and whose `MemberId`
  is that member, is identified as that request was, before anything it carries is read for its
  binding, so nothing it carries refuses it for the patient it names. Any other such submission is
  identified from its `MemberId` and the Patients it carries at its top level, never from its
  attachment content, and, when it is carried, the gateway raises the observer event
  `cdex.request-unpaired` with the reason; a submission that answers a pended prior authorization
  rather than an attachment request is one. Such a submission is refused `400 cannot identify the
  patient: the request carries no Patient for its member …`, recorded as `authority`, at every
  conformance level, when its top level carries another person under the member's number and no
  Patient of the member's own with a birth date and family name. A tracking identifier carried again for another patient or member names no one
  request until its record expires. A member the system of record holds is identified by it, as
  before.
  Earlier releases identified both legs from every Patient each carried for the member, attachment
  content included, so a request and the submission answering it could be identified
  differently. Each pair below is a request and its answer before and from shn-gateway v1.17.0,
  on both gateways, at every conformance level. (1) The CDex IG's own attachment-request example,
  whose contained subject Patient has a birth date and family name and names the member under the
  payer's identifier system: identified by the member number alone before, by the subject
  Patient's birth date and family name now. (2) A Task whose subject Patient has both, beside
  another contained Patient for the member (the member's number as its member identifier, another
  id) whose demographics differ: identified by that other Patient before, by the subject Patient
  now. (3) A Task whose subject Patient has neither, beside that other Patient with both:
  identified by that other Patient before, by the member number alone now. (4) (3)'s Task where a
  contained Coverage names that other Patient as its beneficiary and its subscriber is another
  person under the member's number: identified by that other Patient before, refused `422 cannot
  identify the patient: the request's own Patient …` now. (4a) (1)'s Task beside a contained
  Coverage whose subscriber is another person under the member's number: refused `422 cannot
  identify the patient: the request carries no Patient for its member …` before, identified by
  the subject Patient now; with a subject Patient that has neither, refused with that text before
  and now. (5) A submission answering no request
  the gateway carried, whose attachment content carries a Patient for the member with a birth
  date and family name: identified by that Patient before, by the member number alone now, with
  `cdex.request-unpaired` (`no-record`). (6) A submission answering (1)'s request, with its
  tracking identifier and member: identified by the member number alone before, as the request
  was, and by the request's subject Patient now; with a Patient for the member in its attachment
  content, identified by that Patient before, unlike its request, and by the request's subject
  Patient now. (7) A submission answering no request, whose attachment content holds a Coverage
  whose subscriber is another person under the member's number, and no Patient for the member
  with a birth date and family name: refused `400 cannot identify the patient: the request
  carries no Patient for its member …` before, identified by the member number alone now. (8) A
  submission whose top level carries such a Coverage, naming as its beneficiary a Patient for the
  member with both that only its attachment content carries: identified by that Patient before;
  refused `400 cannot identify the patient: the request carries no Patient for its member …` now
  when it answers no request, and identified by the request's subject Patient when it answers
  (1)'s request. (9) A submission answering (1)'s request whose top level carries such a Coverage
  and no Patient for the member anywhere: refused `400 cannot identify the patient: the request
  carries no Patient for its member …` before, identified by the request's subject Patient now;
  answering no request, refused with that text before and now.
- **2026-11-23 — From shn-gateway v1.17.0, a member the system of record does not hold is identified from the request's own subject Patient (§7).**
  Changed: a Smart Gateway identifies a member its participant's system of record does not hold
  from the Patient the leg's subject reference resolves to inside the request (its subject
  Patient), requester and payer alike: the federated query's `Task.for` naming a Patient the Task
  contains, on the requester's gateway (the facility's identifies only a member its system of
  record holds, as before); CRD's `context.patientId`, the one prefetch Patient with that id; the
  DTR questionnaire package's subject and a `$next-question` round's
  `QuestionnaireResponse.subject`, the one Patient the request carries with that id; coverage
  eligibility's `CoverageEligibilityRequest.patient`; and a PAS submission's, update's or
  inquiry's `Claim.patient`, the Patient entry or contained Patient it names. Its birth date and
  family name decide the identifier, and another Patient the request carries for the member does
  not change it. A subject Patient without both is identified by the member number alone, unless
  the request also carries another person under the member's number (a coverage's subscriber,
  policyholder or payor): it is then refused `400`, recorded as `authority`, at every conformance
  level: with `cannot identify the patient: the request's own Patient for its member has no birth
  date and name, and its member number is shared with another person it carries (a coverage's
  subscriber, policyholder or payor)` where it carries another Patient for the member with both,
  and otherwise with the text for a request that carries no Patient for its member with a birth
  date and name. A request whose subject reference resolves to no Patient it carries is identified
  as before. A member the system of record holds is identified by it, as before. The CDex
  attachment request and submission are in the entry above. The involved list is unchanged,
  except that in a coverage-eligibility batch another request whose subject Patient carries no
  birth date and family name, beside another Patient for its member with both, is counted
  `unknown-member`: it is never named under an identifier derived from its member number alone,
  and earlier releases named it under that other Patient's identity.
  Earlier releases identified the member from every Patient the request carried for it; some
  requests were identified or refused differently. Each pair below is a request and its answer
  before and from shn-gateway v1.17.0, on both gateways unless named. (1) On CRD order-select, the
  DTR questionnaire package and `$next-question` round, a PAS submission, a PAS inquiry and
  coverage eligibility, and on the requester's gateway for the federated query, a subject Patient
  with a birth date and family name beside another Patient for the member (the member's number as
  its member identifier, another id) whose demographics differ: identified by the member number
  alone before, by the subject Patient's birth date and family name now. (2) On CRD order-select,
  the DTR questionnaire package and `$next-question` round, a PAS submission, a PAS inquiry and
  coverage eligibility, and on the requester's gateway for the federated query, a subject Patient
  without them beside another Patient for the member with them: identified by that other Patient
  before, by the member number alone now. (3) On a PAS submission and CRD order-select, that
  request where the Coverage names the other Patient as its beneficiary and its subscriber is
  another person under the member's number: identified by that other Patient before, refused `400
  cannot identify the patient: the request's own Patient …` now at `none`, `observe` and
  `structural`; at `strict`, PAS refused it `403 inconsistent patient in PAS bundle` before and
  now, CRD's payer `400 inconsistent patient in order-select` before and now, and CRD's requester
  `403 inconsistent patient reference in ingress payload` before and `400 cannot identify the
  patient: …` now. (3a) On a PAS inquiry and coverage eligibility, (3)'s request, at the leg's
  binding: identified by that other Patient before, refused `400 cannot identify the patient: the
  request's own Patient …` now at every level. (4) On a PAS submission and CRD order-select, a
  subject Patient with a birth date and family name whose Coverage's subscriber is another person
  contained under the member's own id: refused `400 cannot identify the patient: the request
  carries no Patient for its member …` at every level before, identified by the subject Patient
  now; with another Patient for the member beside it (another id), CRD's requester refuses it at
  `strict` `403 inconsistent patient reference in ingress payload` now. (5) On a PAS submission
  and CRD order-select, a subject Patient with them beside a Patient under the member's id
  contained in another resource with other demographics, whose Coverage's subscriber is another
  person under the member's number: refused `400 cannot identify the patient: …` before (on PAS at
  `none`, `observe` and `structural`, and `403 inconsistent patient in PAS bundle` at `strict`
  before and now; on CRD at every level), identified by the subject Patient now. (6) Requests (4)
  and (5) with a subject Patient that carries neither fact are refused as before. (7) A PAS
  submission whose `Claim.patient` is the `urn:uuid:` `fullUrl` of its one Patient entry, which
  carries a birth date and family name: identified by that reference alone before, by it and the
  Patient's birth date and family name now (at `strict`, refused `403 inconsistent patient in PAS
  bundle` before and now). For a request whose identifier changes so, an earlier leg recorded
  before the upgrade is not matched by a later leg sent after it, as when a later leg carries a
  different Patient.

- **2026-11-23 — From shn-gateway v1.17.0, a PAS request module 1 builds carries the records the provider's QuestionnaireResponse contexts name, or is refused (§7b.2).**
  On the provider-data origination profile, each record a DTR `qr-context` names beside the
  exchange's own order and Coverage (a ServiceRequest, DeviceRequest, MedicationRequest,
  NutritionOrder or Encounter) is read once from the provider's system of record and carried
  as read, with the records its requester leads to, as PAS spec-13 requires. A context the
  build cannot carry is refused `502` before the payer, on the fidelity of SHN's own build:
  one the system does not hold, one about another patient or naming none, one referencing a
  record no context carries, an Appointment, and, on the demo profile, any literal context
  the request does not carry. Earlier releases carried such a context unread. A logical
  context, named by identifier, is unchanged.

- **2026-11-23 — From shn-gateway v1.17.0, registered edit E-06 also re-keys the records a provider's QuestionnaireResponse contexts name (§7b.2).**
  E-06 (`evidence-subject-rekey`) is registered per type, at the element each type names its
  patient by: `subject` on a Condition, Observation, ClinicalImpression, Goal,
  DiagnosticReport, ServiceRequest, DeviceRequest, MedicationRequest or Encounter, and
  `patient` on a NutritionOrder. A type outside the registry is never re-keyed. The five
  request and encounter types are new: when the provider's system holds the member's Patient
  under its own id, a record a `qr-context` names is re-pointed to `Patient/<member id>` at
  that element before it is carried, the request names E-06, and one a signature covers is
  refused `502 signed content cannot be edited (E-06, <carrier>)`.

- **2026-11-22 — From shn-sdk v1.17.0 and shn-gateway v1.17.0, every leg's patient reference is read by FHIR's reference forms (§4.3, §7, §7a, §7b).**
  Changed: a Smart Gateway reads the patient of coverage eligibility, the federated query, the
  CRD order legs, the DTR questionnaire package and next question, and the patient-authored DTR
  item by the forms a PAS request's `Claim.patient` is read by (the 2026-11-20 entry): by its
  structure, never by finding `Patient/` in its text. A patient reference that names no Patient
  so, such as `urn:Patient/<id>`, `Group/<id>`, `Patient/<id>/x`, `Patient/<id>%2Fx`, or a bare
  id, names no one: it is refused on `authority` at every conformance level, before your system
  is asked, with the text the leg gives a reference that names no one (`400 cannot identify the
  patient: the request names its patient by a reference that names no one`; coverage
  eligibility `400 eligibility request names its patient by a reference that names no one, so
  the request names no patient to bind`; the DTR questionnaire package its own `400` or `403`
  when nothing else in it names the patient). Earlier releases read the member from the text
  after `Patient/`, and the federated query refused some such references `400 federated query
  rejected` (the provider's gateway) or `403 query rejected` (the facility's).
  Changed: a CDS Hooks `context.patientId` is a Patient's id. The one relative `Patient/<id>` is
  read as its id, as before; any other value holding a `/` names no Patient, and is refused so.
  Changed: an `http` or `https` reference names its Patient's id under any base, so an absolute
  reference whose id is not a FHIR id binds that id: the federated query and coverage eligibility
  in a Bundle refused some such references before. On the CRD order legs, which declare the EHR's
  own server (`fhirServer`), an absolute reference names the EHR's patient only on that server, as
  before; one on any other server names a resource there, another patient.
  Changed: on the CRD order legs, the consistency check reads a versioned reference to the
  request's patient, an absolute one on the EHR's own server, and a `#<id>` naming the order's
  one contained Patient for the member, as the request's patient. Earlier releases compared some
  of them as written, and a gateway at `strict` refused the request.
  Changed: a gateway at `structural` or `strict` refuses, as the request's own shape
  (`request.shape`), a patient reference naming its Patient by an id that is not a FHIR id, on each
  of these legs; at `none` it binds that id as written, and at `observe` it records the finding.
  Changed: the DTR questionnaire package's involved list records a reference that carries a
  `Patient` segment but names no Patient (`request-unreadable`), as every other leg's does.
  Changed: a `Responder` reads a reference elsewhere in a PAS submission, update or inquiry that
  carries a `Patient` segment but names no Patient by these forms as a reference to a patient it
  cannot know, never as another patient by its text. Its answer restates the request's
  resources, and every reference among them must resolve in the request: one the request's
  Bundle does not resolve, such as a `urn:Patient/<id>` no entry has as its `fullUrl`, is refused
  `400 incomplete PAS request graph` before the `Adjudicator` is asked. One the Bundle resolves
  is answered: an `Adjudicator` that implements `PASSubmissionAdjudicator` receives it in
  `PASSubmission.UnreadablePatientReferences`, and an `InquiryAdjudicator` in
  `PASInquiry.UnreadablePatientReferences`. Earlier releases read such a reference by its text:
  they refused a submission or update `403 inconsistent patient in PAS bundle`, and an inquiry
  `403 inconsistent patient in PAS inquiry`, when the text after its last `Patient/`, less a
  trailing `/_history/<version>`, was not the request's member, and refused an inquiry whose
  Coverage beneficiary was such a reference with something other than `/` just before its last
  `Patient/`, such as `urn:Patient/<id>` or `#Patient/<id>`, `403 inquiry Coverage is for another
  patient`, whatever id it held. A payer's Smart Gateway below `strict` carries both kinds to the
  payer. A reference that names another patient by its structure is refused `403` by a
  `Responder`, as before, which a gateway refuses only at `strict`.
  Changed: a `Responder`'s CRD order-select reads `context.patientId`, the order's subject and
  the Coverage's beneficiary as a gateway does. A `context.patientId` that names no Patient is
  refused `400 cannot identify the patient: the request names its patient by a reference that
  names no one`. A versioned reference, an absolute one on the EHR's own server, or a `#<id>`
  naming the resource's one contained Patient for the member names the request's patient, and
  one that only looks like a patient's is answered, not refused `400 inconsistent patient in
  order-select`. A request that names its patient nowhere (`context.patientId` and both
  subjects blank, in the same spelling) is refused `400 missing context.patientId` when
  `context.patientId` is absent or empty, and `400 cannot identify the patient …` otherwise, as
  a gateway refuses it at every level; earlier releases answered it, or refused it `400
  inconsistent patient in order-select` when its subjects were on the EHR's own server.
  Changed: a `Responder`'s DTR questionnaire package reads the Coverage's beneficiary and the
  order's subject by these forms, as a gateway does:
  - from shn-sdk v1.17.0 and shn-gateway v1.17.0, one that carries a `Patient` segment but that FHIR's reference grammar reads as no
    reference at all, such as `Group/1/Patient/<id>`, `Patient/<id>/x` or `urn:Patient/<id>`,
    is not the request's patient: beside a reference that names the patient, a request with a
    coverage is answered, as a gateway at `none` or `observe` carries it;
  - from shn-sdk v1.17.0, one the grammar reads as a reference to another resource type is refused `400
    questionnaire-package request names a coverage beneficiary or order subject that is not a
    Patient reference`. That includes an absolute reference whose last two segments are a resource
    type's name and an id, whatever its base holds, such as `http://x/fhir/Patient/<id>/Basic/2`
    or `http://x/fhir/Patient/Abc/x`;
  - from shn-sdk v1.17.0 and shn-gateway v1.17.0, with nothing else naming the patient (a coverage, an order, a `Patient` resource or another
    resource's patient reference, in any parameter), a request whose beneficiary or order
    subject only looks like a patient's is refused `400 questionnaire-package request names a
    coverage beneficiary or order subject that is not a Patient reference`; a gateway refuses
    it at every level too, with the first problem it meets in document order;
  - from shn-sdk v1.17.0 and shn-gateway v1.17.0, the request's patient is the one the first coverage beneficiary that reads names; where
    none reads and a beneficiary or order subject only looks like a patient's, it is the first
    patient named anywhere in the request. It is bound as a gateway binds it: one that does not
    read as a Patient's id is refused `400 next-question request carries no patient subject`,
    and one that names no one (such as `Patient/ `) `400 cannot identify the patient …`. A
    gateway refuses these at every level;
  - from shn-sdk v1.17.0 and shn-gateway v1.17.0, where no coverage beneficiary reads and a beneficiary or order subject only looks like a
    patient's, a request that holds, outside its coverages and orders, a `part` that is not a
    list or holds an element that is not an object, a resource that is not an object, or a
    nested `Parameters` with no `parameter`, is refused `400 questionnaire-package request names
    a coverage beneficiary or order subject that is not a Patient reference`, even where it
    names a patient elsewhere; a gateway refuses it at every level too, with the first problem
    it meets in document order.

  Earlier releases read these references by their text after the last `Patient/`; some requests
  were answered or refused differently. Each pair below is a request (with one supported
  questionnaire) and its answer before and from shn-sdk v1.17.0: beneficiary `Patient/p1`, order
  subject `Group/1/Patient/p9`: `403 … covers more than one patient` before, answered now;
  beneficiary `Patient/p1`, order subject `Patient/p9/x`: `403 … covers more than one patient`
  before, answered now; beneficiary `Patient/p1`, order subject `urn:Patient/p9`: `400 … not a
  Patient reference` before, answered now; beneficiary `Patient/p1/x`, nothing else: answered
  before, `400 … not a Patient reference` now; beneficiary `Group/1/Patient/p1`, nothing else:
  answered before, `400 … not a Patient reference` now; beneficiary `Group/1/Patient/p1`, a
  `Patient` whose id is `p1/x`: answered before, `400 next-question request carries no patient
  subject` now; beneficiary `Group/1/Patient/p1`, a `Patient` whose id is a space, then a
  `Patient` `p1`: answered before, `400 cannot identify the patient …` now; beneficiary
  `Group/1/Patient/p1`, order subject `Patient/ `: `403 … covers more than one patient` before,
  `400 cannot identify the patient …` now; beneficiary `Patient/ `, nothing else: answered before,
  `400 cannot identify the patient …` now; beneficiary `Group/1/Patient/p1`, a `Patient` `p1`, a
  `part` that is not a list: answered before, `400 … not a Patient reference` now; beneficiary
  `Patient/p1`, order subject `http://x/fhir/Patient/p1/Basic/2`: answered before, `400 … not a
  Patient reference` now; beneficiary `Patient/p1`, order subject `http://x/fhir/Patient/Abc/x`:
  `403 … covers more than one patient` before, `400 … not a Patient reference` now; no coverage,
  order subject `Group/1/Patient/p1`: `400 questionnaire-package request has no coverage` before,
  `400 … not a Patient reference` now; beneficiary `urn:Patient/p1`, a `Patient` `p1`: `400 … not
  a Patient reference` before, answered now.
  Added: `PASSubmissionAdjudicator` (`PriorAuthSubmission(PASSubmission) (PASDecision, error)`),
  `PASSubmission`, and `PASInquiry.UnreadablePatientReferences`. An `Adjudicator` without
  `PASSubmissionAdjudicator` is asked `PriorAuth` as before, and does not see the references.

- **2026-11-21 — From shn-sdk v1.17.0, a `Responder` refuses an answer to a requester whose registered encryption key is not usable as a Smart Gateway does (§6.1).**
  Changed: a `Responder` that cannot seal its answer to the requester's registered encryption
  key refuses to send it, `502 {"error":"the recipient's registered encryption key is not usable","rule":"authentication"}`,
  before it asks for the answer's token: attested delivered (`X-SHN-Delivered: yes`) once its
  `Adjudicator` has answered, and otherwise with no attestation. Before, it answered
  `500 seal failed`.

- **2026-11-20 — From shn-gateway v1.17.0, a Smart Gateway signs a summary of each involved list it sends, for a network whose Hub reads one (§5.1).**
  Added: to a network whose discovery descriptor lists both `involved` and `involved-summary`
  in `hubAccepts`, a Smart Gateway sends `involvedSummary` beside the `involved` list on each
  side of a leg that takes it, on a request it sends and on an answer it builds: the number of
  entries it listed and, by reason, the patients it left out, signed with its holder signing key
  and bound to that side's own token. On an answer it sends one only once its own binding of the
  member has run: a failed binding is stated under its reason, counted as exactly the number of
  members the request named whose binding could not be read (observed from the request, one for
  each binding attempted, naming no one, never an estimate of what the system of record holds; in the summary only, not in the
  exchange record's `InvolvedOmitted`), and a member held with no identifier counts as
  `unknown-member`; a leg refused before its
  binding ran, one whose member names no one, one refused before the binding's result entered
  the list, or a coverage-eligibility batch refused at one member's binding with members after
  it never bound, sends none (a batch refused at its last member's binding states that
  member's course beside the earlier members' bindings). An empty
  `omitted` is the gateway's own statement that its list is complete. Unchanged: nothing is refused for a summary; one the gateway cannot make, or
  one that would take the envelope over its size limit, is not sent. To a network that does not
  list `involved-summary`, a gateway sends no summary, and its envelope is unchanged, byte for
  byte.

- **2026-11-20 — From the network's deploy, the Hub reads a sending gateway's signed summary of its involved list, and records the list as complete only when the gateway stated it complete in a summary that verifies (§1a, §2.5.2, §5.1, §5.3, §6.1).**
  Added: the discovery descriptor's `hubAccepts` lists `involved-summary` beside `involved`,
  under the same network control. Changed: the Hub reads an envelope's `involvedSummary` on a
  request and on an answer, verified with the sending holder's registered signing key (on a
  request the key the Hub authenticated the request with; on an answer the answering holder's,
  looked up when the Hub reads the summary), for that side and that side's own token. A version 3 record's `involved` is
  `complete` only when the summary states the sending gateway left no patient out and every
  entry it lists arrived and verified: the gateway's own statement, recorded as that, never a
  judgement by the network of whether the list named every patient. Stated omissions are
  recorded `incomplete` with their reasons (one the Hub does not know as `unrecognized`), and
  entries listed but missing or not verified as `unverified`. A summary that is absent, cannot
  be read, is over 4 KiB, does not verify, or verifies but is malformed is not taken, and the
  list is recorded as before. Nothing about a summary is ever refused, it is not counted in the
  metadata's size bound, and the Hub removes it before it forwards a request or returns an
  answer. Before, the Hub dropped the field as one it did not know, and never recorded a list
  `complete`.

- **2026-11-20 — From shn-sdk v1.17.0, a gateway can sign its own summary of an involved list it sends (§5.1).**
  Added: `Metadata.InvolvedSummary`, `InvolvedSummary`, `SignInvolvedSummary`,
  `VerifyInvolvedSummary`, `InvolvedSummaryLeg`, `EncodeInvolvedSummary`,
  `DecodeInvolvedSummary`, `InvolvedSummaryOmitReasons`, the sides `InvolvedSideRequest` and
  `InvolvedSideAnswer`, and the discovery entry `HubAcceptsInvolvedSummary`
  (`involved-summary`). A summary is the sending gateway's own statement, signed with its holder
  signing key and bound to its side of the leg and to that side's own token. A gateway sends one
  only to a network whose discovery descriptor lists `involved-summary` in `hubAccepts` (§1a):
  from the network's deploy it is listed beside `involved`, under the same network control. An
  envelope without it is unchanged, byte for byte. Changed: `InvolvedComplete`'s documentation
  says what a `complete` list is: one its sender stated complete, which the network records as
  that sender's statement.

- **2026-11-20 — From shn-gateway v1.17.0, a leg or an answer whose recipient's registered encryption key is not usable is refused on `authentication`, before anything is sent (§5.2, §6.1, §6.1b).**
  Changed: a Smart Gateway refuses a request leg whose recipient's registered encryption key is
  not usable before it asks for a token or sends anything, at every conformance level, answering
  its caller `502 {"error":"the recipient's registered encryption key is not usable","rule":"authentication"}`
  (an OperationOutcome on a FHIR operation route); the exchange record names its refusal on
  `authentication`, and the record's reason names the cause. From shn-gateway v1.12.0 it was
  answered `502 seal failed`, recorded as `other`.
  Changed: a recipient's Smart Gateway refuses to send an answer to a requester whose registered
  encryption key is not usable, `502` with the same body, before it asks for the answer's token:
  attested delivered (`X-SHN-Delivered: yes`) once its system has answered, and otherwise with no
  attestation, which the Hub reads as `the recipient answered 502`. From shn-gateway v1.12.0 it
  answered `500 seal failed`.
  Unchanged: the registrar refuses such a key at registration and rotation (§2.3, §2.4).

- **2026-11-20 — From shn-sdk v1.17.0 and shn-gateway v1.17.0, a PAS request's `Claim.patient` is read by FHIR's reference forms (§7b.1, §7b.2, §7b.2a).**
  Changed: a payer's Smart Gateway and a `Responder` read the `Claim.patient` of a PAS
  submission, update and inquiry by its structure. It identifies a patient as `Patient/<id>`; an
  `http` or `https` URL under any base whose path ends in `Patient/<id>`, either with an optional
  `/_history/<version>`; a `#<id>` naming the one Patient the Claim contains; or a `urn:` naming
  the one Patient entry with that `fullUrl`. A `Claim.patient` that does not identify a patient
  is refused `400 cannot identify the patient: the request names its patient by a reference that
  names no one`, recorded as `authority`, at every conformance level, before the inquiry's
  `InquiryAdjudicator` is asked. On the inquiry, earlier releases refused some such references
  (`Patient/`, `Patient/Patient/`, and one with no `Patient/` in it, such as `Group/x`, a `urn:`
  or a `#<id>`) `400 PAS inquiry Bundle missing Claim.patient`. A payer's gateway at `strict` refuses it before it
  checks the request's consistency; earlier releases answered `403 inconsistent patient in PAS
  bundle` or `403 inconsistent patient in PAS inquiry` first when the request also named its
  patient elsewhere.
  Changed: an inquiry whose `Claim.patient` is the `urn:` `fullUrl` of the one Patient entry
  binds that Patient's member, its id or else its member identifier, and one whose
  `Claim.patient` is a `#<id>` naming the one Patient the Claim contains binds that Patient's
  member identifier. Earlier releases refused both `400 PAS inquiry Bundle missing
  Claim.patient`. A `Responder` never answers a request whose `Claim.patient` is a `#<id>`, since
  its answer cannot restate a contained patient. It refuses an inquiry `400 incomplete PAS request
  graph` before its `InquiryAdjudicator` is asked, unless an earlier check refuses it first. On a
  submission or update, shn-sdk v1.17.0's `Responder` reads a `Claim.patient` that is a `#<id>`
  or a `urn:` naming a Patient entry as its text, so a subject or beneficiary that names the
  member, or the Patient it names itself, reads as another patient, and the request is refused
  `403 inconsistent patient in PAS bundle` first. From shn-sdk v1.18.0 it reads
  them by their structure, as a payer's Smart Gateway does from shn-gateway v1.17.0 (the
  2026-11-26 entry).
  Changed: a payer's Smart Gateway at `structural` or `strict` refuses a `Claim.patient` that
  names one Patient by an id that is not a FHIR id as the request's own shape (`request.shape`):
  `400 PAS bundle Claim.patient names its Patient by an id that is not a FHIR id`, or on the
  inquiry `400 PAS inquiry Claim.patient names its Patient by an id that is not a FHIR id`. At
  `none` and `observe` it binds that id as written, as before.
  Changed: a payer's Smart Gateway's patient-consistency check reads the request's other patient
  references by the same forms. One that carries a `Patient` segment but names no Patient by
  them, such as `urn:Patient/<id>`, `#Patient/<id>`, or one with white space before it, names
  another patient than the request's: a gateway at `strict` refuses the request `403
  inconsistent patient in PAS bundle` or `403 inconsistent patient in PAS inquiry`; a gateway
  below `strict` carries it, and at `observe` and `structural` records the finding. Earlier
  releases read the `Patient/<id>` in such a reference's text as the request's patient. A
  `Responder` reads such a reference as it is described in the 2026-11-22 entry.

- **2026-11-20 — The preview network's Hub writes audit record version 3 (§2.5.2).**
  Changed: from the preview network's deploy, the Hub writes the records §2.5.2 describes as
  version 3; production's Hub still writes none, and every other record stays version 1 or 2,
  byte for byte. Verifying a version 3 record needs shn-sdk v1.16.0 or later.

- **2026-11-20 — From shn-sdk v1.16.0, and from the network's Audit Plane deploy that accepts it, an audit record may be version 3, which says whether a leg's involved list was complete (§2.5.2).**
  Added: `shnsdk.AuditRecord.Involved` (`Involved`, `InvolvedOmission`), `AuditRecordVersion3`,
  the completeness values `InvolvedComplete`, `InvolvedIncomplete` and `InvolvedUnknown`,
  `AuditRecordVersionSupported`, `ValidInvolved`, `AuditInvolvedOmitReasons`, and the Hub's own
  reasons `AuditInvolvedUnverified` and `AuditInvolvedUnrecognized`. `SignableContent` signs
  `involved` as a version 3 record's last member; a version 1 or 2 record signs exactly the bytes
  it signed before. The Audit Plane refuses a version 3 record that breaks §2.5.2's rules for
  it, `400` or `403`, as §2.5.2 lists. The Hub is a version 3 record's only writer, and does not
  write one yet. An SDK before v1.16.0 drops `involved` when it decodes a version 3 record, so the
  record does not verify; verifying version 3 records needs shn-sdk v1.16.0 or later.

- **2026-11-19 — From the network's deploy, the Hub refuses an answer that states no authority frame, or another than its leg's (§5.1).**
  Changed: an answer envelope's `authorityFrame` must be its leg's response frame; an answer
  stating none or another is refused `502` `response leg authorization failed`, marked
  `X-SHN-Delivered: yes`, and no `answered` record is written. Before, one stating none was
  delivered and recorded with no frame; one stating another was refused already, its token
  minted only in its leg's frame. Smart Gateway v1.15.0 and `shnsdk.Responder` v1.15.0
  seal every answer in the leg's response frame. On a requester-side binding record (§6.1c), the
  response and involved tokens are held to the leg's response frame too. Changed: the Hub
  checks an answer's `sender` before it verifies the answer's token. An answer from another
  holder than the one the leg was routed to is refused `502` `response leg sender mismatch`,
  whoever holds its token. Before, one whose token was not held by its own `sender` was
  refused `response leg authorization failed`.

- **2026-11-19 — Each network's discovery descriptor states its own `demo` and `syntheticDataOnly` (§1a).**
  The preview network's descriptor states both `true`. The production network's states both
  `false`, from the network deploy that carries this change. The fields' names and types
  are unchanged: both are booleans, present in every descriptor, so there is no wire
  protocol version change and no SDK change.

- **2026-11-19 — From shn-sdk v1.16.0, a verifier states the subject it expects (§4.4).**
  Added: `shnsdk.SubjectWant` (`SubjectIs`, `SubjectNamed`, `SubjectNone`, `SubjectFromAnswer`,
  `SubjectChecked`), `VerifyBoundWant`, `VerifyBoundNoPayloadWant`, `ErrSubjectUnstated` and
  `ErrSubjectMismatch`. An expectation that states nothing, or names an empty or blank patient,
  is refused. Changed: `shnsdk.Responder` refuses `403` `authz verification failed` a request
  whose token names no patient, or names no patient identifier; every leg it answers names its
  patient, and earlier releases did not check the token's subject. `Identity.RunEligibility` and the
  prior-authorization legs an `Identity` sends verify the answer token with `SubjectIs` the
  request's patient, as before. `VerifyBoundWant` and `VerifyBoundNoPayloadWant` require every
  other binding too: an empty or blank expected frame, operation, correlation, holder or payload
  hash is refused as `ErrBindingUnstated` (Added), before the token is read. Changed:
  `shnsdk.Responder` refuses `403` `authz verification failed` a request whose envelope states
  no `sender`; earlier releases skipped the holder binding for it. Deprecated: `VerifyBound`
  and `VerifyBoundNoPayload`, whose empty want skips that binding (for `VerifyBound`, every
  binding but the payload hash); they are unchanged.

- **2026-11-19 — From shn-gateway v1.16.0, a facility's gateway refuses a federated query whose records it cannot carry `502` (§4.3).**
  Changed: on `federated-query`, an answer the facility's gateway cannot carry is refused `502`,
  its reason naming the part that cannot be carried: the facility's records together in the
  records `Bundle` past the gateway's carrying limits (`502 federated query refused: the
  facility's records are past the gateway's own carrying limits; it cannot be answered until the
  facility's records change`); the fulfillment, which extends the request `Task` with those
  records, past them (`502 federated query refused: the fulfillment is past the gateway's own
  carrying limits; it cannot be answered until the request or the facility's records change`);
  and records of the requested type past one search's per-answer bound (10 pages, 200 entries or
  4 MiB) (`502 federated query refused: the facility's <type> records are past the gateway's
  per-answer bound (10 pages, 200 entries or 4 MiB); it cannot be answered until the facility's
  records change`). Each is recorded as the fidelity of the gateway's own build (refusal rule
  `fidelity`, stage `build`), at every conformance level, with no `Retry-After`, naming no
  record, and nothing of the answer is sent. Earlier releases answered the first two `500` and
  the third `422 records exceed the per-answer bound for <type>`, each under no named rule. A
  request `Task` past the carrying limits itself is still refused `422`.

- **2026-11-19 — From shn-gateway v1.16.0, a provider's gateway lists no payer's PAS base without `PROVIDER_PAS_SUBSCRIPTION` (§6.3).**
  Changed: `GET /pas/payers` lists the payers at whose bases a provider's system can create a
  Subscription. A gateway without the setting serves no Subscription at any base, so it answers
  `{"payers":[]}`, a true empty. A v1.15.0 gateway lists each payer whose gateway takes the
  subscribe leg whatever its own settings, so once payers' gateways take it (from v1.16.0), it
  lists bases that refuse a Subscription. With the setting, the list is unchanged. Each base
  still takes that payer's claims either way. Without the setting, a Subscription at the plain
  base is answered, with the same status and rule, that the gateway takes no Subscription to the
  PAS topic at any payer's base, rather than pointing at the empty listing.

- **2026-11-19 — From shn-sdk v1.16.0, the `Responder` reads a PAS inquiry's patient as a payer's Smart Gateway reads it, and `NewPriorAuthContinuation` refuses a member that names no one (§7b.2a).**
  Changed: a `Responder` refuses a PAS inquiry's `Claim.patient` with the answers a payer's Smart
  Gateway gives it, before its `InquiryAdjudicator` is asked: no reference, `400 PAS inquiry
  Claim missing patient`; a reference naming no Patient id (`Patient/`, `Patient/Patient/`, or
  one with no `Patient/`, such as `Group/x`), `400 PAS inquiry Bundle missing Claim.patient`; a
  Patient id that is only whitespace (`Patient/ `, in any spelling of the reference), `400 cannot
  identify the patient: the request names its patient by a reference that names no one`.
  shn-sdk v1.15.0 refused the first two `403 inquiry Claim patient is not a Patient reference`.
  It read the third as it read any other Patient id, with the same checks it made of any
  other inquiry before passing it to `Inquire`.
  Changed: `PASInquiry.MemberIdentifiers` leaves out an identifier of the inquiry's Patient whose
  value is blank (empty, only whitespace, or `Patient/` with no id): it names no member, so an
  `Adjudicator` looking a member up by these never searches for a blank value. The inquiry is
  still answered, and `PASInquiry.Bundle` carries it as sent. shn-sdk v1.15.0 listed it.
  Changed: `NewPriorAuthContinuation` refuses a member id that names no member (empty, only
  whitespace, or `Patient/` with no id, as `ResolvePCIStrict` reads one) with an error wrapping
  `ErrBlankMember`; shn-sdk v1.15.0 refused only an empty one, with an error that did not wrap
  it. An empty payer holder is still refused, now with `shnsdk: continuation: the payer holder
  is required`.

- **2026-11-19 — From shn-gateway v1.16.0, a subscriber's gateway carries its endpoint's acknowledgement of a notification that names no patient (§6.3).**
  Changed: on `cdex-task-signal` and `pas-subscription-signal`, the subscriber's endpoint's answer,
  at every status, also passes as the acknowledgement a FHIR server gives the transaction a
  notification is delivered as: a `transaction-response` or `batch-response` Bundle whose entries
  hold only their `response`, any `outcome` an OperationOutcome holding no resource. Earlier
  releases refused it `502` on `authority`, so a notifier was told a notification its subscriber
  took had failed, and one that sent it again delivered it twice. An answer holding a resource
  anywhere else, and any other Bundle, is still refused `502`.

- **2026-11-19 — From shn-sdk v1.16.0, a Bundle's request whose patient reference names no one is refused as a request sent alone is (§7).**
  Changed: `shnsdk.ParseEligibilitySubmission` refuses a request submitted in a Bundle or a batch
  whose `patient.reference` is empty, blank, or `Patient/` with a blank id (`Patient/Patient/`
  among them) with the same `*EligibilityRequestRefusal` as a request sent alone ("eligibility
  request names its patient by a reference that names no one, so the request names no patient
  to bind", wrapping `ErrBlankMember`), and `shnsdk.Responder` answers it `400` with that text,
  as a payer's Smart Gateway does from shn-gateway v1.16.0. shn-sdk v1.15.0 resolved such a
  reference among the Bundle's entries as it resolved any other: one that no entry answered was
  refused with an error that is no `*EligibilityRequestRefusal`, answered `400 parse member
  failed`, and one that an entry answered was read through that entry, as any reference was.
  Unchanged: a request in a Bundle that names its patient by no reference at all (no `patient`,
  or a `patient` with no `reference`) is still refused with an error that is no
  `*EligibilityRequestRefusal`, answered `400 parse member failed`; the error's text now says
  that the request names its patient by no reference.

- **2026-11-19 — From shn-sdk v1.15.0, a patient reference that names no member is refused, and no patient identifier is derived from a blank member (§7).**
  A member is blank when it is empty, only whitespace, or a bare `Patient/`, and a blank member
  is never read as an identifier: a system-of-record connector refuses it as a failed read, never
  as a member it does not hold. Changed:
  - `shnsdk.ParseEligibilityRequestMember`, `ParseEligibilityRequestMemberExact` and
    `ParseEligibilitySubmission` refuse a request whose member reads as blank, including one
    read through a contained Patient's member identifier or a Bundle entry's id, with an
    `*EligibilityRequestRefusal` whose text is the one a payer's Smart Gateway answers:
    "eligibility request names its patient by a reference that names no one, so the request
    names no patient to bind". Earlier releases read the member as `""`, or as the
    whitespace, with no error.
  - `shnsdk.Responder` answers such a request `400` with that text before its `Adjudicator` is
    asked, where earlier releases asked it about the blank member.
  - `shnsdk.ParseCDexTaskDataRequest` refuses a `Task.for` that names no patient.
  - `shnsdk.ResolvePCI` returns `""`, which is no identifier, for a blank member; earlier
    releases derived an identifier from it as from any other member id. `RunEligibility` and
    `RunPriorAuth` send nothing for a blank member and return `ErrBlankMember`.

  Added: `shnsdk.ResolvePCIStrict`, which refuses a blank member with `ErrBlankMember`, and
  `ErrBlankMember`, which each of these refusals wraps (`errors.Is`). A request submitted in a
  Bundle whose patient reference is itself empty or a bare `Patient/` keeps its answer, `400`
  "parse member failed". Every member that is not blank reads and derives as before.

- **2026-11-19 — From shn-gateway v1.16.0, a provider's gateway refuses a facility's report it cannot carry into the amendment `422`, never as a Bundle that holds no report (§7b.2).**
  Changed: on the amendment a provider's gateway builds from a facility's records (UC-05), a
  records Bundle that holds reports (entries whose exact `resourceType` is
  `DiagnosticReport`) none of which states an id exactly is refused `422 build update bundle failed: the
  facility's report on the federated-query leg cannot be the claim update's evidence: it
  states no id exactly ...`, the fidelity of the gateway's own build, at every conformance
  level. Earlier releases refused it `502 federated response parse failed: records Bundle
  holds no report`: the facility's records are a peer's message, and the report is held,
  not absent. Unchanged: a Bundle that holds no report keeps that answer.

- **2026-11-18 — From shn-gateway v1.16.0, a provider's gateway serves its own system's Subscription to the PAS topic at each payer's PAS base (`pas-subscription-subscribe`, the subscriber's half) (§6.1).**
  Added: where its participant sets `PROVIDER_PAS_SUBSCRIPTION`, a provider's gateway serves
  `POST`, `GET`, `PUT` and `DELETE` `[ingress]/pas/payer/{payer}/Subscription[/…]` with the
  HRex Task topic's subscriber's rules, roles reversed (E-18, E-20, E-23; a `PATCH` refused
  `405`), and carries each interaction to that payer on the leg. Its SMART configuration
  advertises each Subscription scope a client of the provider's own is registered for, and the
  gateway refuses to start with one SMART does not spell.

- **2026-11-18 — From shn-gateway v1.16.0, a provider's gateway refuses a record read from its own system of record that it cannot carry as read `502` (§7b.2).**
  Changed: on a PAS submission, update or resumed claim update the provider's gateway builds,
  a clinical record its system of record answers is refused `502` where earlier releases
  refused it `422`, with the same reason, refusal rule `fidelity` and stage `build`, at every
  conformance level and with no `Retry-After`. That holds for a record on the provider-data
  origination profile whose subject is not exactly the request's patient, that names no
  `subject.reference`, whose bytes are not UTF-8 or hold a lone surrogate escape, or that a
  signature covers where E-06 would re-point it (`502 signed content cannot be edited (E-06,
  <carrier>)`). It holds too for a record the order's requester leads to, or a dispatched
  supplier, that the splice cannot carry as read. What cannot be carried is what the gateway
  read from its own participant's system, so the answer is `502`. So are the checks of the
  built request's entries, on every PAS submission and amendment the gateway builds (`502 a
  record read from the system of record cannot be carried as read: it states its
  resourceType or id only in another spelling`, `... the build's own id for it cannot be set
  beside the id it spells another way`): every record they can refuse is one the gateway read
  from the provider's system. So is UC-04's supplemental report, on the amendment the gateway
  builds, that names no `subject.reference` or another subject, or that a signature covers
  where E-06 would re-point it, now recorded as the fidelity of the gateway's own build.
  So is UC-04's supplemental report the SDK's update build cannot carry as written (its id
  is not a FHIR id, or its `resourceType` names another type), which keeps the SDK's reason; the same
  refusal of a facility's report on UC-05, a peer's message, stays `422`. So is a
  supplemental report the system does not hold, or holds with no id (`502 no supplemental
  report`, `502 supplemental report missing id`), where earlier releases answered `500` as
  the gateway's own failure; one that cannot be read as a resource stays `502`, now recorded
  as the system of record's invalid answer.
  So is a dispatched supplier the system answers that reaches the build and cannot be
  carried as read, whether or not the Claim names it as its provider: refused before the
  request is built, naming it (`... the dispatched supplier <the order's performer
  reference> <why>`), where earlier releases refused one the Claim named as its provider
  `502 PAS evidence linkage failed` under no named rule, or `500`. The gateway's own FHIR
  connector still refuses one that names a member twice, or is not exactly one JSON
  object, at its read, as before (§7b.2).
  A requesting provider the system names that is an Organization with the payer
  Organization's id is refused `502` before the build, on every PAS submission and amendment
  the gateway builds (`... the requesting provider is an Organization with the payer
  Organization's id ...`), where earlier releases answered the SDK build's own error `500` as
  the gateway's failure.
  Unchanged: a record the request references that the system
  does not hold stays `422 a record the request references cannot be filled: <type>/<id> is
  not held by the system of record`, since the request named it.

- **2026-11-18 — From shn-gateway v1.16.0, the involved list reads a request's patients under member names and resource types spelled in any case (§5.1).**
  Changed: the readers with which a Smart Gateway lists the other patients a request carries
  read the member names and resource types within a FHIR resource in any case, as a lenient
  FHIR reader reads them. A Patient under `"Contained"`, with `"resourceType":"patient"`, or
  named by `{"Reference":"Patient/p2"}` is listed, where earlier releases carried it and never
  listed it, and a `"Subscriber"` or `"PolicyHolder"` slot is the Coverage's party slot. The
  binding reads the same names the same way, so a Coverage's beneficiary reference spelled in
  another case ties the member's own Patient: beside a party slot the member is now bound,
  where earlier releases refused it as a patient the gateway cannot identify. A decimal past a
  double's range, such as `1e400`, no longer drops a patient from the list or the binding. A
  request whose patients the gateway cannot read at all (on coverage eligibility and the PAS
  decision notification, an empty one too), and on coverage eligibility each request in it whose
  own patient the gateway cannot read, is sent with no list for those patients, as before, and
  each omission is now counted once, as `involvedOmitted` reason `request-unreadable`, beside
  every patient the other requests name; earlier releases counted nothing. Counting it refuses
  nothing.
  The list is for the audit record only, as before, and the bytes the gateway carries are
  unchanged.

- **2026-11-18 — From shn-gateway v1.16.0, the subscriber's gateway refuses a notification it cannot carry `4xx`, as the notifier's gateway does (§6.3).**
  Changed: a provider's CDex Task notification (`cdex-task-signal`) that the payer's gateway
  cannot read one way only at the places E-17 re-keys is refused `400`, on the fidelity of SHN's
  own edit as before, where earlier releases refused it `502`. A notification outside its
  topic's closed notification shape is refused `403` on authority by the subscriber's gateway:
  the payer's on `cdex-task-signal`, where earlier releases refused it `502`, and the provider's
  on `pas-subscription-signal`, new in the same release. Each is now the status the notifier's
  gateway answers for the same notification. What these two refuse is a message the gateway
  received, a peer's through the Hub, so the answer is a `4xx`. A `502` is for what the gateway
  read from its own participant's system, such as an endpoint answer that names a patient, and
  for a fault in the gateway's own edit, such as E-17 failing its own verification; both are
  unchanged. Nothing is delivered, as before.

- **2026-11-18 — From shn-sdk v1.15.0, CDex fulfillment reads signed content by a gateway's relay's own rule.**
  `shnsdk.BuildCDexQueryResult` and `shnsdk.BuildCDexFulfillment` refuse with
  `ErrCDexSignedContent` exactly when a gateway's relay reads the fulfillment as signed. That
  holds when a signature covers the fulfilled `Task`, which holds the records `Bundle` in its
  `contained`, or, where the fulfillment writes or rewrites the records `Bundle`'s id, when a
  signature covers the records as supplied. The refusal names the signature as the relay names
  it: `Bundle.signature`, `Provenance.signature`, `Signature in <resource type>` or
  `Signature`. The new package `signedcontent` holds that reading: its `Coverage` and
  `RootCarrier` give what a document's signatures cover, and `OwnSignatureMember` says which
  member of a `Bundle` or a `Provenance` is its own signature. Earlier releases also refused
  content the relay carries, and each such fulfillment is now built:
  - a `Signature` in a resource the `Task` contains, which covers that resource only;
  - an object with a `Signature`'s members where the relay reads none by them;
  - a `#` target or a version path that names nothing the fulfillment changes.

- **2026-11-18 — From shn-gateway v1.16.0, provider-data evidence past the gateway's own carrying limits is refused under a named rule (§7b.2).**
  A record the provider's system of record answers, which a PAS submission, update or
  resumed claim update carries as evidence, is refused `502 PAS evidence <type>/<id> read
  from the provider's system is past the gateway's own carrying limits: it <limit>; the
  request cannot be sent until that record changes` when it is past those limits, with no
  `Retry-After`. It is recorded as the fidelity of the gateway's own build (refusal rule
  `fidelity`, stage `build`), at every conformance level. Earlier releases refused it `502 PAS
  evidence linkage failed`, under no named rule. What cannot be carried is what the gateway
  read from its own participant's system, so the answer is `502`; content the caller sent, or
  a peer's message, past the same limits stays a `4xx`.

- **2026-11-18 — From shn-gateway v1.16.0, a facility's gateway declines a federated query's closed `Task` as the facility.**
  On the `federated-query` leg the facility's gateway builds the CDex fulfillment as the
  facility, so a request `Task` whose status does not allow it to be fulfilled (such as
  `cancelled` or `completed`, which FHIR R4's Task state machine closes) is the facility's own
  decision, not a refusal of the network's. The facility's gateway answers it as a FHIR server
  answers a change its business rules do not allow: `422`, an `OperationOutcome` whose one issue
  has `severity` `error` and `code` `business-rule`, and whose `diagnostics` name the `Task`'s
  status (such as `the Task's status (cancelled) does not allow it to be fulfilled`), with no
  `Retry-After`. It is the same at every conformance level, and the requester's gateway relays
  it exactly. It comes after the network's refusals of the request itself (consent, the
  patient's binding, a request that reads two ways, the request's shape); signed content bears
  only on an edit, and a decline makes none, so a signed `Task` that is closed is declined too.
  A requester's gateway that negotiated no message frame receives the gateway's existing refusal
  for such a requester instead, as for every participant's error answer. Earlier releases refused it `422 federated query refused: the request Task's
  status does not allow fulfillment`, written as the gateway's own refusal (issue `code`
  `not-supported`).
- **2026-11-18 — From shn-sdk v1.14.0, a CDex fulfillment past the limits of the SDK's JSON reader is refused with `ErrCDexLimit`.**
  `shnsdk.BuildCDexQueryResult` and `shnsdk.BuildCDexFulfillment` refuse with `ErrCDexLimit`
  (new) a fulfillment stopped by the limits of the SDK's JSON reader: where the request
  `Task`, the records `Bundle` (once its id is written, where the fulfillment writes one) or
  the fulfilled `Task` is longer than 16 MiB, nested more than 64 deep, or holds more than
  1,000,000 JSON tokens (each value and each member name is one). The fulfilled `Task` holds
  the request `Task` and the records `Bundle`, so it can pass a limit when neither does alone.
  Releases since CDex fulfillment came to keep the request `Task` and the records exactly
  (2026-09-16) refused each of these with an error no exported value matched, so a caller could
  not tell it from a fault in the build.
- **2026-11-17 — From shn-gateway v1.16.0, a payer's notification of a decision on a provider's Subscription to the PAS topic, carrying the decision, reaches the provider's own endpoint through both gateways (`pas-subscription-notify`), with E-22 (§2.3, §4.3, §6.1, §6.3, §7a.4).**
  Added: the leg taxonomy gains `pas-subscription-notify` (`pa.pas-subscription-notify`): the
  request `pas-notify` under `payer-coverage` from a `payer`, the response `pas-notify-response`
  under `provider-tpo` from a `provider`, the scope `pas-notification-bundle`, naming its patient,
  marked from shn-gateway v1.16.0. The payer's notification route sends a `full-resource`
  notification on it instead of refusing it: every ClaimResponse it carries, wherever it sits,
  must name an `applicationReceiverCode` attested for the provider, or it is refused `403` on
  authority, an absent code as a mismatched one; its patient is bound from the decision, and one
  the network cannot identify is refused `422` on authority. A provider's gateway takes it under
  `PROVIDER_PAS_SUBSCRIPTION` and makes E-22, E-10's `payer-url` re-key on the notified decision,
  even where a signature covers the `payer-url`, which then no longer verifies in the provider's
  copy; a notification it cannot read one way only is refused `400` on fidelity at both gateways.
- **2026-11-17 — From shn-gateway v1.16.0, a payer's no-content notification of a provider's Subscription to the PAS topic reaches the provider's own endpoint through both gateways (`pas-subscription-signal`), a leg that names no patient on either side (§2.3, §4.3, §6.1, §6.3).**
  Added: the leg taxonomy gains `pas-subscription-signal` (`pa.pas-subscription-signal`): the
  request `pas-signal` under `payer-coverage` from a `payer`, the response `pas-signal-response`
  under `provider-tpo` from a `provider`, the scope `pas-notification`, `subject` `none`, marked
  from shn-gateway v1.16.0. A payer's gateway that takes `pas-subscription-subscribe` serves the
  notification route `POST [ingress]/notify/pas/…` and sends each handshake, heartbeat and
  `id-only` event on the leg, refusing a notification with content `403`; a provider's gateway
  takes the leg when its participant sets `PROVIDER_PAS_SUBSCRIPTION`, and delivers each
  notification to the endpoint the provider's system wrote, as the payer's system sent it. The
  standard authority frames gain payer → provider, `payer-coverage` → `provider-tpo`.
- **2026-11-17 — From shn-gateway v1.16.0, a payer's gateway carries a provider's topic Subscription to the PAS topic (`pas-subscription-subscribe`), a leg that names no patient on either side (§2.3, §4.3, §6.1, §6.3).**
  Added: the leg taxonomy gains `pas-subscription-subscribe` (`pa.pas-subscription-subscribe`):
  the request `pas-subscribe` under `provider-tpo` from a `provider`, the response
  `pas-subscribe-response` under `payer-coverage` from a `payer`, the scope `pas-subscription`,
  `subject` `none`, marked from shn-gateway v1.16.0. A payer's gateway takes it when its
  participant sets `PAYER_DAVINCI_SUBSCRIPTION_SCOPE`, from that setting alone, and carries it
  to the payer's own Subscription endpoint with the subscribe leg's rules, E-19 and E-21 among
  them. A Subscription's `org-identifier` must name only identifiers the network attests for the
  provider, with or without their system, or it is refused `403` on authority; a value is never
  rewritten. The forward names the provider in no header of the network's. A payer's system
  that does not serve `Subscription` answers for itself, its own answer carried as sent.
- **2026-11-17 — From shn-sdk v1.14.0, CDex fulfillment reads a `Signature` by its place, and a signed `Provenance`'s targets under their members' names in any case.**
  `shnsdk.BuildCDexQueryResult` and `shnsdk.BuildCDexFulfillment` read an object at a place
  FHIR R4 types `Signature` as a `Signature` whatever its members: an extension's or a modifier
  extension's `valueSignature` at any depth, and a `Task` input's or output's `valueSignature`,
  each member's name read in any case. They read the members that say what a `Provenance`'s own
  signature covers by their names in any case too: its `resourceType` and `target`, each
  target's `reference`, and the `id` of the request `Task` or the records `Bundle` it names.
  These are refused with `ErrCDexSignedContent`, where earlier releases could extend the
  `Task`: a `Signature` lacking a member it requires (`type`, `when` or `who`) at such a place
  in the request `Task`, or, when the records `Bundle` would need its id written, in that
  `Bundle` outside any resource it holds; and a signed `Provenance` that names the request
  `Task` or the records `Bundle` only through a member named in another case. An object with a
  `Signature`'s members is still read as one wherever it is, but for the records `Bundle`
  itself: it is not read as a `Signature` covering itself, as earlier releases read it where
  the fulfillment writes its id, refusing it; a gateway's relay does not read it as one either.
  Four more readings refuse where
  earlier releases extended the `Task`: a `Signature` that names a `resourceType` of its own is
  read with the resource holding it, so one directly in the records `Bundle` covers it; a
  signed `Provenance`'s `#` target in the records is read as naming the records `Bundle`, and,
  where it names the records `Bundle` as the relay reads `#` (up from the Provenance's
  container to the nearest resource, and on while that resource is contained), as naming the
  request `Task` too, which the fulfillment makes the `Bundle`'s container; and a reference
  names the resource of its last two segments once a version is cut from its end, so
  `/_history/` earlier in it no longer hides its type and id.

- **2026-11-17 — From shn-gateway v1.16.0, a gateway sends a call that a Hub or Authorization Framework instance refused `503 registry not yet loaded` again, at most twice, each time on a new connection (§4.1, §6.1b).**
  From shn-gateway v1.16.0, a leg's `POST {hub}/route` or its `POST {authz}/authorize` that an
  instance refused with status `503`, `X-SHN-Delivered: no` and an `error` of exactly
  `registry not yet loaded` is sent again at most twice, 250 ms and then 500 ms after the
  refusal, each time on a new connection and with a fresh holder assertion: the Hub's leg within
  its own deadline and with the same sealed envelope, the authorize call within the call the
  gateway is answering. `X-SHN-Delivered: no` is what
  makes that safe: the refusing instance read, decided, recorded and forwarded nothing. A new
  connection matters because an instance that is starting can be reached inside the network
  beside a ready one, and a kept-alive connection that reached it would reach it again. No
  other answer is sent again for this: not a `503` without that header or with another
  `error`, nor a `502`, `504`, `429` or a failed connection. Refused every time, the leg is
  answered and recorded as before: the Hub's `503` as `routing`, with its `Retry-After`, and
  the Framework's as the authorization service not reached.

- **2026-11-17 — From the network's deploy, a Hub or Authorization Framework instance's `503 registry not yet loaded` closes its connection (§4.1, §6.1, §6.1c).**
  The refusal, and an unready instance's `GET /ready` `503`, now carry `Connection: close`, so
  the connection is closed after the answer. An instance that still cannot read the
  registrar's feed when its health check gives up (about 90 seconds after it starts) can be
  reached inside the network until it is replaced, about 2 minutes, and a kept-alive
  connection that reaches it would keep reaching it; closing the connection lets the next
  request open a new one, which may reach a ready instance. Nothing else about the refusal changes: its status, body,
  `Retry-After` and `X-SHN-Delivered: no` are as before, and nothing was delivered. A ready
  instance's answers keep their connections.

- **2026-11-17 — From the network's deploy, the Authorization Framework closes a decision whose record may have been written with an `audit-error` record (§4.1).**
  A decision is refused `502 decision audit failed`, rule `audit`, with no token, when its
  record cannot be written, as before. When that record may have been written all the same
  (its append was answered with neither a `2xx` nor a `4xx` other than `408` and `429`, or not
  at all), the Framework then writes, in the background and within a bound, a decision record
  with the outcome `audit-error`: the same holder, operation, frame, patient, involvement and
  `correlationId`, no scope, and its own `recordId`. The bound: a first attempt, then, for a
  close whose outcome it leaves unknown, retries for up to 60 seconds, with at most 16
  decisions' closes retried at once; a close the Audit Plane refuses, one past that time or
  that cap, or one still pending when the Framework stops is left unwritten, logged and
  counted. The `audit-error` record says that a decision was refused and no token issued for it; it does not name
  the decision record it closes, so read it on its own. The decision outcomes are a closed set:
  `allowed`, `denied`, `policy-error`, `consent-error` and `audit-error`. This is a rule on the
  audit primitive, the same at every conformance level.

- **2026-11-17 — From shn-sdk v1.13.0, §2.3's `legs` row and §6.1 list `cdex-task-signal` among the marked legs.**
  Documented, with no change in behaviour: their lists of the legs the network marks with the
  release that brings them omitted `cdex-task-signal`, marked since shn-gateway v1.13.0 like
  `cdex-task-subscribe`. The Hub refuses it, as every marked leg, to a recipient whose `legs`
  list lacks it and to one that declares no list. Its recipient is the payer: a payer's Smart
  Gateway declares it from shn-gateway v1.13.0, with no setting; a provider does not.

- **2026-11-17 — From the network's deploy, the Hub closes a leg whose audit record may have been written, under every patient it may name, and a leg is read by the set of its records (§5.1, §6.1a).**
  An append to the Audit Plane is known not written only when the Plane refuses it (a `4xx`
  other than `408` and `429`); one that got no answer, timed out or met a `5xx` or `429` may have
  been. A request leg refused before its forward (`503 audit append failed`, `X-SHN-Delivered:
  no`, unchanged) is now closed `failed` when its `routed` record may have been written, so it
  reads `routed` and `failed`, or `failed` alone. A leg closed after its `answered` record may
  have been written is closed under the answer's own patient too, on a leg that takes its patient
  from the answer. A leg whose `answered` record is written and whose answer the Hub cannot
  return (`500 encode response envelope failed`, `X-SHN-Delivered: yes`, unchanged) is now
  closed `failed`; when that close cannot be written, the Hub answers `502 audit append failed`,
  marked `yes`. A leg's records reach the chain in the order the Audit Plane took them, so a
  `failed` record can come before the record it closes: a leg with a `failed` record failed,
  whichever the chain holds first. This is a rule on the audit primitive, the same at every
  conformance level.

- **2026-11-17 — From shn-sdk v1.13.0, CDex fulfillment reads a signature's member names in any case.**
  `shnsdk.BuildCDexQueryResult` and `shnsdk.BuildCDexFulfillment` read a `Provenance`'s and
  the records `Bundle`'s own `signature` member under its name in any case (`Signature`,
  `SIGNATURE`), and a `Signature` element by its shape (`type`, `when` or `_when`, and `who`)
  with each name in any case. These are refused with `ErrCDexSignedContent`, where earlier
  releases could read them as unsigned and extend the `Task`: a `Provenance` signed under such
  a name that targets the request `Task`, in the `Task` or among the records; a `Signature` so
  named in the request `Task`; and, when the records `Bundle` would need its id written, its own
  signature under such a name, a `Signature` so named in it outside any resource it holds, or a
  `Provenance` among the records signed under such a name that targets it.

- **2026-11-16 — `cdex-task-subscribe`: an empty page of another payer's search, a known metadata-only limit, documented (§6.3).**
  Documented, from shn-gateway v1.13.0, with no change in behaviour: a page that holds no
  Subscription is delivered without the ownership test, with its `total` and its links as the
  provider's system wrote them, so a payer holding another payer's page id learns that search's
  `total` and, where the provider's system writes the search's `url` into a page's links, the
  other payer's notification address (its identity, key id and sealed endpoint value, never its
  endpoint or headers, which stay sealed) and that search's other parameters, an `_id` among them.
  The address cannot be used to subscribe, search or notify as that payer. Accepted as closest to
  a direct connection.

- **2026-11-16 — From shn-sdk v1.13.0, the leg table names a PAS topic Subscription's three legs, ahead of their taxonomy rows.**
  Added: the leg table names `pas-subscription-subscribe`, `pas-subscription-notify` and
  `pas-subscription-signal` (each with the `pa.` prefix), each marked with the shn-gateway
  release planned to carry its taxonomy row (`TransactionTypeSince`), and each with the answer
  envelope `fhir`. The subscribe leg carries a provider's Subscription interaction to a payer,
  the notify leg a notification that carries content, and the signal leg one that carries none.
  Until a leg's taxonomy row, the network routes it nowhere, and no gateway frames or serves it;
  §4.3 lists each leg once its row lands.

- **2026-11-16 — `cdex-task-subscribe`: a known metadata-only limit and update-as-create, documented (§6.3).**
  Documented, from shn-gateway v1.13.0, with no change in behaviour: a payer can tell an id that
  holds another payer's Subscription (the network's `404`) from one that holds none (the provider
  system's own `404` or `410`, carried as sent), and so count such Subscriptions, see them appear
  and disappear, and count their versions, but learns nothing of their content; a provider for
  which that matters assigns Subscription ids that are not sequential. An update of an id that
  holds no Subscription gets every check a create gets and is forwarded as a create is (E-19), at
  the payer's id, as intended. Clarified, with no change in behaviour: E-20's row states that,
  from shn-gateway v1.14.0, a search answer's link `url` is restored when each address in it leads
  to the payer's endpoint, either from the search the payer's gateway framed or from a
  Subscription restored in the same answer, a link naming addresses of both kinds included.

- **2026-11-15 — From shn-gateway v1.14.0, a payer's gateway restores a Subscription search's links from the search its system made, so an empty answer's self link repeats the search (§6.3).**
  Changed: E-20 (`subscription-endpoint-restore`) restores a search answer's link `url`, which the provider's server echoes as the notification addresses E-21 wrote, from the search the payer's gateway framed: each address must end in a notification address for this payer and the topic whose key id and sealed value are one the gateway sealed the search's endpoint to, and the value becomes the endpoint the payer's system searched by. Before, it was restored only from a Subscription the same answer carried, so an empty searchset's self link, and during a key rotation's overlap a link naming both keys' addresses, kept the provider gateway's address, and a payer's system following it was refused on routing: `422` for an empty searchset's self link, `400` for a link naming both keys' addresses. The gateway's core holds the restore to that search. A link `url` that names a notification address, or cannot be read, and is not restored (a link outside the stated base included) is carried as written, and recorded `E-20:link-url-not-restored`.

- **2026-11-15 — From the network's deploy, the Hub decides a request token's authority over its leg before it records a payload-hash mismatch (§5.1).**
  A request token that verifies but is for another frame, operation, `correlationId` or
  holder than its envelope's, or carries an `involvement`, is refused `403` `authz token
  verification failed`, marked `X-SHN-Delivered: no`, with nothing recorded, even when its
  payload hash does not match the envelope; before, it was answered `502` `payload hash
  mismatch` and recorded `denied` under its patient. A token that does not verify was, and
  is, refused `403` with nothing recorded. A token that authorizes the leg in every respect but the payload is still answered
  `502` `payload hash mismatch` and recorded `denied`, as before. This is a rule on per-leg
  authority, the same at every conformance level.

- **2026-11-13 — From shn-gateway v1.13.0, a provider's CDex Task notifications reach the payer's own endpoint through both gateways (`cdex-task-signal`), with E-17 (§4.3, §6.3).**
  Added: the leg taxonomy gains `cdex-task-signal` (`pa.cdex-task-signal`): the request
  `cdex-task-signal` under `provider-disclosure` from a `provider`, the response
  `cdex-task-signal-response` under `payer-payment` from a `payer`, the scope
  `task-notification`, no consent conjunct, `subject: none`. A payer's gateway from v1.13.0
  takes it with no setting. A provider's gateway that takes `cdex-task-subscribe` mounts
  `POST [ingress]/notify/cdex-task/<payer>/<kid>/<sealed>`, where its system posts each
  handshake, heartbeat and `id-only` event notification with the two header values E-19 wrote:
  its credential is verified (`401` on authentication), the body held to the route's structural
  minimum (`400` on routing), and a notification that carries content, or a
  `notification-event` part named `additional-context` (the topic declares none), or one outside the
  closed notification shape (a signed one among them), refused (`403` on authority), as is one holding, at one of E-17's places, an `http` or `https` address no URL
  reader reads one way only, or an address into the provider's own server outside its base (`422`
  on routing), or one the payer's gateway could not read one way only at those places
  (`400` on the fidelity of SHN's own edit). The notification is sent with `subscriptionEndpoint`, `subscriptionChannel` and
  `statedBase` framed. The payer's gateway opens the sealed values for the provider the Hub
  authenticated (`403` on authority otherwise), holds the endpoint to the delivery rule (`422`),
  refuses a message that carries content or an `additional-context` part (`403`), or is outside
  the closed notification shape (`502` on authority), and one holding, at one of E-17's places, an
  address no URL reader reads one way only or one into the provider's own server outside its base
  (`422` on routing) or
  that it cannot read one way only there (`502` on the fidelity of its own edit), and delivers it to the payer's own endpoint
  with the payer's own header values. Registered edit E-17
  (`cdex-task-notification-address-rekey`) writes the notification's addresses into the
  provider's server at the payer's base for that provider, and joins the signed-content exempt
  set; a signed notification is refused, so it is never made on signed content on this leg. The endpoint's answer is carried back, at every
  status, once it holds no resource but an OperationOutcome's own (`502` on authority
  otherwise). A retry is delivered again, never refused as a replay. `statedBase` is also a
  request-frame header on a signal leg; a frame naming it on another leg's request is refused
  `400`.

- **2026-11-13 — From shn-gateway v1.13.0, a payer's gateway serves its own system's topic Subscription to a provider's CDex Tasks' changes, at that provider's base on the gateway (§6.3).**
  Added: at `[ingress]/cdex/provider/{provider}`, `POST Subscription` (create),
  `GET Subscription/<id>` and its vread, `PUT Subscription/<id>` (update),
  `DELETE Subscription/<id>`, `GET Subscription/<id>/$status`, `GET Subscription?url=…` (search)
  and the search's pages carry the payer system's interaction on `cdex-task-subscribe`, admitted on a bearer granted a
  `system/Subscription` scope that permits the interaction. Registered edits E-18
  (`subscription-header-seal`: the channel is sealed, `channel.endpoint` and `channel.header`
  travelling only sealed), E-20 (`subscription-endpoint-restore`: the answer's Subscriptions read
  back as the payer wrote them, its addresses at the payer's base) and E-23
  (`subscription-location-rekey`: a create's or update's `Location` at the payer's base). E-18
  and E-20 are made even on signed content, and join the signed-content exempt set. A search
  names exactly one endpoint. At the plain base a create is refused `422` and a read or search
  `404`, on routing. Each provider's base declares `Subscription` only when that provider takes
  the leg.

- **2026-11-13 — From shn-gateway v1.13.0, a provider's gateway serves a payer's topic Subscription to the changes of its CDex Tasks (`cdex-task-subscribe`), the first leg that names no patient on either side (§4.3, §6.3).**
  Added: the leg taxonomy gains `cdex-task-subscribe` (`pa.cdex-task-subscribe`): the request
  `cdex-task-subscribe` under `payer-payment` from a `payer`, the response
  `cdex-task-subscribe-response` under `provider-disclosure` from a `provider`, the scope
  `task-subscription`, no consent conjunct, `subject: none`. It is routed only to a provider
  whose registry entry lists it, and a provider's gateway lists it when its participant sets
  `PROVIDER_CDEX_SUBSCRIPTION_SCOPE`. That gateway serves the leg's create, read, vread,
  update, delete, search, the search's pages and the instance `$status` at the provider's own
  Subscription endpoint, with registered edits E-19 (`subscription-endpoint-rekey`, made even
  on signed content) and E-21 (`subscription-url-search-rekey`, which writes the search's
  `url` from the sealed endpoint alone), the ownership test on what it reads back, and the
  refusals §6.3 lists, each a network rule at every conformance level: among them, a
  Subscription that holds a resource is refused `403` on authority, each `2xx` answer is held
  to the shape of the interaction it answers, and an answer that is not a `2xx` and is FHIR
  JSON or XML passes only as an OperationOutcome holding no resource (`502` on authority), each
  body judged by its structure, never its media type. The forward discloses E-19, the provider's
  gateway's own edit, after the payer's gateway's E-18, read from the frame's sealed values. The network
  carries no `Prefer` header, so the provider's system answers by its own default. A create's
  or an update's `2xx` is framed with `subscriptionLocation` when the provider's `Location`
  lies under its base. The payer's half and the notifications are served from the same
  release (the entries above). A request frame naming a topic
  Subscription's header or `If-Match` on any other leg is refused `400`, on message integrity.

- **2026-11-13 — From shn-sdk v1.12.0, the message frame's allowlist adds `subscriptionRequest`, `subscriptionLocation` and `If-Match`, the SDK reads a subscribe leg's interaction and a Subscription's location, `WithSubscription` declares `Subscription` in a CapabilityStatement, and the leg table names a CDex Task subscription's two legs (§6.3).**
  Added: `subscriptionRequest`, a request-frame header naming the interaction a subscribe leg
  carries, from a closed set: create, read, vread, update, delete, instance `$status`, search
  and a page of a search, each as the method and the path below the subscriber's
  per-counterpart base with its query. A query is decoded as a HAPI FHIR server decodes it. A
  search's is limited to `status`, `_id`, `_count` and `_elements` and never carries `url`; a
  read's or a vread's to `_elements` and `_summary`; a page's link may end with `_elements`.
  `ParseSubscriptionRequest` reads the value, and `ParseSubscriptionSearch` reads a
  subscriber's own search, which carries exactly one `url` naming one absolute `http` or `https`
  endpoint, into that endpoint and the value for the same search. `subscriptionLocation`, an
  answer-frame header, carries the path of the `Location` a subscribe leg's create or update
  answered, `Subscription/<id>` with an optional `/_history/<vid>`, only when that `Location`
  lies under the notifier's own base; `ParseSubscriptionLocation` reads it. `If-Match`, a
  request-frame header, carries the `If-Match` of a subscribe leg's update or delete as sent.
  A decoder from before them drops all three without error. `WithSubscription` adds one `Subscription` entry to the server statement of
  `BuildProviderIngressCapabilityStatement` or `BuildPayerCDexIngressCapabilityStatement`,
  keeping the rest byte for byte: `create`, `read`, `vread`, `update`, `delete` and
  `search-type`, exactly the search parameters given, the Subscriptions Backport IG's instance
  `$status` when asked, and one `subscriptiontopic-canonical` extension per topic named. The
  leg table names `cdex-task-subscribe` and `cdex-task-signal` (each with the `pa.` prefix), marked
  from shn-gateway v1.13.0, each with the answer envelope `fhir`; until a leg's taxonomy row,
  the network routes it nowhere. No leg carries the new headers yet.

- **2026-11-13 — From shn-sdk v1.12.0, `shn rotate` keeps the signing key it replaces in `<out>/predecessor`, for a Smart Gateway's `IDENTITY_PREDECESSOR_DIR` during the rotation's overlap (§2.4).**
  Added: once the registrar accepts the new keys, the replaced `sign.key` and the
  `manifest.json` naming the holder (never `enc.key`) are kept in the key directory's
  `predecessor` subdirectory, readable and writable by the owner alone, replacing what an
  earlier rotation kept there, and the output names the directory, says to set
  `IDENTITY_PREDECESSOR_DIR` to it for the overlap window (read from shn-gateway v1.13.0), and to
  remove it after. A staging directory an interrupted run left is removed at the next run's
  start. A rotation the registrar refuses keeps nothing; one that cannot copy the key aside (a
  key directory it cannot write) now refuses before anything is sent; one the registrar
  accepted whose replaced key cannot be kept still writes the new keys and exits 3, a code of
  its own.

- **2026-11-13 — From shn-sdk v1.12.0, the message frame's allowlist adds a topic Subscription's headers, `subscriptionEndpoint`, `subscriptionChannel` and `statedBase` (§6.3).**
  Added: three headers, each carried exactly and framed only on a subscription's subscribe
  or signal leg: the subscriber's sealed `channel.endpoint` and sealed
  `channel.header` values on a request frame, and the notifier's base, `statedBase`, on a
  subscribe leg's 2xx answer and, as a request-frame header, on a signal leg's request. No leg
  carries them yet. A decoder from before them drops them without error.

- **2026-11-13 — From the network's deploy, the leg taxonomy can mark a leg that names no patient on either side, and on every leg a token whose patient does not fit the leg is refused before anything is recorded (§4.1, §5.1, §6.1, §6.1c).**
  The leg taxonomy can mark a leg whose request and response both name no patient and
  disclose none (`subject: none`), such as a notification's signal: a handshake, a heartbeat
  or an `id-only` event; no leg is marked yet, and the first marked legs are planned to ship
  with shn-gateway v1.13.0. On such a leg the Authorization Framework mints the request's
  and the response's tokens with no patient, and refuses a token that names one, or a
  request with an `involvement`, `400` `invalid subject`. The Hub refuses a request token
  that names a patient `403` `authz token's patient does not fit the leg`, before anything
  is recorded or forwarded, and an answer whose token names one `502` with the same reason,
  marked `X-SHN-Delivered: yes`, at every conformance level. It refuses an `involved` list
  on the request, drops one on the answer, and records the exchange under no patient. On
  every leg, a token whose patient does not fit the leg is refused `403` `authz token's
  patient does not fit the leg` on per-leg authority, before anything is recorded or
  forwarded, even when its payload hash does not match the envelope, where the Hub had
  written a `denied` record under the token's patient and answered `502`. A token whose
  patient fits the leg over a payload its hash does not match is still answered `502`
  `payload hash mismatch` and recorded `denied` under that patient, as before. The Audit
  Plane refuses a version 2 record of a leg that names no patient when the record names a
  patient or an involvement. `POST /requester-binding` refuses a record whose request token
  is for any leg but one whose patient is bound from its answer `403`, as before; the reason
  now reads `requester-side binding refused: request token is not for a leg whose patient is
  bound from its answer`.

- **2026-11-13 — From shn-gateway v1.13.0, a payer's gateway at `structural` or `strict` checks the PAS request it receives at its own level before its system sees it (§8.1).**
  A carried `$submit`, update or `$inquire` is checked against what it declares or, declaring
  none, its line's request Bundle profile, valid when any candidate line accepts it; a
  refusal is `422 ingress validation failed` with the issues, or `500` when the check cannot
  run at `strict`. The request is never changed, and `none` and `observe` do not check it.

- **2026-11-13 — From the network's deploy, the registrar's refusals answer `application/problem+json`, with the `error` member unchanged (§2.3, §2.3a).**
  Changed: every refusal a registrar route answers is `Content-Type:
  application/problem+json` (RFC 9457), `{"error": …, "type": …, "title": …, "status": …}`.
  `error` is the first member and the message each route answered before, unchanged.
  `type` is `tag:smarthealthnetwork.org,2026:registrar/refusal/<key>`, whose last segment is
  the refusal's key from a closed set; `title` is a fixed summary of the key and `status`
  repeats the HTTP status. A route that answers as though it did not exist, a path no route
  matches, a method the route does not take, and a `*` target still answer net/http's
  plain-text `404`, `405` or `400`. The Accounts service relays a registrar refusal with the
  registrar's Content-Type and bytes, where it stamped `application/json`. A client that reads
  `error` from the JSON body reads it as before; a client that checks a refusal's Content-Type
  for `application/json` must accept `application/problem+json`, and one that decodes a
  refusal into a map of strings must accept the numeric `status`.

- **2026-11-13 — From shn-gateway v1.12.0, a requester's gateway sends a binding record again once when the Hub states it never took it (§6.1c).**
  A `503` on `POST /requester-binding` carrying `X-SHN-Delivered: no` (the Hub's
  `503 registry not yet loaded`) is sent again once, the same request byte for byte, after
  its `Retry-After` bounded to 1 to 3 seconds, when the wait and another send fit inside the
  record's 10-second bound. Every other `503` stays final, the replay and audit store `503`s
  and any `503` without the header among them, and so does a second refusal. The gateway's
  record says `resent` when it began a second send of the record.

- **2026-11-12 — From shn-gateway v1.12.0, a gateway records the Hub's `503 registry not yet loaded` as `routing` and passes the Hub's `Retry-After` to its caller with its `503` (an OperationOutcome with code `transient` on a FHIR operation route) (§6.1).**
  A gateway records a leg the Hub refuses `503 {"error":"registry not yet loaded"}`,
  `X-SHN-Delivered: no`, as refused by the Hub on rule `routing`, where it recorded `other`,
  and its answer to its caller, `503 {"error":"hub refused the exchange: registry not yet
  loaded"}`, carries the Hub's `Retry-After` (a whole number of seconds from 1 to 60, or `3`),
  where it carried none. An Authorization Framework's `503 registry not yet loaded` is read,
  as before, as the Framework not answering.

- **2026-11-12 — From shn-gateway v1.12.0, a provider-data request's clinical record that is not the request's patient's, names no subject, or is not held is refused `422` as the build's fidelity (§7b.2).**
  A provider's gateway on the provider-data origination profile that completes a PAS
  submission or update, or a resume's claim update, with a clinical record whose
  `subject.reference` is not exactly the request's patient refuses it `422 a record read
  from the system of record cannot be carried as read: <type>/<id>'s subject is not exactly
  the request's patient`, and one naming no `subject.reference` `422 a record read from
  the system of record cannot be carried as read: <type>/<id> names no subject.reference`,
  each recorded as refusal rule `fidelity` at stage `build`, whatever legs the request or
  resume sent before it, where each was refused `502 PAS evidence linkage failed`. A record
  whose bytes are not UTF-8 or hold a lone surrogate escape is refused the same way on every
  path, naming it, where it was refused `502 PAS evidence linkage failed` when the system
  holds the member under its own id. A record the system definitely does not hold (its read
  answers `404` or `410`) is refused `422 a record the request references cannot be filled:
  <type>/<id> is not held by the system of record`, recorded the same way, where it was
  refused `502 PAS evidence linkage failed`; a read the system fails to answer stays a
  failed read of the system (`503`). A record of the referenced type with another `id` is
  refused `502 PAS evidence linkage failed: <type>/<id> as the system answered it is not
  that resource`, recorded with outcome `upstream-error`, whatever legs went before.

- **2026-11-12 — From the network's deploy, a Hub or Authorization Framework instance answers `503 registry not yet loaded` until it has read the registrar's feed once (§4.1, §6.1, §6.1b, §6.1c).**
  An instance that starts while the registrar cannot answer has read only the network's
  founding holders. It used to answer every holder registered since as unknown
  (`401 unknown sender`, or the Hub's `502 unknown recipient`). It now refuses every request
  `503 {"error":"registry not yet loaded"}` with `Retry-After: 3` and
  `X-SHN-Delivered: no`; nothing is audited or forwarded. The Hub's refusal
  is on routing and the Framework's on authentication. Each still serves its public key
  (`GET /transport-key`, `GET /pubkey`). Once an instance has read the feed it keeps the
  membership it read, as before, when a later read fails. Its readiness endpoint, `GET /ready`,
  answers `503` until then and `200` after. An instance is unready only until that first
  read, normally its first few seconds, unless the registrar cannot answer. The Smart Gateway
  reads the Hub's `503` as nothing delivered, and the Framework's as the Framework not
  answering.

- **2026-11-12 — From the network's deploy, the Hub and the registrar answer `503`, not `502`, when their own store is unavailable (§2.3, §2.4, §5.1, §6.1, §6.1a, §6.1b, §6.1c).**
  The refusal is the same, fails closed, and keeps its body, reason or refusal key; only
  the status changes. The registrar answers a store error (`"store error"`, refusal key
  `store-error`) `503` on every route that had answered it `502`; its audit and
  verification failures still answer `502`. The Hub answers `audit append failed` `503`
  when it cannot write its own audit record and nothing was delivered (`X-SHN-Delivered:
  no`): every record it writes before forwarding, and a forward that failed without
  reaching the recipient. When the recipient may have acted (`X-SHN-Delivered: yes` or
  `unknown`) it still answers `502`. `POST /requester-binding` answers `503` when the Hub
  cannot write the binding record. Here `503` does not invite a retry of that record:
  the Hub's claim on the answer stays spent, so the requester's gateway records the
  binding as refused, with the `503`, and does not send it again. It concerns only the
  binding record; the leg and the answer the requester's system received are unaffected.
  An error answer on `POST /route` never releases the envelope: a leg answered `503`
  marked `no` may be sent again with a freshly sealed envelope.

- **2026-11-11 — From shn-gateway v1.12.0, a payer's gateway carries the payer identifiers a request names to its payer's own system as sent: the payer identity mapping is removed (§7a.4).**
  The payer identity mapping (registered edit E-03, `payor-edge-restamp`, set with
  `PAYER_DAVINCI_PAYOR_OWN` and `PAYER_DAVINCI_PAYOR_BACKEND`) and its refusals are removed.
  A CDS Hooks, DTR or PAS request reaches the payer's own system with each Coverage's payor,
  and a PAS Claim's insurer, exactly as the requester sent them. E-03 is retired and never
  reused, and `editsNotMade` has no `E-03:no-coverage` value. A gateway that sets either
  setting to a non-empty value refuses to start; an empty value is unset.

- **2026-11-11 — From shn-gateway v1.12.0, a created CDex Task's `Location` names it at the payer's gateway (§2.4, §6.3).**
  A payer's gateway answers its system's attachment-request Task create with a `Location`
  naming the Task at its own base for the provider the Task went to, at that base and at
  the plain `POST /Task` alike, and discloses it with `X-SHN-Edited:
  cdex-task-location-rekey` (registered edit E-16); the body and its `ETag` are the
  provider's. A provider's gateway frames the tail of its system's `Location` as
  `taskLocation` when it lies under its own Task endpoint, and declares `"cdexloc"`.
  Without a tail, the `2xx` is carried with no `Location`, as before. The payer's system
  reads the Task at that `Location` through its gateway, as `cdex-task-status` (§4.3), when
  the provider's gateway declares that leg (§2.3 `legs`).

- **2026-11-11 — From shn-gateway v1.12.0, a requester's gateway records a binding record it could not send as `not-sent`, with why (§6.1c).**
  Beside accepted, refused and unknown, a requester's gateway records `not-sent` when
  nothing reached the Hub (`authorization-failed`, `hub-unreachable` or
  `record-unbuildable`), and `other` for a report that ended abnormally. Only a refusal the
  Authorization Framework states for the involved token is recorded refused, by the
  Framework; a bare `5xx` or a `429` is `not-sent`.

- **2026-11-11 — From the network's deploy, the network routes a payer's read of its CDex Task to a provider whose gateway declares it (§2.3, §4.3, §6.1c).**
  The leg taxonomy gains the row of `cdex-task-status` (`pa.cdex-task-status`): the request
  `cdex-task-read` in the `payer-payment` frame, from a `payer`, naming no patient (§4.1); the
  response `cdex-task-read-response` in the `provider-disclosure` frame, from a `provider`;
  the scope `task-status-only`; no consent. The Hub routes it only to a provider whose
  registry entry lists it (§2.3 `legs`), and refuses it `routing` to any other, as it does
  every leg its recipient does not declare. The Authorization Framework mints the leg's
  tokens, and the Hub serves `POST /requester-binding` (§6.1c). A provider's gateway
  declares the leg from shn-gateway v1.12.0 when its
  participant sets `PROVIDER_CDEX_READ_SCOPE`, and a payer's gateway sends it from that
  release; no earlier gateway release names the leg, so none sends it.

- **2026-11-11 — From the network's deploy, the registrar holds a holder's declared CDS service listing, names it by its digest and serves it (§2.3, §2.4).**
  The registrar holds the listing a holder's system declares (`cdsServices`), a founding
  holder's included as its own system's listing, compacted and never decoded and written
  again. The holder's row on `GET /holders` names it by its digest (`cdsServicesDigest`)
  and never carries it, and so do the declaration's answer and the holder's own read of its
  registration; the new public route `GET /holders/{id}/cds-services` serves it, with the
  digest as its `ETag` and `304` for an `If-None-Match` that names it. A declaration
  without `cdsServices` leaves the holder no listing, and a rotation keeps it. The
  registrar refuses `400`, on message integrity, a listing that breaks the rules of §2.4,
  one that cannot be read unambiguously (not valid UTF-8, or one object naming a member
  twice), and a body naming `cdsServices` more than once in any letter case; a
  registration or rotation that carries `cdsServices` is refused `400`. A declaration
  body may now be 128 KiB (from 64 KiB), and one over it is refused `413`, on message
  integrity. From shn-gateway v1.11.0 a payer's Smart Gateway reads its payer's own
  listing's member names case-sensitively (§7a.4).

- **2026-11-10 — From shn-sdk v1.11.0, a holder's system can declare its CDS service listing, and a CDS Hooks request frame can name the recipient's service.**
  `CapabilityDeclaration.CDSServices` carries the CDS Hooks service listing the holder's own
  system serves, as that system wrote it (insignificant whitespace aside). The SDK reads a
  listing's digest from a holder's row (`Holder.CDSServicesDigest`, `DigestCDSServices`) and
  from the declaration's answer (`CapabilityDeclaration.CDSServicesDigest`, which must name
  the listing declared), and `FetchCDSServices` fetches a listing from
  `GET {registrar}/holders/{id}/cds-services` and returns it only once verified against its
  digest (`ErrCDSServicesIntegrity`, `ErrNoCDSServices`) (§2.3, §2.4). `DeclareCapabilities` refuses, before
  anything is sent, a listing that is not a JSON array of objects each naming a non-empty
  string `id` and `hook`, that names an id twice, in which one object names a member twice
  at any depth, that is not valid UTF-8, or that is over 64 KiB compacted. A request
  frame may name the recipient's own CDS service in the new allowlisted header `cdsService`
  (`FrameHeaderCDSService`), sent only to a holder that declares the request-frame token
  `"v1cds"` (`RequestFrameV1CDS`, `SupportsRequestFrameV1CDS`), which `SupportedRequestFrames()`
  does not list (§6.3). An older decoder drops the header; nothing else changes.

- **2026-11-10 — From shn-gateway v1.10.0, a relayed success answer reaches the participant's system with the media type its system stated (§6.3, §7a.4, §7b.2a).**
  A requesting gateway writes the media type a success frame states to its own
  participant's system on the DTR, PAS, CDex, coverage eligibility and federated query
  routes, whatever it is, as a direct client would see it, as it already did for a CDS
  Hooks answer. Earlier releases wrote a DTR or PAS answer `application/fhir+json`, and
  the others `application/fhir+json` unless it stated a JSON type. A frame that states
  none, or a type no header can carry, is written `application/fhir+json`. A CDS Hooks
  answer stated `application/fhir+json` is written as stated from a payer whose gateway
  advertises the `v1opsub` request frame, and as `application/json` from any other,
  whose gateway may predate v0.57.0. §7a.4 now also states what a provider's gateway has
  written for a CDS Hooks answer and a questionnaire package since shn-gateway v0.57.0.

- **2026-11-10 — From the network's deploy, a requester's binding of the patient an answer disclosed is minted and recorded (§4.1, §6.1c).**
  On a leg whose request names no patient, the Authorization Framework mints a
  `requester-held` or `requester-derived` token for the answer's response operation,
  only against the answer's own token, sent as `responseToken`, and records the
  decision at version 2. The Hub serves `POST /requester-binding` once it routes such a
  leg (§6.1c), claims each answer once for each requester, and records the read under
  the requester's binding, or as `requester-unbound` when it has none, answering `502`
  (`503` from the network's deploy of 2026-11-12, above) when it cannot write the record;
  that record is not sent again for that answer. From shn-gateway v1.12.0, a requester's gateway sends the answer's token
  and files its binding.

- **2026-11-10 — From shn-gateway v1.10.0, the network's deploy, a leg's token names a patient exactly when its request does (§4.1, §6.1).**
  The leg taxonomy can mark a leg whose request names no patient (`subject:
  from-answer`), such as a FHIR read whose patient only its answer discloses; no
  leg is marked yet. On such a leg the Authorization Framework mints the request's
  token with no patient and the response's with the patient the answer discloses,
  or none. The Hub now checks the request token's patient on every leg: one that
  names none on a leg whose request names its patient, or one that names a patient
  on a leg whose request names none, is refused `403` `authz token's patient does
  not fit the leg`, at every conformance level. The Framework mints no such token,
  so no exchange it authorized is refused.

- **2026-11-10 — From shn-gateway v1.10.0, a recipient's gateway refuses a forward its system redirects to another origin (§6.1).**
  A forward carries a body, and goes only to the recipient's registered endpoint: when the
  recipient's system answers one with a redirect to another origin, whatever its code, the
  recipient's gateway does not send it there. It refuses the forward on `routing`, stating that
  its system received the request and answered (`X-SHN-Delivered: yes`), so the requester
  checks the request's outcome before resending it; the reason names the redirect's origin, for
  the recipient's operator to point its registered endpoint at the final address. A redirect
  within the recipient's origin is followed.

- **2026-11-10 — From shn-gateway v1.10.0, a gateway follows no redirect from the Hub or the Authorization Framework (§4.1, §6.1b).**
  A requester's gateway sends a leg to `POST {hub}/route` and asks `POST {authz}/authorize`
  for its authority at the addresses the network names, and neither answers with a
  redirect. When one does, with any `3xx`, the gateway does not follow it: a Hub redirect is
  answered `502 hub routing failed`, as when the Hub cannot be reached, and an Authorization
  Framework redirect `503`, as when the Framework cannot be reached, its access line's
  `authorizeError` reading `redirect-refused`. Neither names the redirect's `Location`: a Hub
  redirect's log line names `redirect-refused` and its status, and an Authorization Framework
  redirect's access line names only `redirect-refused` (its `authorizeError`).

- **2026-11-09 — From shn-sdk v1.11.0, `CoveragePayerCandidates` reads a reference several Bundle entries answer as a Smart Gateway does.**
  When several entries of a Bundle answer one payor reference, every one an Organization, the
  payor names every identifier they name, in document order, each once, and
  `ChooseRegisteredPayer` decides among them as it does across payors: identifiers the registry
  does not resolve are passed over, and two registered payers are ambiguous. When not every one
  is an Organization, the reference names no payer and is not passed to `resolveRef`, so the
  payor is unknown unless it carries an identifier of its own. Earlier releases read the first
  entry that answered, where a provider's Smart Gateway (from shn-gateway v1.9.0) reads them all.
  `ParseCoveragePayer` still reads the first entry.

- **2026-11-09 — From shn-sdk v1.11.0, `Seal` refuses a recipient key of small order, and a loaded bundle's public encryption key is the one its private key derives (§2.2, §5.2).**
  - `Seal` refuses a recipient `encPub` of small order, or a nil one, with `ErrLowOrderKey`,
    before sealing anything.
  - `LoadBundle`'s `Identity.EncPub` is the public key `enc.key` derives. The manifest's
    `encPub` stays in `Bundle.Manifest`, as read. A caller that publishes
    `Identity.EncPub` (a registration or rotation) publishes the key its private key opens
    with.
  - `Bundle.EncKeyCheck()` reports how `manifest.json`'s `encPub` compares with the key
    `enc.key` derives: a verdict (`ok`, `manifest-missing`, `manifest-malformed`,
    `manifest-low-order`, `manifest-differs-from-private-key`) with the public
    fingerprints (`KeyFingerprint`, the `encPubFp` shape the registrar shows) of both keys,
    never a key byte. A missing or malformed `enc.key` is a load error.

- **2026-11-09 — From shn-gateway v1.9.0, the network's deploy, the registrar refuses a low-order `encPub` at registration and rotation (§2.3, §2.4).**
  From shn-gateway v1.9.0, the network's deploy, `POST /register` and `PUT /register/{id}`
  (and so the Accounts service's `/pop`, which relays the registrar's answer) refuse an
  X25519 public key of small order (the all-zero key, or another point of small order, in
  any encoding) `400` with `"encPub is a low-order X25519 key (all zero, or a point of small order): anything sealed to it can be opened by anyone, so it cannot authenticate this holder; generate a new encryption key pair"`. A rotation refused
  so leaves the record held unchanged. A holder already registered is never refused when the
  registrar reads it; no holder on the preview network's feed held such a key when this was added.

- **2026-11-09 — From shn-gateway v1.9.0, a recipient's gateway refuses a forward its system redirects from `https` to `http` (§6.1), and a provider's gateway checks the CDex data request it builds (§8.1).**
  A system that answers a forward with a redirect from `https` to `http` is not followed there:
  a `307` or `308` would send the request's body in cleartext. The recipient's gateway refuses the
  forward on `integrity`, stating that its system received the request and answered
  (`X-SHN-Delivered: yes`), so the requester checks the request's outcome before resending it.
  A provider's gateway checks the CDex data-request Task
  it builds for a facility against the `cdex-task-data-request` profile its builder pins, at its
  own level, before it is sent: a defect refuses it at the levels that refuse one, and is
  recorded at `observe`. Earlier releases sent it unchecked.

- **2026-11-09 — The protocol states what shn-gateway v1.8.0 changed in profile checks, request-frame declarations, Provenance targets and a round's line (§6.3, §7b.2, §8.1, §8.6).**
  No behaviour changes with this entry; these passages described releases before v1.8.0
  without saying so. From shn-gateway v1.8.0: a profile a payload declares that the
  gateway's validator does not hold, where no line consulted holds it, is a check that could
  not run (`unavailable`), refused at `strict` (at every level for a payload module 2
  translated) with the gateway's own `500`, while a profile the gateway asks for by name,
  such as on a questionnaire response its own engine filled, stays a structural defect; the records a provider's gateway builds
  into a PAS request keep their declared profiles and are checked against them; a payer's
  gateway declares its request frames, `"v1opsub"` among them, at each start; a payer's
  gateway reads an amendment's Provenance target by `ProvenanceTargetNames`; and a payer's
  gateway delivers a `$next-question` round framed at another line than its address names at
  the address's line, recorded and not refused for the difference.

- **2026-11-08 — From shn-gateway v1.10.0 and shn-sdk v1.11.0, a gateway's own refusal on a FHIR leg is an `OperationOutcome` (§4.3, §6.3).**
  When the recipient's gateway refuses a leg itself, with no answer from its participant's system
  to carry, the body its requester relays is now in the leg's answer envelope, which §4.3 names for
  each leg: on eligibility, DTR, PAS, CDex and the federated query, an `OperationOutcome`
  (`application/fhir+json`) whose first issue's `diagnostics` is the refusal's message; on the CDS
  Hooks legs and `patient-dtr`, `{"error": …}` (`application/json`) as before. The status, the
  message, the refusal's rule and what each gateway records are unchanged, and a participant's own
  answer is carried as it was sent on every leg. `shnsdk.Responder` writes its own refusals the same
  way, byte for byte, and `TransactionTypeAnswerEnvelope` names each leg's envelope. While a
  counterpart runs an earlier release, a FHIR client can receive either body: read an
  `OperationOutcome` first, then `error`.

- **2026-11-08 — From shn-sdk v1.11.0, the SDK names a payer's read of its CDex Task, the frame headers (§6.3), involvement values (§2.5.2) and requester-side binding record (§6.1c) it uses, and the CapabilityStatement of a payer's CDex ingress.**
  The leg table names `cdex-task-status` (`pa.cdex-task-status`), the payer's read and
  vread of the attachment-request Task it created at a provider, marked from
  shn-gateway v1.12.0; until that row, the network routes it nowhere; `TransactionTypeAnswerEnvelope` names its answer
  envelope `fhir`. The frame allowlist adds `readPath` and `taskLocation`,
  which `ParseCDexTaskReadPath` and `ParseCDexTaskLocation` read, and
  `RequestFrameCDexLoc` (`"cdexloc"`) declares a provider's framing of `taskLocation`.
  `BuildPayerCDexIngressCapabilityStatement` builds the statement of one base of a
  payer gateway's CDex ingress: Task `create`, of the CDex Task Attachment Request
  profile, at every base, and `read` and `vread` only at the base of a provider that
  serves them. It names no `implementationGuide`, since the SDK pins no CDex package
  version to name one by. `InvolvementRequesterHeld` (`requester-held`) and
  `InvolvementRequesterDerived` (`requester-derived`) are version 2 involvement values
  with no version 1 form: a requester's own binding of the patient an answer discloses,
  on a leg whose request names no patient. The Authorization Framework refuses both
  until it mints them (§4.1).
  `RequesterBinding`, `DecodeRequesterBinding` and `HubRequesterBindingPath` name the
  record a requester's gateway sends the Hub with its binding (§6.1c).

- **2026-11-08 — From shn-gateway v1.9.0, a payer's gateway with the payer identity mapping on carries a PAS inquiry that has no Coverage.**
  A `Claim/$inquire` that reaches a payer's gateway carrying no `Coverage` anywhere is
  forwarded to the payer's own system as it arrived, at every level, as it already is without
  the mapping; earlier releases refused it `400 payer backend identity mapping: inbound
  Coverage carries no resolvable payor identifier …`. The record's `editsNotMade` names
  `E-03:no-coverage` for it, and for a CDS Hooks or DTR `$questionnaire-package` request with
  no Coverage, which was already forwarded as it arrived. A provider's gateway routes an inquiry by its own Coverage, so one
  with no Coverage is still refused before any leg, at every level, as routing.

- **2026-11-08 — From shn-sdk v1.10.0, `ParseClaimResponse` keeps an `A6` approval's review action and a payer's own reason codes (§7b.3).**
  On an approval, `PriorAuthResult.ReviewAction` is the payer's `A1` action, else its `A6`
  ("modified") action; earlier releases stated none for an `A6` approval. The new
  `PriorAuthResult.OtherReasons` holds every item adjudication reason coding that is not a
  CARC or RARC code, in the payer's order and each with its own system, on an approval as on
  a denial; earlier releases dropped them. `DenialReasons` keeps its meaning, CARC and RARC
  codes only, and the outcome rules do not change.

- **2026-11-08 — From shn-gateway v1.9.0, a request goes to the payer the network registers for any identifier of any of its Coverage's payors, wherever it is listed.**
  The provider's gateway routes a PAS, CRD, DTR or eligibility request, and an exchange it
  originates from its own records, by the identifiers the payer directory registers
  (`ChooseRegisteredPayer`, from shn-sdk v1.10.0), read from every payor of the Coverage
  (`Coverage.payor` carries no ordering meaning): an Organization that lists an NPI or an EIN
  before its payer identifier, or a registered payor after another, goes to that payer.
  Earlier releases read only the first identifier of `payor[0]` and refused such a request
  `422 no registered payer for identifier <the NPI>`. These are refused `422`, before any leg:
  - from shn-gateway v1.9.0, none of the identifiers is registered: `no registered payer for identifier
    <identifiers>: name the payer by an identifier the network registers for that payer, on
    the Organization that Coverage.payor references (see the Participant Wire Protocol §1a,
    Participant directory)`, or on the eligibility insurer path `… on the insurer Organization
    the request names (…)`;
  - from shn-gateway v1.9.0, the identifiers name two different registered payers, including an Organization that
    earlier releases routed by its first identifier: as ambiguous;
  - from shn-gateway v1.9.0, a payor after `payor[0]` that names no payer the gateway can read (its reference resolves
    to nothing, to an Organization with no identifier, or to another kind of resource, or it states
    a type other than Organization, Patient or RelatedPerson), unless it carries an inline
    identifier: `no payer identifier on member coverage: payor[<i>]
    "<reference>" cannot be read as a payer Organization with an identifier, so the coverage's payer is unknown`;
    `payor[0]`'s own refusals are unchanged, and it is refused even when a later payor names a
    payer;
  - from shn-gateway v1.9.0, more payor Organizations named by reference alone than the gateway
    reads through the request's `fhirServer` for one request (five): `no coverage to route by:
    fhirServer's coverages name more payor Organizations by reference alone than this gateway
    reads for one request (5)` (for a coverage the EHR sent, `no payer identifier on member
    coverage: the request's coverages name more payor Organizations by reference alone than this
    gateway reads for one request (5)`). Earlier releases read one, and refused a second.

  Also from shn-gateway v1.9.0:
  - from shn-gateway v1.9.0, a Patient or RelatedPerson payor (self-pay, by type) names no payer and is passed over; its
    identifiers, an inline one included, are never routed on or named in a refusal;
  - from shn-gateway v1.9.0, a payor that carries an identifier of its own already names its payer: its reference counts
    when what the request carries resolves it, and is never read from the provider's system of
    record or the EHR's `fhirServer` to route. When no payer is then found, a failed read of
    another payor's Organization from the provider's system of record is that system's failure
    (`502` or `503`), and one through the EHR's `fhirServer` is that read's refusal;
  - from shn-gateway v1.9.0, a payor reference several entries of the request answer, every one an Organization, names
    every identifier they name, and the directory decides as it does across payors: identifiers
    no participant registers are passed over, so duplicates that differ only in those route,
    and two registered payers are ambiguous. Several entries that are not all Organizations are
    refused (`Coverage.payor matches more than one resource of the request, and not every one is
    an Organization`). Earlier releases routed several entries only when they named the same
    payer identifier;
  - from shn-gateway v1.9.0, a request the provider's gateway builds from its own records names the payer it routes to:
    the Claim's insurer, and the inquiry's, is the Organization of the payor routing chose, and
    a questionnaire request carries the Organization of every payor of its Coverages as the
    provider's system supplied it;
  - from shn-gateway v1.9.0, a payer's gateway that maps its identity (the payer identity mapping, §7a.4) maps the
    identifier of every payor that names one of its own, the inline identifier or, failing
    that, the referenced Organization's, wherever it sits, and leaves the others as sent.

- **2026-11-08 — From shn-sdk v1.10.0, `CoveragePayerCandidates` and `ChooseRegisteredPayer` route a coverage by the payer identifier a registry knows, never by its position.**
  `CoveragePayerCandidates` returns, for each Coverage, every identifier its payors name: for
  each payor (every one, not only the first), its inline identifier and each identifier of its
  Organization, in document order. `ChooseRegisteredPayer` routes to the one holder that the
  registered identifiers name. It refuses a coverage none of whose identifiers is registered
  (`NoRegisteredPayerError`, naming them, when every Coverage names the same ones), and
  identifiers or Coverages that name more than one payer (`ErrAmbiguousCoveragePayer`). A
  payor that names no payer Organization with an identifier (its reference resolves to
  nothing, to an Organization with no identifier, or to another kind of resource, or its stated
  type is neither Organization nor self-pay) makes the payer unknown (`UnresolvedPayorError`, naming `payor[i]`), unless the payor carries an inline
  identifier; a Patient or RelatedPerson payor (self-pay, by its `Reference.type` when it states
  one, else the type its reference names) names no payer and adds nothing. `OrganizationIdentifiers` returns an Organization's
  identifiers for the same choice. `ParseCoveragePayer`, `ParsePayerIdentifier` and
  `ParseOrganizationIdentifier` keep their answer, the first identifier by position, and are
  documented as not a routing decision: an Organization that lists an NPI before its payer
  identifier yields the NPI.

- **2026-11-07 — From shn-gateway v1.9.0, a request leg no authority could be obtained for tells its caller why (§4.1).**
  The leg is still not sent and its record is unchanged. The caller's answer names the
  Framework's status and the failure's class, never the Framework's `error` text or a header
  of its answer, in place of the opaque `502 authorization failed` (the table in §4.1). A
  Framework `429` is the gateway's own `503`, `the authorization service is limiting this
  gateway, so this leg was not sent`, with the Framework's `Retry-After` only when it sent
  exactly one well-formed value, and the leg's `LegOutcome` is `unreachable`; before, it was
  `502 authorization failed` and `failed`. A responder's own failure to authorize an answer
  before its system has answered is unchanged: the Hub relays only its status.

- **2026-11-06 — From shn-sdk v1.9.0 and shn-gateway v1.8.0, a PAS request carries a participant's report, its Provenance and the submitted Claim as written (§7a, §7b.2).**
  The SDK's Carried builders (`BuildConformantClaimBundleCarried`,
  `BuildConformantClaimUpdateBundleCarried` and their `AtLine` forms) carry your
  supplemental report, the Provenance that attributes it and the submitted Claim byte for
  byte, under their own ids, and keep the `meta.profile` of the order, the Coverage, the
  persons it names and the payer's Organization; they write no reference in absolute form.
  The Provenance's `target` is carried as written, never rewritten or judged by the build.
  A record the build cannot carry as written is refused (`ErrPASRecordNotCarried`; a
  submitted Claim, `ErrPASPriorClaimNotCarried`). `BuildProvenanceRecord` builds a
  Provenance with an id. From shn-gateway v1.8.0 a provider's gateway builds every PAS
  request with the Carried builders, splices the records it adds into the request's bytes,
  and writes no reference in absolute form; a payer's gateway and the SDK's `Responder`
  read a Provenance target by one rule (`ProvenanceTargetNames`: exactly `<type>/<id>` or
  exactly the entry's own `fullUrl`, version specific only at the resource's own
  `meta.versionId`). The Deprecated `Exact` builders, which `ResumePriorAuth` still uses,
  keep their bytes. A payer whose own system cannot resolve relative references sees its
  own system's refusal, carried as sent. Not yet carried as written: the order takes a
  bundle-local id and is re-encoded; the Coverage, the persons it names, the payer's
  Organization and the Claim's requesting provider are re-encoded; and on an amendment
  with no report (UC-06, UC-07) the amended `QuestionnaireResponse` and its Provenance
  take bundle-local ids. A record the gateway splices in that cannot be
  carried as read is refused `422`, and so is a request one of whose records
  spells its `resourceType` or `id` another way where the build cannot then address it or
  give it an id of its own (§7b.2).
- **2026-11-06 — A provider client can publish its NPIs against its own state read (§2.3a).**
  `GET /clients/{id}/provider-ids` answers the published set's `generation`, and
  `PUT /clients/{id}/provider-ids` takes it as `If-Match`: a publish decided from a read
  the set has moved past since, a rolled-back removal's withholding included, is
  refused `412` with nothing published. A malformed `If-Match` is refused `400`. A
  publish without one behaves as before. The hosting service publishes a hosted
  provider's NPIs this way.
- **2026-11-06 — A client's withheld NPIs name the removal they follow (§2.3a, §2.4).**
  `GET /clients/{id}/provider-ids` answers `withheld.removal`: `revoked`,
  `revoked-compromised`, `deregistered`, or `unknown` when the registrar's mark does not
  say. The hosting service no longer republishes a hosted provider's record after a
  rolled-back compromised-key revoke, or one the mark does not name, as the Accounts
  service does not.
- **2026-11-06 — The provider ingress statement lists `$next-question` (§8.4).**
  From shn-sdk v1.9.0 and shn-gateway v1.8.0, `BuildProviderIngressCapabilityStatement`
  lists SDC's `Questionnaire.$next-question` beside `$questionnaire-package`, documented
  as called at the adaptive address the package's answer names and, sent to the plain
  endpoint, routed by that address in the round's contained Questionnaire where the
  gateway re-keyed it, and refused when it carries no such address, or more than one
  distinct one. From shn-sdk
  v1.9.0, `CapabilityDeclaration.RequestFrames`' documentation says that a declaration
  without request frames leaves the holder no declared set, so the set its registration
  carried is its own again (§2.4). Nothing else you send changes.
- **2026-11-06 — The Accounts service republishes a provider's withheld NPIs (§2.4).**
  The registrar's withheld mark keeps the NPIs the rolled-back removal took out, on the
  operator's view only (`providerIdsWithheld.providerIds`), and which removal the
  rollback undid (`providerIdsWithheld.removal`). The Accounts service publishes them
  again on its own, each checked against the organization's grant as it stands then
  and left out when another holder is bound to it, so a revoked NPI is never bound
  again. A rolled-back compromised-key revoke's NPIs stay withheld. A self-hosted
  provider no longer republishes by hand, apart from a mark from before the set was
  kept.
- **2026-11-06 — A founding holder's own system declares its request frames (§2.4).**
  `PUT /register/{id}/capabilities` for a founding holder, signed with the manifest's
  key for it, sets its declared request frames, which `GET /holders` serves, and nothing
  else: its legs and attachment limit are answered with the manifest's values, and a
  declaration that states another field of its record is refused `409`. Before, every
  founding holder's declaration was refused `409`. A declaration without
  `requestFrames` gives the manifest's set back.
- **2026-11-06 — From shn-gateway v1.8.0, registered edit E-14 re-points only the `subject.reference` of the facility's report a UC-05 amendment carries (§7b.2).**
  A provider's gateway that builds the UC-05 amendment replaces only the facility
  report's `subject.reference` with the Claim's patient reference, keeping the rest
  of its subject, and names `E-14` in the access line's `relayEdits` and
  `requestEdits`. Before, it replaced the whole `subject` and named no edit. A
  subject naming the member by identifier alone is now carried as written, and a
  report a signature covers is refused `422 signed content cannot be edited (E-14,
  <carrier>)` when the edit would change it.
- **2026-11-05 — A provider client reads its own provider-identifier state (§2.3a).**
  `GET /clients/{id}/provider-ids` on the Accounts service answers the NPIs the
  organization holds a grant for, the ones the registrar publishes for the client, and
  whether they are withheld after a rolled-back removal. It is refused as the `PUT` is,
  and `502` when the registrar can't be read. `GET /admin/holders/{id}` now always says
  whether a dynamic holder's set is withheld: the mark, or `null`.

- **2026-11-05 — A rolled-back removal withholds a provider's identifiers (§2.4, §2.5).**
  A revoke or deregistration whose lifecycle record cannot be appended restores the
  holder without its provider identifiers, withheld until its next publish:
  `GET /admin/holders/{id}` serves `providerIdsWithheld`, and the withholding is audited
  as `provider-ids-withheld`. The next successful provider-ids update clears it. A
  self-hosted provider republishes through `PUT /clients/{id}/provider-ids`.

- **2026-11-05 — A provider-ids update without `If-Match` is refused `428` (§2.4).**
  `PUT /register/{id}/provider-ids` takes the set's generation as `If-Match` on every
  update: one without it is refused `428`, with nothing changed. Read the generation from
  `GET /admin/holders/{id}` (`providerIdsGeneration`) first.

- **2026-11-05 — A provider's identifiers carry a generation, and an update takes it as its precondition (§2.4).**
  `GET /admin/holders/{id}` serves `providerIdsGeneration` for a dynamic holder, and
  `PUT /register/{id}/provider-ids` takes it as `If-Match`: an update made against a
  generation the set has moved past is refused `412`, with nothing changed. A malformed
  `If-Match` is refused `400`. An update without one is still applied for now; a later
  change refuses it `428`. The new `POST /register/{id}/provider-ids/fence` moves the
  generation and nothing else, and an update that changes nothing is audited as
  `provider-ids-fenced`. A re-sent identifier on the same evidence adds no attestation.

- **2026-11-05 — Only a Trust operator marks a test participant or makes a test attestation (§2.4).**
  `PUT /register/{id}/test-participant` and a `test-attestation` entry on
  `PUT /register/{id}/provider-ids` are refused `403` under any other admin credential,
  the Accounts service's included. Nothing else you send changes.

- **2026-11-05 — A test participant's documentation-example NPI can be test-attested (§2.4).**
  An operator may mark a dynamic holder a test participant
  (`PUT /register/{id}/test-participant`), on a registrar that admits test attestations.
  Production's never does. A marked holder may then be attested for a published
  documentation-example NPI (today only `1234567893`) on the evidence method
  `test-attestation`, recorded as that. Any other NPI, an unmarked holder, or a registrar
  without test attestations is refused `400`. Nothing else you send changes.

- **2026-11-05 — A provider's organization NPIs are vouched by an operator and published through the Accounts service (§2.3a).**
  A provider applicant may list its organization NPIs on its access request as
  `providerIds`, checked for form only: a claim that routes nothing. Once the
  organization is approved, an operator vouches each NPI on the record of an NPPES
  check, and the provider client publishes a set of its vouched NPIs with
  `PUT /clients/{id}/provider-ids`, which forwards each with its check to
  `PUT /register/{id}/provider-ids`. An NPI not vouched for the organization is refused
  `403`. Withdrawing a vouch withdraws the published NPI. Nothing else you send changes.

- **2026-11-05 — From shn-sdk v1.8.0, a capabilities declaration can carry the holder's request frames (§2.4).**
  `CapabilityDeclaration.RequestFrames` is the full set of request-frame versions the
  holder's running system accepts. Absent says nothing about them; `[]` declares none.
  `Identity.DeclareCapabilities` refuses a set the registry would not hold before sending
  it. A registrar that predates the field ignores it.

- **2026-11-05 — From shn-sdk v1.8.0, a framed DTR operation's address headers (§6.3).**
  A message frame's allowlist adds `operationSubpath` (request frames),
  `operationBase` and `operationAddressTags` (2xx answer frames), each framed only for
  a framed DTR operation, and the request-frame token `"v1opsub"` declares a holder
  that accepts `operationSubpath`. `operationBase` is the one allowlisted header that
  is an address into a participant's system. An older decoder drops the three, and
  `SupportedRequestFrames()` does not list `"v1opsub"`.

- **2026-11-04 — The registrar attests a provider's organization NPIs (§2.3, §2.4, §2.5).**
  `PUT /register/{id}/provider-ids`, under the Trust admin authority, replaces the NPIs a
  provider is attested for, each on the operator's recorded check that it names an
  organization, and `GET /holders` serves them on the provider's row as `providerIds`.
  The registrar checks an NPI's form, never whom it was issued to: the operator states
  that in the check. `POST /register` carrying `providerIds` answers `400`, and a
  holder's own `PUT /register/{id}` carrying a different set answers `403`. Nothing
  else you send changes.

- **2026-11-04 — From shn-sdk v1.7.0, the SDK reads a provider's attested identifiers from the holder feed (§2.3).**
  `Holder.ProviderIDs` decodes a row's `providerIds`: the organization identifiers a provider
  is operator-attested for, as `ProviderIdentifier` `{ "system", "value" }` pairs in the shape
  of `payerIds`. `RegistryEntry.ProviderIDs` is a field for whoever fills a peer cache from the
  feed; the SDK does not fill one. A row without the field reads as attested for none, and a
  reader that knows only `payerIds` is unaffected. The registrar serves the field for a
  provider an operator has attested (§2.4).

- **2026-11-04 — From shn-gateway v1.7.0, registered edit E-06 re-points the evidence a provider-data request carries (§7b.2).**
  When a provider's system of record holds the member's Patient under its own id, the
  clinical records a provider's gateway on the provider-data origination profile reads to
  complete a PAS submission or update (each Condition, Observation, ClinicalImpression,
  Goal or DiagnosticReport the request references) have their own `subject.reference`
  re-pointed from that Patient to `Patient/<member id>`, as the supplemental report's is.
  Before, every such request was refused with `502 PAS evidence linkage failed` after the
  CRD and questionnaire legs. A record naming anything else is refused (`502`). That
  includes a record naming `Patient/<member id>` while the system holds the member under
  another id, which was carried before and in that system's numbering is another record.
  One a signature covers is refused `422 signed content cannot be edited (E-06,
  <carrier>)`.
- **2026-11-03 — From shn-gateway v1.6.0, a gateway-originated request names the member in a self-subscriber's Coverage slots (§7a.4).**
  When the provider's system names the member's Patient by its own record id, a provider's
  gateway names the patient by the member id in the requests it builds for its own workflow.
  It now does so in a Coverage's `subscriber` and `policyHolder` that name the patient's own
  record, as it does in the beneficiary. Before, such a Coverage on the CRD prefetch, in the
  questionnaire-package request, and in the gateway's own PAS inquiry, named the subscriber
  by the system's own record id, a record the request did not carry. A slot naming another
  person (a dependent's parent) is unchanged.

- **2026-11-03 — From shn-sdk v1.6.0, a dependent's inquiry carries the parent the Coverage names (§7b.2a).**
  `BuildPASInquiryBundle` takes the Coverage's parties (`PASInquiryInputs.CoverageParties`,
  and `PASInquiryRecords.CoverageParties` for `PriorAuthContinuation.InquiryInputs`): a
  person the Coverage names as its subscriber or policyHolder by a literal reference to
  another Patient record rides the inquiry as a Patient entry of its own, your record's own
  bytes, at the fullUrl the Coverage's reference to it resolves to, since the inquiry carries
  your Coverage unchanged. A parent whose record is not supplied, or cannot ride as an entry
  of its own (as the submission reads it; by a reference naming no entry; under a
  beneficiary that does not resolve to your Patient's entry or names another version of it;
  or where a slot or the beneficiary spells its reference member in another case and could
  so name a parent), is refused `ErrPASCoveragePartyNotCarried`, so an inquiry for a dependent
  that names its parent now needs the parent's record. A member who is their own
  subscriber, or a parent contained in the Coverage, is built as before.

- **2026-11-03 — From shn-gateway v1.5.0, a leg goes only to a holder of the role its leg row names for the recipient (§2.3, §6.1, §6.2).**
  The network's Hub and registrar enforce this from their deploy of shn-gateway v1.5.0's
  release, for every gateway, whatever release it runs.
  - **The Hub** (§6.1): from shn-gateway v1.5.0, the network's deploy, a recipient registered with another role than the
    leg's row names for its recipient, or with none, is never contacted: `422` with
    `X-SHN-Delivered: no`, `the recipient cannot take <leg>: it is registered as <role>, and
    <leg> is answered by <roles>`. A requester's gateway from shn-gateway v1.1.0 reads it as it
    reads a leg its recipient does not take, and answers its caller that `422`.
  - **The registrar** (§2.3): from shn-gateway v1.5.0, the network's deploy, a registration, rotation or capabilities
    declaration naming a leg its role does not answer is refused `400`.
  - **The recipient's gateway** (§6.2): from shn-gateway v1.5.0, a Smart Gateway that
    receives a leg whose row names another role refuses it `422` before reading its token, at
    every conformance level, recorded as `routing`.
  - **The Authorization Framework not answering** (§6.1b): from shn-gateway v1.5.0 the `503`
    reads `… so this leg was not sent to the recipient`, where it named the payer.

- **2026-11-02 — From shn-gateway v1.5.0, a payer's attachment-request Task's `payer-url` is re-keyed to the provider gateway's documentation return path (§4.3, §7a.4).**
  As a provider's gateway carries a payer's attachment-request Task (`cdex-attachment-request`) to
  its own system, it replaces the `valueUrl` of the Task's one `payer-url` input with its own
  return path for the payer that sent the Task, so documentation sent there stays on the
  network. It is made by default, even where a signature covers the `payer-url`, and the forward
  names it in `X-SHN-Edited` (`cdex-task-return-rekey`). A `payer-url` in another form, several
  `payer-url` inputs, or a payer that does not take the documentation submission leaves the Task
  as sent, and the exchange records why. This is the second edit made to signed content, after
  the PAS pend's re-key; every other edit of signed content is still refused `422`.
- **2026-11-02 — From shn-gateway v1.4.0, a requester's gateway refuses a facility record about another patient on `POST /scenario/uc05` at `strict` only, unless the record is the claim update's evidence.**
  This applies to a provider gateway that builds the prior-authorization exchange for its
  participant (`ORIGINATION_PROFILE`).
  - **The evidence:** the facility's `DiagnosticReport`, and the `Provenance` that
    attributes it, go into the `pas-claim-update` `ClaimUpdate`, the provider's own message,
    with the report's `subject` re-pointed at the Claim's patient, as before. From
    shn-gateway v1.4.0, if either is about another patient, the gateway refuses its own build
    at every level: `422 build update bundle failed: … (fidelity of SHN's own build)`,
    recorded as `fidelity` at the build stage. No `ClaimUpdate` is sent.
  - **Every other record** on either `federated-query` leg is used for nothing, as before.
    From shn-gateway v1.4.0, whether it is about the member is the content check
    `patient.answer`, as on a participant's own federated query: refused
    `502 federated response refused: …` at `strict`, and carried below it, recorded at
    `observe` and `structural`.
  - **Before shn-gateway v1.4.0,** both cases were `502 federated response refused: …` at
    every level.
  - **Both refusals,** from shn-gateway v1.4.0, say which legs the request had already sent;
    those legs were carried and stand.
- **2026-11-01 — From shn-sdk v1.4.0 and shn-gateway v1.4.0, a dependent's parent carried as a `Patient` entry of its own is the Coverage's party, on the request and on the answer (§7a.3).**
  A Coverage's party is a contained Patient, or a `Patient` entry of its own that only a
  Coverage's `subscriber` or `policyHolder` names: by the entry's exact `fullUrl` or by a
  relative reference that resolves to it against the Coverage entry's base (never by id alone),
  and referred to by nothing else in the Bundle. `shnsdk.CoverageEntryParties` (from shn-sdk
  v1.3.0) is that rule; it does not check that the Coverage's `beneficiary` is the member, which
  the checks below do, refusing another member as before. From shn-gateway v1.4.0 a Smart
  Gateway reads such an entry as it reads a contained party, on a PAS request (`Claim/$submit`,
  an amendment and `Claim/$inquire`, rule `patient.mixed`, the inquiry's own member check
  included) and on its answer
  (`patient.answer`): the parent's entry is not read as a second patient, the slot's reference
  and an identifier beside it that the parent carries name the parent, and what the parent's
  entry references is still read. The patients a request involves (§5.1) do not include the
  parent, but do include a patient the parent's entry names (one it links to, say), as for a
  parent contained in the Coverage. Before, such a request was refused at `strict` (`403 inconsistent patient in PAS
  bundle`, or `… in PAS inquiry`) and such an answer refused at `strict` (`PAS response has
  inconsistent patient linkage`, `PAS inquiry answer has inconsistent patient linkage`), each
  recorded and carried at `observe` and `structural`; both are now carried and read at every
  level. From shn-sdk v1.4.0 a `shnsdk.Responder` reads a PAS request, and checks the response
  it builds, the same way; before, it refused the request. From shn-sdk v1.4.0 the PAS builders
  carry such an entry too (the next entry). Unchanged: a `Patient` entry no Coverage names, one named by a relative
  reference that does not resolve to its `fullUrl`, and one anything else in the Bundle refers
  to (the Claim, an extension, a beneficiary) are another patient, refused at `strict` and
  recorded and carried at `observe` and `structural`, as is another patient's Coverage entry
  and that patient; nothing is checked at `none`.

- **2026-11-01 — From shn-sdk v1.4.0 the PAS builders carry a dependent's parent as a `Patient` entry of its own (§7a.3).**
  `BuildConformantClaimBundle(AtLine)Exact` and `BuildConformantClaimUpdateBundle(AtLine)Exact`
  take `CoverageParties`, your own `Patient` records of the people the member's Coverage names
  as `subscriber` or `policyHolder` who are not the member. When the Coverage's `beneficiary`
  names the member by a literal reference and a slot names another Patient record by one, that
  person's record rides as a `Patient` entry of its own, less `meta.profile`, after the member's,
  and the slot names that entry: the Coverage's party by `shnsdk.CoverageEntryParties`. A
  Coverage naming such a person whose record was not supplied, or cannot ride (among other
  reasons: it makes a reference, contains other resources, is another version than the slot
  names, or another element of the request names that person too), is refused with
  `shnsdk.ErrPASCoveragePartyNotCarried`, before anything is sent. The Deprecated builders
  ignore `CoverageParties`. Before, every such Coverage was refused (`names someone other than
  the member it covers`). Unchanged: a request whose Coverage names its party as a contained
  `Patient`, or no one but the member, is byte-identical; a supplied record the Coverage does not
  name is not carried; a `RelatedPerson` or `Organization` in those slots, or a slot beside a
  `beneficiary` naming no literal Patient, is refused. A `shnsdk.Responder` from shn-sdk v1.4.0
  and a Smart Gateway from shn-gateway v1.4.0 read the parent's entry as the Coverage's party
  (the previous entry); an earlier gateway's `patient.mixed` check, the sender's own at ingress
  and the payer's, reads it as a second patient, refusing such a request at `strict` and
  recording and carrying it at `observe` and `structural`.

- **2026-11-01 — What a provider can do instead of a documentation submission over its bounds (§5.3).**
  An attachment given by `url` is carried as sent, whatever size it states, and CDex 2.1.0's
  `Final` lets documentation be split over several submissions, each carried as sent. Neither
  has been shown with a payer.

- **2026-10-31 — From shn-gateway v1.3.0, a payer's 2xx answer reaches the provider's system with its `ETag`, `Last-Modified` and `Retry-After` (§6.3).**
  Each is carried as sent, on every Da Vinci ingress route. One a frame cannot carry is
  left out and recorded, and so are an answer's headers when, with them, it would leave
  less than 64 KiB under the network's limit for its authorization. A gateway's
  answer carrying a strong `ETag` stays uncoded, since gzip would make that validator
  untrue. A registered edit of an answer drops its `ETag` under its own disclosure, and a
  strong `ETag` on an answer the transport decoded from gzip is left out. The limit on
  an answer also covers its frame header: a frame whose own `Content-Type` is over the
  header limit is refused as `routing`, since bare the answer would lose its status.

- **2026-10-31 — From shn-sdk v1.3.0, `CheckPASSubmittedFactsCarriedAtLine` reports a stated reference no amendment can carry (§7a.3).**
  From PAS 2.1 an amendment carries your submitted Claim whole, so a reference you stated inside a
  claim fact must resolve in its bundle. This new check refuses (`ErrPASPriorClaimNotCarried`),
  before anything is sent, a reference to a resource type the bundle has no entry of, an absolute one
  under another base, and one that is not a type and an id. Run it only for a submission that will
  be amended: one that is not is carried as stated. A reference to a type the bundle holds, and a
  local one, are still decided at the build, so a submission that passes can still be refused then.

- **2026-10-31 — From shn-sdk v1.3.0, a message frame's allowlist adds a success answer's `ETag`, `Last-Modified` and `Retry-After` (§6.3).**
  An older decoder drops them. `EncodeHTTPFrameHeaders` and `EncodeHTTPFrame` now refuse
  a header segment `DecodeHTTPFrame` would not read, as `ErrFrameHeaderTooLarge`, and
  `FrameCarriesHeaderValue` and `ErrFrameHeaderValue` are new. Locations stay off the
  allowlist: each is an address into a participant's system. Every allowlisted name is
  now matched in any case and framed under its listed spelling, and one header given
  twice is the new `ErrFrameHeaderDuplicate` (§6.3).

- **2026-10-31 — From shn-sdk v1.2.0, an amendment links its attached answer at PAS 2.2 on the report type you state, and a `CommunicationRequest` is read as a pend (§7b.2).**
  `ConformantClaimUpdateInputs.ReportType` states the X12 PWK01 report type, and
  `shnsdk.CheckPASReportType` checks it before anything is sent. Without a statement,
  nothing is linked at PAS 2.2, as before. A pended response's `CommunicationRequest` names
  the item and the need as a `Task` does, and `PendedResponseDetail.Requests` lists them. A
  discovery persona's `amendment` can state `reportType`, which a Smart Gateway's routes take
  from shn-gateway v1.2.0.
  A statement the amendment does not carry is recorded, in `editsNotMade`, as
  `amendment:report-type-not-carried`.
- **2026-10-31 — From shn-gateway v1.2.0, a questionnaire package answer whose own-line check could not run is carried as sent (§7a.4).**
  From shn-gateway v1.2.0, when a provider's gateway that sets `TRANSLATE_IG_LINES=true` and declares one
  DTR line cannot tell whether a payer's questionnaire package answer is valid at its own line, because the
  check could not run or that line's validator lane is still qualifying, it renames nothing on a guess
  (E-08): the answer reaches its system as sent, and the gateway's record names
  `E-08:check-could-not-run`. At `structural` and `strict` the gateway's own check of the answer runs first
  and can refuse it, and then the record's `editsNotMade` stays empty. Before, such a line was passed over, and an answer
  another line of its name family validated was renamed.
- **2026-10-31 — From shn-gateway v1.1.0, a gateway bounds the large bodies it holds at once (§6.1, §6.2).**
  A recipient's Smart Gateway with no room for an envelope over 8 MiB refuses it `503` with
  `Retry-After` and `X-SHN-Not-Acted: at-capacity`, a second value of that header, and the Hub relays
  it, not delivered, as it does `requester-unknown`. A provider's gateway with no room for a
  documentation attachment submission refuses it `503` with `Retry-After`. An envelope at or under
  8 MiB is never counted. Each is `routing`, and transient.
- **2026-10-31 — From shn-gateway v1.1.0, a pended answer's `payer-url` is re-keyed only for a payer that takes the leg (§7b.1a).**
  A provider's gateway re-keys it only where the routed payer's registry entry lists `cdex-attachment-submit`. Any other payer's `payer-url` is carried as sent, and recorded (`E-10:payer-does-not-take`): the Hub refuses that leg to a payer that does not take it. `GET /cdex/payers` lists only the payers that take it.
- **2026-10-30 — From shn-gateway v1.1.0, a gateway verifies each involved patient's token (§4.1, §5.1).**
  It uses `shnsdk.VerifyInvolved` before listing the token. One that does not verify for the leg and
  patient leaves its patient out, as a Framework failure does, and the leg is sent, with no record
  under that patient. Before, the token was listed, and on a request the Hub refused the whole leg.
  The Hub's own check of the list is unchanged. The access line's new `involvedOmitted` counts the
  patients left out, by reason.

- **2026-10-30 — The Hub holds each envelope to its leg's limit, and bounds the large envelopes it holds at once (§5).**
  The `cdex-attachment-submit` leg's limit at the Hub is 22 MiB; every other leg's stays 8 MiB.
  An envelope over 8 MiB that does not fit is refused `503` with `Retry-After`, not delivered.
  An envelope at or under 8 MiB is never refused for this. On every leg, a request's metadata over
  256 KiB is refused `413`, and an answer's, its involved list aside, `502`, marked delivered. From
  shn-gateway v1.1.0, a gateway records the budget's refusal as `routing`.
- **2026-10-30 — From shn-gateway v1.1.0, a responder's gateway verifies its own answer token before sending the answer (§4.4).**
  A token that does not verify for the answer being sent (`VerifyBound` against the Framework's
  key, bound to its frame, operation, correlation, holder, patient and payload hash) is a
  refusal on per-leg authority, at every conformance level. The answer is not sent. Once its system
  has answered, a responder's gateway that cannot authorize its answer for any reason (the token
  does not verify, no usable token, a denial, the Framework unavailable) attests it: a raw
  `502 {"error", "rule":"authority"}` (`"audit"` for the Framework's audit refusal) marked
  `X-SHN-Delivered: yes`. The Hub answers the requester's gateway `502 forward to recipient failed:
  the recipient's gateway refused its system's answer` with that rule, delivered yes. A Smart Gateway
  records the responder gateway's refusal on that rule and answers its caller `502 the recipient
  received this request and answered, but its gateway refused to send the answer; it may have acted
  on the request: check its outcome before resending`. Before its system has answered, or when
  the requester has left, a responder's gateway answers the plain `502 authorization failed`,
  and delivery stays unknown. Before, a token that did not verify was sent and the Hub refused it
  (`response leg authorization failed`, marked `X-SHN-Delivered: yes`); the requester's gateway
  answered its caller that the answer was lost on the way back and recorded the Hub's refusal on
  `authority`. A payer given no token answered delivery unknown. An answer the Framework
  authorized is sent as before.

- **2026-10-30 — From shn-gateway v1.1.0, a Smart Gateway declares what it takes at each start, and a leg its recipient does not take reaches the caller as a `422` (§2.4, §6.1b).**
  At each start a gateway declares the legs it compiles for its role (`PUT /register/{id}/capabilities`), and sends the declaration again until the registrar has it, except after a `409`, which it does not resend; a `404` or `405` drops it to a try an hour after four tries; a failure never stops the gateway. A provider's gateway answers the Hub's `422` for such a leg with a `422` and the Hub's reason as it stands, where it answered `502 … hub refused the exchange: …`. It decides by the status and `X-SHN-Delivered: no`, never by the reason. The exchange record names the Hub's refusal on `routing`.
- **2026-10-30 — The Hub verifies a sender's assertion before reading its request body (§3.4).**
  A request whose `X-Holder-Assertion` does not verify is refused `401` before its body is
  buffered or decoded; one whose assertion fails and whose body is also refused for itself
  is now answered `401`, where it was `413` or `400`. Which requests consume an assertion
  is unchanged.
- **2026-10-30 — From shn-gateway v1.1.0, a documentation attachment submission has its own size bounds, and a payer may declare the largest file it accepts (§5).**
  The `cdex-attachment-submit` leg's body may be up to 16 MiB, its envelope up to 22 MiB. A
  payer's declared `attachmentMaxBytes` bounds each inline file, applied by the provider's gateway
  before sending; a file over it is refused `413` as `routing`.
- **2026-10-29 — From shn-gateway v1.1.0, a pended PAS answer's `payer-url` is re-keyed to the provider gateway's documentation return path (§7b.1a, §7a.4).**
  A provider's gateway relaying a payer's answer to a PAS submit, update or inquiry to its own
  system replaces the `valueUrl` of each Task's `payer-url` input with its own return path for
  the payer the exchange was routed to, so documentation sent there stays on the network. It
  is made by default, even where a signature covers the `payer-url`, and the answer names it in
  `X-SHN-Edited`. Every other edit of signed content is still refused `422`. Before, the answer
  was relayed exactly and the `payer-url` named the payer's own address.

- **2026-10-27 — From shn-gateway v1.1.0, a requester's gateway verifies its own request token before sending the leg (§4.4).**
  A 2xx `POST /authorize` answer that carries no token, a `null` token or an unsigned one is an
  authorization failure. So is a token that does not verify for the leg being sent (`VerifyBound`
  against the Framework's key, bound to its frame, operation, correlation, holder, patient and
  payload hash). The leg is not sent. The caller gets `502 authorization failed`, and the leg is
  recorded as the gateway's refusal on `authority`. Before, such a leg was sent, and the Hub refused it
  (`502 hub refused the exchange: authz token verification failed`, recorded as the Hub's refusal
  on `authority`), with nothing recorded or forwarded. A payer's gateway that gets no token for
  its answer does not send the answer either (what it answers instead is the 2026-10-30 entry).
  An involved patient with no
  token, or one with no signature, is left out as failed. The Framework's own answers are unchanged, and a leg the Framework authorized is sent
  as before.

- **2026-10-27 — `POST /authorize` names the audit rule when it cannot record a decision (§4.1).**
  The 502 `decision audit failed` gains `"rule":"audit"`. This is additive: the status and the
  `error` text are unchanged, and no token is minted. It names the network primitive the
  Framework refused on: the audit trail, which every decision must reach before it is answered.
  The answer is now sent as `application/json`, the JSON object this section has always
  documented; before, it went out as `text/plain`. From shn-gateway v1.1.0, a
  requester's gateway records that leg as refused by the Authorization Framework on the
  `audit` rule, read from `rule`, where it recorded `other` before. Its caller's answer is still the
  opaque 502 `authorization failed`. A gateway at v1.0.0 or earlier ignores `rule` and records
  `other` exactly as before. A Framework answer that states no rule, or one
  the gateway does not read, is the gateway's refusal on `authority` from shn-gateway v1.1.0, and
  so is a Framework that cannot be reached: no authority could be obtained, and the access line's
  `authorizeError` says why. The caller's answer is unchanged.

- **2026-10-27 — From shn-sdk v1.1.0, `ConformantClaimInputs.InfoChanged` is Deprecated.**
  It marks every item of a fresh submission with the PAS `infoChanged` code `changed`
  ("previously sent information has been changed"). A submission has no prior, so that is
  never true of its items. Its behaviour is unchanged in this release, and a later minor
  release removes it, named in that release's notes. An amendment's `infoChanged` markers
  are derived from the submission it continues (§7b.2); you state none. Nothing on the wire
  changes.

- **2026-10-27 — From shn-sdk v1.1.0, an amendment carries your submitted Claim as you sent it (§7b.2).**
  At PAS 2.1 and 2.2 the prior-Claim entry is the submitted Claim as sent, no longer a
  restatement of its correlation identifier, `created`, type and priority. `PASPriorClaim`
  gains `Claim`, which `PASPriorClaimOf` records; `ClaimType`, `Priority`, `Created` and
  `Items` are Deprecated and unread. A record without the Claim refuses the amendment
  (`ErrPASPriorClaimNotCarried`), and so does one whose Claim names another submission or
  references what the amendment's bundle does not carry. A `PriorAuthResume` handle shn-sdk
  v1.0.0 or earlier wrote has no Claim, so `ResumePriorAuth` refuses it: resubmit the
  request instead of amending it.

- **2026-10-27 — From shn-sdk v1.1.0, the SDK no longer has `BuildCoverageWithPayer`.**
  shn-sdk v0.62.0 deprecated it because it makes up most of the Coverage it returns, and v1.0.0
  kept it. A member's Coverage is a record in your own system: read it from there and pass those
  bytes, or build one that names its payer with `BuildCoverageExact`. Nothing on the wire changes.

- **2026-10-27 — The shn-sdk minor release after v1.0.0 deletes most of the v0.61.1 builders.**
  `BuildEligibilityRequest`, `BuildEligibilityResponse`, `BuildCoverage`,
  `BuildConformantClaimBundleAtLine`, `BuildConformantClaimUpdateBundleAtLine`,
  `BuildClaimResponse`, `BuildClaimResponseAtLine`, `BuildPendedClaimResponseAtLine`,
  `BuildDeniedResponseAtLine` and `BuildDeniedResponseWithNotesAtLine` leave the SDK's Go API.
  shn-sdk v0.62.0 deprecated them because each writes values the caller never stated, and v1.0.0
  kept them. Use the `Exact` builder each one named. `BuildConformantClaimBundle`,
  `BuildConformantClaimUpdateBundle` and `BuildDeniedResponse` stay, Deprecated, until the
  shn-kit stops calling them. Nothing on the wire changes.

- **2026-10-27 — The shn-sdk minor release after v1.0.0 deletes the Deprecated decision-EOB, Patient Access and `pa.pdex@2.1` names.**
  `BuildPADecisionEOBExact`, `PADecisionEOBExactParams`, `PADecisionEOBReference`,
  `PADecisionEOBInsurance`, `PADecisionEOBAbsentError`, `PADecisionEOBUnmappedError`,
  `BuildPatientAccessCapabilityStatementExact` and `shnsdk.ContractPAPDex21` leave the SDK's Go
  API. shn-sdk v0.63.0 deprecated them with no replacement, and v1.0.0 kept them. No gateway
  builds a decision EOB, serves a Patient Access API or declares `pa.pdex@2.1`, and
  `shnsdk.ParseDeclaredContractVersions` still refuses a set naming the token, with the same
  reason. Nothing on the wire changes.

- **2026-10-24 — From shn-gateway v1.0.0, a Smart Gateway starts only on a network that accepts wire protocol `2.0.0` (§1a).**
  It reads the descriptor once at start, and refuses to start unless
  `wireProtocolVersionsAccepted` contains `2.0.0` (with the field absent, unless
  `wireProtocolVersion` is `2.0.0`), or when it cannot read the descriptor. The refusal names the
  network's accepted list and the remedy. A gateway before v1.0.0 makes no such check.

- **2026-10-24 — The eligibility, patient-DTR and federated query legs are evolving under the Smart Gateway's promise (§4.3).**
  shn-gateway's `STABILITY.md` puts the `coverage-eligibility`, `patient-dtr` and
  `federated-query` legs in its evolving tier at v1.0: a minor gateway release may change
  how the gateway carries them. This protocol's own versioning still governs their names;
  nothing on the wire changes.

- **2026-10-23 — A network accepts wire protocol `2.0.0` once its Audit Plane accepts what a `2.0.0` gateway writes (§1a).**
  Its descriptor's `wireProtocolVersionsAccepted` becomes `["1.1.0", "2.0.0"]` when the
  Audit Plane the descriptor names (`endpoints.audit`) accepts version 2 audit records;
  until then it stays `["1.1.0"]`. `wireProtocolVersion` stays `1.1.0`, so a gateway or
  CLI on `1.1.0` goes on exactly as before. Each network lists `2.0.0` on its own.

- **2026-10-23 — From shn-sdk v1.0.0, the SDK declares wire protocol `2.0.0` and speaks `1.1.0` beside it (§1a).**
  `WireProtocolVersion` is `2.0.0` and `WireProtocolVersions()` is `["1.1.0", "2.0.0"]`, so
  `shn doctor` and `shn priorauth` go on against a network that speaks or accepts either.
  The SDK sends no involvement value; a gateway does. Its CLI reads a `2.0.0` descriptor,
  which leaves out `endpoints.patientAccess`, `contractVersions` and `demoResponders`: it
  finds the test payer by the persona's `payerId`, and a persona or handle without one
  refuses and says why. The SDK deprecates `Discovery.DemoResponders`,
  `Discovery.ContractVersions` and `DiscoveryEndpoints.PatientAccess`; a network on `1.1.0`
  still states `demoResponders` and `endpoints.patientAccess`.

- **2026-10-23 — The discovery descriptor lists the network's workstreams (§1a).**
  The new `workstreams` field names each workstream the network carries, with its legs
  (prefixed names, request and response frame and operation, whether advertised) and the
  contract lines its messages are built to, read from the same leg table as
  `operations`. It is additive: no wire protocol version change, and every other field
  is unchanged. From shn-sdk v1.0.0, `shnsdk.Discovery.Workstreams` decodes it.

- **2026-10-23 — From shn-sdk v1.0.0, the SDK's originators name each leg with its workstream's prefix (§4.3).**
  `RunEligibility`, `RunPriorAuth`, `ResumePriorAuth` and `Inquire` send every leg under
  its prefixed name (`pa.pas-claim`). The Hub forwards the flat name to the payer and
  returns each answer under the prefixed one, which the SDK reads as the same leg. The
  `Responder` still answers under the name the request used.

- **2026-10-23 — From shn-gateway v1.0.0, a gateway that states no conformance level runs at `none` (§8.1).**
  From shn-gateway v1.0.0, a gateway that leaves `CONFORMANCE_ENFORCEMENT` unset runs no
  payload conformance check, records no finding and needs no validator, exactly as at
  `none`. Before v1.0.0 an unset level was `observe`, which checked every payload and
  recorded each defect. Payload conformance is each participant's opt-in: a gateway that
  wants its payloads checked sets `observe`, `structural` or `strict`. Nothing is newly
  refused: the network rules and the check of a payload a gateway translated between IG
  lines refuse at every level, as before. A gateway that sets its level sees no change.

- **2026-10-22 — From shn-gateway v1.0.0, no payer is exempt from a provider gateway's answer checks; a participant tolerates the payers it lists (`CONFORMANCE_TOLERATE_PEERS`) (§7a.4, §8.1).**
  Before, a provider gateway on the `provider-data` or `demo` origination lane did not
  check the network's reference payers' answers to the legs it originated (00001, 00300,
  00301 and the two SHN bridging-demo payers): no validator call, no finding, the answer
  relayed at every level. From shn-gateway v1.0.0 every payer's answer is checked at the
  gateway's level, on every lane. A participant that tolerates a payer's known defects
  lists it in `CONFORMANCE_TOLERATE_PEERS` (`<system>|<value>` payer identities, the
  identity the exchange was routed by): a defect the FHIR profile check of that payer's
  DTR or PAS answer would refuse is then recorded and the answer carried, the finding
  marked `tolerated: true`. The same rule applies to the answers a provider's gateway
  carries for its own system through its Da Vinci ingress. Only that check is tolerated:
  the content rules on an answer (`answer.shape`, `patient.answer`) and the CDS Hooks
  answer check refuse as ever, as do network rules; a check that could not run is never
  tolerated. Unset, the list tolerates no one. A provider at `structural` or `strict`
  that originates to a reference payer now sees that payer's non-conformant answers
  refused unless it lists the payer; at `none` and `observe` nothing changes but the
  findings `observe` now records. SHN's own provider gateways list the reference payers.

- **2026-10-22 — From shn-gateway v1.0.0, a provider's gateway validates a payer's questionnaire package answer it relays to its own system (§7a.4).**
  From shn-gateway v1.0.0, the payer's answer to a DTR `$questionnaire-package` request that
  a provider's gateway carries for its own system through its Da Vinci ingress is validated
  at the gateway's level against the operation's output Parameters profile, as the PAS
  answers it carries are, for every payer, and whether or not the gateway then carries it
  into its own DTR line's names (E-08): `none` does not check, `observe` records,
  `structural` refuses a structural issue, `strict` refuses any issue (`502`) and a check
  that cannot run (`500`). An empty answer (a `204`, or a `2xx` with no body) has no
  package to judge and is carried as sent. The answer is judged at the lines whose profile constrains the
  parameter names it uses, the routed line first when it is one of them: `PackageBundle`
  and `operationOutcome` at DTR 2.0.1 and 2.1.0, `packagebundle` at 2.2.0, a line of each
  when it uses both, and every line when it uses neither. It is valid when it is valid at
  one of them (at each family, for both); a line whose profile leaves its names in an open
  slice does not judge them. One valid only at a line after the first is carried with a
  finding naming the lines it failed and the line it passed. Before, an answer that
  conformed to none of those lines was relayed at every level unless the gateway carried
  it into its own DTR line's names (from shn-gateway v0.62.0; from v0.63.0 only with
  `TRANSLATE_IG_LINES=true`), which judged it at one
  line of its names (the routed line when it is one of them, else the first of them: 2.0,
  or 2.2 for `packagebundle`). A provider at `structural` or `strict`
  paired with a payer whose package answers conform to none of their lines now sees them
  refused. For the answers that check judged, four things change:
  - from shn-gateway v1.0.0, a refusal is `502` with the OperationOutcome issue code
    `processing` and the diagnostics `ingress validation failed`, as for the carried PAS
    answers, where it was `422` with the code `not-supported` and the validator's issues
    (the issues are to be restored to the refusal);
  - from shn-gateway v1.0.0, an answer is classified by its best verdict across the lines of
    its names, as a PAS answer is across its lines: one with a structural issue at the line
    that check judged and only a deeper issue at the other is recorded at `structural`,
    where it was refused;
  - from shn-gateway v1.0.0, a claim the answer makes (a versioned profile claims its line;
    a structural marker claims the lines whose packages define it where it sits, every line
    for `qr-context`) decides when none of its lines can be judged (no validator lane, or a
    validator that does not answer): the check is unavailable, recorded at `structural` and
    refused `500` at `strict`, where the line that check judged decided (`422`);
  - from shn-gateway v1.0.0, a line of its names that is neither the routed line nor needed
    to meet a claim never decides when it cannot be judged: where that check judged such a
    line and could not (unavailable, carried at `structural`, `500` at `strict`), the answer
    is now decided by the other line's verdict, refused `502` at `structural` and `strict`
    when that line refuses.
  The provider's own DTR fetch (module 1) now judges a payer's package answer at the lines
  of its names by the same rule, against the profiles the answer declares, as before. A
  line outside them, the routed line or a claimed line included, no longer judges it at
  all: it neither passes it, nor makes the check unavailable when it cannot be judged, nor
  gives the best verdict. So an answer such a line passed, left unavailable (carried at
  `structural`, `500` at `strict`) or found only a deeper issue in (recorded at
  `structural`) is now decided by the lines of its names, refused at `structural` for a
  structural issue there. With no lane for any of them the check is unavailable (`500` at
  `strict`), where the routed line judged it.

- **2026-10-22 — The registrar keeps every signing key it gives a holder (§2.3, §2.4).**
  A holder's signing key is kept after a rotation, a revocation or a deregistration,
  so the network can still authenticate the audit records the holder signed with it.
  Two new refusals follow: `POST /register` with an id that was registered before
  answers `409 holder id has key history`, and `POST /register` or
  `PUT /register/{id}` with a signing key the Trust operator marked compromised
  answers `409 signing key is marked compromised`. `POST /revoke` accepts
  `"compromised": true`. Nothing else you send changes.

- **2026-10-22 — From shn-gateway v1.0.0, a Smart Gateway names each leg with its workstream's prefix (§4.3).**
  A v1.0.0 gateway sends every leg's envelope under its prefixed name (`pa.pas-claim`),
  reads a request under either name, and answers under the prefixed name. The network's
  Hub forwards each request under the flat name and returns each answer under the name its
  requester used, whatever the descriptor's `wireProtocolVersionsAccepted` lists (today
  `["1.1.0"]`), so a gateway before v1.0.0
  sends, receives and is answered under the flat names as before. The token's operations
  do not change.

- **2026-10-22 — The network's writers can write version 2 audit records (§2.5.2).**
  A network whose Audit Plane admits version 2 records can switch its writers to
  version 2: each record then carries `version: 2`, an exchange leg's workstream-prefixed
  name (`pa.pas-claim`), the leg's id as `correlationId`, and the neutral involvement values
  `responder-held` and `responder-derived`. Each network switches on its own, and nothing you
  send changes.

- **2026-10-21 — `POST /authorize` refuses an operation outside the record shape (§4.1).**
  An `operation` that is empty, or is not lower-case ASCII letters, digits and hyphens starting with
  a letter or digit and at most 64 characters, is refused `400 invalid operation` before any
  decision, and nothing is recorded: its decision could not be recorded as one. Before, the
  policy denied it `403 forbidden` and the denial was recorded. Every operation §4.3 lists
  fits the shape, and a well-formed operation the policy does not know is still denied `403`
  and recorded. Nothing a Smart Gateway or the SDK sends today changes.

- **2026-10-21 — From shn-gateway v1.0.0 and shn-sdk v1.0.0, a CRD request's Bundle entries carry absolute fullUrls (§7a).**
  The `draftOrders` Bundle a provider's Smart Gateway builds for an `order-sign` or `order-select`
  request names each entry by an absolute `urn:uuid:` fullUrl, as FHIR R4 requires of a Bundle
  entry, instead of the order's relative `Type/id`. So does the `deviceHistory` prefetch Bundle it
  builds for an `order-dispatch` request when your system's own search is left out. The UUID is
  derived from the request's `hookInstance` and the entry's place, never the order's own id. The
  SDK's `RunPriorAuth` builds its `draftOrders` the same way. `selections` and `dispatchedOrders`
  still name orders as `Type/id`, the order inside is carried as sent, and nothing is refused.

- **2026-10-21 — From shn-sdk v1.0.0, `CheckCDSHooksRequest` certifies a CDS Hooks request (§7a).**
  `CheckCDSHooksRequest(body, line)` and `CDSHooksRequestRules()` are new, the request twins of
  `CheckCDSHooksResponse` and `CDSHooksRules`: the CDS Hooks 2.0 request rules, the order-select,
  order-sign and order-dispatch contexts, and at line `"2.2"` CRD 2.2.1's request model. It only
  observes, and no gateway runs it. For a request `BuildCRDRequest` builds from FHIR resources it
  reports exactly `crd.fhirServer` and `crd.fhirAuthorization` at `"2.2"`, the members the network
  omits by design.

- **2026-10-21 — The network accepts the neutral involvement values on an answer (§4.1, §5.1).**
  While the network moves to wire protocol 2.0.0, a payer's answer may name its own binding
  of the member as `responder-held` or `responder-derived`, the names wire protocol 2.0.0
  uses, as well as `payer-held` or `payer-derived`. `POST /authorize` mints a token carrying
  the value you state, and the Hub accepts it on an answer entry whose token carries the same
  value. Every record keeps today's vocabulary: the Authorization Framework's decision and the
  Hub's paired record say `payer-held` or `payer-derived`. A request still names only
  `request-named`, and a value of neither vocabulary is refused `400 invalid involvement`, as
  before. Nothing you send today changes.

- **2026-10-20 — The authorization policy no longer authorizes `patient-access-read` (§4.1, §4.3).**
  The non-envelope `patient-access-read` operation, which no Smart Gateway served, has left
  the network's leg taxonomy, and the authorization policy authorizes it for no one: every
  operation it authorizes rides an envelope and binds its payload hash. The `federated-query`
  transaction type is now the Federated Query Services workstream's (`fqs`) rather than Prior
  Authorization's; its operations, frames, roles, scope and consent check, and its place in
  discovery's `operations[]`, are unchanged.

- **2026-10-20 — From shn-sdk v0.63.0, a PAS 2.0.1 amendment is one Claim (§7b.2).**
  PAS 2.0.1's request Bundle allows one `Claim`. At PAS 2.0 the SDK's update builder
  (`BuildConformantClaimUpdateBundleExact`, `BuildConformantClaimUpdateBundleAtLineExact("2.0")`,
  and `ResumePriorAuth`) now sends the update alone: its `Claim.related[0].claim` names the
  prior by your submission's correlation identifier, with no `reference` and no prior `Claim`
  entry. A provider's Smart Gateway amends the same way once it is built on this SDK
  (shn-gateway v0.63.0 is built on shn-sdk v0.62.0, and still carries the prior), for an
  amendment it builds at 2.0; one it builds at 2.1 or 2.2 for a 2.0.1 payer (carried at its
  own line, or translated down, §8.6) still carries the prior.
  At PAS 2.1 and 2.2 nothing changes: the update carries the prior `Claim`, as the IG
  requires. The Da Vinci reference payers at 2.0.1 (routes `00001` and `00300`) look the prior
  up in their own records and still accept an update that carries it, so an amendment built
  with an earlier SDK is answered as before.

- **2026-10-20 — From shn-gateway v0.63.0, an access line says whose message the answer was.**
  From shn-gateway v0.63.0, an access line names, beside the request's `ownership` and `builder`,
  the answer's: `answerOwnership` (`relayed`, `edited` or `authored`) and `answerBuilder`. The
  answer is the one the gateway gave the participant's own system on a call from it, or sent back
  on a leg from the network. Every refusal the gateway writes is `authored` by `gateway-refusal`.
  `requestEdits` and `answerEdits` split `relayEdits` by the body each edit was made to. Each key is
  absent when empty, and nothing else on the line changes.

- **2026-10-19 — From shn-sdk v0.63.0, `shnsdk.Responder` reads every input form of a coverage eligibility request, as a payer gateway does.**
  The new `ParseEligibilitySubmission` reads the input of `CoverageEligibilityRequest/$submit`
  as a payer gateway answering from its records reads it: the request itself; a `Bundle`
  carrying one request with the resources it references, whose patient reference resolves among
  its entries (by `fullUrl`, or type and id) to a Patient named by its id or, with none, its
  member identifier, and a well-formed Patient reference no entry answers names the id it
  writes; a batch `Bundle` of requests, each alone or in such a `Bundle`; or a `Parameters`
  whose one `resource` parameter holds any of these. The `Responder` answers with it: one request
  about its member; a batch of more than 17 requests `413 the batch carries <n> coverage
  eligibility requests; a gateway reads at most 17 in one batch, so send them in batches of at
  most 17`, before any request's patient is read; and any other batch `501 this payer answers
  coverage eligibility from its records one request at a time, so it does not answer a batch of
  requests: this is the payer's answer, not a network refusal`, since it answers one request at
  a time. An input that can be read two ways is refused with the payer gateway's text, now
  including a `Parameters`' `parameter`, the `name` of any of its parameters or the `resource`
  of its `resource` parameter, and a bundled request's `patient`, `reference` or `contained`,
  named only in another case; a `Parameters`' other parameters are not read, however they spell
  any member other than `name`. An input that is none of the forms, or whose patient names
  no member one way only, is answered `400 parse member failed`. Before, the `Responder` answered
  every `Parameters` and `Bundle` input that reads one way `400 parse member failed`.

- **2026-10-19 — From shn-sdk v0.63.0, the SDK reads a patient reference in every form a Smart Gateway reads.**
  `ParseEligibilityRequestMemberExact`, and so the `Responder`, reads a coverage eligibility
  request's patient as a payer gateway does: a well-formed relative, absolute or versioned
  reference (`[<base>/]Patient/<id>[/_history/<version>]`) names the member by its id, and a
  `#<id>` reference names the one contained Patient with that id, whose `urn:shn:member`
  identifier is the member. A `#<id>` reference naming no contained Patient, or more than one,
  is answered `400 parse member failed`, as a payer gateway answers it, and a member identifier
  carrying a character a reader replaces is refused as the reference itself is. Before, the
  reference was read as written: `https://host/fhir/Patient/<id>` named the member
  `https://host/fhir/Patient/<id>`, and `#<id>` named the member `#<id>`.
  `ParseCDexTaskDataRequest` reads `Task.for` and the query's `patient` the same way, a `#<id>`
  reference as `Patient/<member>` when the member identifier is in a FHIR id's shape, so the two
  compare as one patient however each is written, and `PatientRef` is the relative form
  (`Patient/<id>` for a versioned one too); before, a `Task.for` that was not relative was
  refused. Any other reference is read as written, the query's before it is unescaped. A Task
  that can be read two ways (a repeated member name, a member read named only in another case,
  or a body past the strict reader's bounds), or whose contained resources are no list, has its
  references read as written, as a facility's gateway reads it.
  `ParseEligibilityRequestMember` still reads the reference literally, and its documentation
  says so. `BuildProviderIngressCapabilityStatement` lists `CoverageEligibilityRequest/$submit`
  (`http://hl7.org/fhir/OperationDefinition/CoverageEligibilityRequest-submit`), saying that a
  batch is answered only by a payer whose own endpoint answers batches.

- **2026-10-19 — From shn-sdk v0.63.0, `shnsdk.Responder` reads a coverage eligibility request one way only, as a payer's Smart Gateway does.**
  From shn-sdk v0.63.0, `ParseEligibilityRequestMemberExact` reads the patient of an inbound
  `CoverageEligibilityRequest` by its exact member names, and the `Responder` answers with it,
  refusing at every level, with a payer gateway's text for the same request: one that repeats a
  member name in any object, exactly or in another case (`400 eligibility request repeats the
  JSON member "<name>" in <where>: it can be read two ways, so it is not read`); one naming its
  `resourceType`, its `patient`, the patient's `reference` or, for a `#id` reference, its
  `contained` only in another case (`400 eligibility request names "<member>" for "<name>":
  member names are case-sensitive, so the request names no patient to bind`); and one whose
  patient reference, other than a `#id` one, carries a character a reader replaces, in a body
  that is not well-formed UTF-8 or holds a lone surrogate escape (`400 eligibility request names
  its patient by a value carrying a replaced character …`). A repeat the strict reader does not
  reach, in a body past its bounds, is named `a member name`, and in such a body a member named
  only in another case is refused `400 eligibility request names its type or patient only in
  another case: …`, as a payer gateway refuses them. Before, the `Responder` read the request
  ignoring the case of member names and taking the last of a repeated one, and answered about
  the member that reading found. A request that reads one way only is answered as before, and
  `ParseEligibilityRequestMember` keeps its reading. The `Parameters` and `Bundle` input forms
  are answered `400 parse member failed`, where a payer gateway reads each.

- **2026-10-19 — The discovery descriptor names no PDex IG version (§1a).**
  `igVersions` and each line of `igVersionsByLine` no longer carry a `pdex` key. No Smart
  Gateway builds a PDex resource from shn-gateway v0.63.0 or declares a PDex contract line
  from shn-gateway v0.62.0, so the descriptor no longer names the IG. The preview descriptor
  changes now and production's at its next promotion. Every other key is unchanged, and a
  participant that read the key reads one key fewer.

- **2026-10-19 — From shn-gateway v0.63.0, a gateway that translates plans no translation to a validator lane it cannot reach.**
  With `TRANSLATE_IG_LINES=true`, a chain is planned only to a line whose validator lane can
  certify the result. An explicitly configured lane (`FHIR_VALIDATE_URL_<line>`, or
  `FHIR_VALIDATE_URL` at its own line) that has failed at the connection is not planned to: the leg is carried as sent at the gateway's own
  line and recorded, or refused as `routing` under `REQUIRE_SHARED_LINE=true`, until the lane
  answers its `GET /metadata` again. A lane that only fails to answer in time is asked for its
  metadata once and stays in use if it answers. The exchange that finds a lane down after its
  translation was planned is refused `500`, with nothing sent, at every level. Before v0.63.0
  every exchange to such a lane was refused `500`.

- **2026-10-19 — From shn-gateway v0.63.0, translating between IG lines is the participant's own opt-in (`TRANSLATE_IG_LINES`), off unless set (§8.6).**
  From shn-gateway v0.63.0, a gateway translates a message it builds to a peer's IG line, and
  carries a payer's questionnaire package answer into its own DTR line's names (E-08), only when
  its participant sets `TRANSLATE_IG_LINES=true`. Unset, nothing is translated: a pair that
  shares no line is built natively at a line the peer declares where the gateway can, and
  otherwise carried as sent and recorded, and the answer reaches the participant's system
  exactly as it arrived. A gateway that translates never plans a chain whose only outcome
  would be a refusal (a gated step taken upward, such as PAS 2.0 to 2.1): that pair is carried
  as sent and recorded, or refused as `routing` under `REQUIRE_SHARED_LINE=true`, where before
  v0.63.0 it was refused `422` (`semantic-change refusal`). Before v0.63.0 every gateway
  translated.

- **2026-10-19 — From shn-gateway v0.63.0, a prior-authorization request the gateway builds and carries to the payer's PAS line is recorded as its builder's message, then the registered transform E-09.**
  From shn-gateway v0.63.0, when a provider's gateway builds a PAS submission or update for its
  participant and carries it to a payer that declares only another PAS line, through the
  network's registered PAS steps, the request is sealed as the builder's message then registered
  edit E-09 (`registered-transform`), and its access line names `ownership: edited`, its
  `builder` and `relayEdits` `["E-09"]`. Before, such a request was recorded as `authored`
  with no edit. Before anything is sent, the registered steps are run again on the request as
  built and must make the same bytes, twice; a request that fails that check is refused `500`,
  as the fidelity of the gateway's own edit, and nothing is sent. The check at the payer's line
  that follows is unchanged: at every level, a request not valid there is refused `422`. The
  payer receives the same bytes as before; a
  request built at a line the payer declares, and a request from your own system, are
  unchanged.

- **2026-10-19 — From shn-gateway v0.63.0, a provider's gateway validates a payer's answer it relays to its own system's PAS request (§8.1).**
  From shn-gateway v0.63.0, the payer's answer to a PAS submission, amendment or
  `$inquire` that a provider's gateway carries for its own system through its Da
  Vinci ingress is validated at the gateway's level, as the answers to the legs it
  originates are, and for every payer: `none` does not check, `observe` records,
  `structural` refuses a structural issue, `strict` refuses any issue (`502`) and
  a check that cannot run (`500`). Before, such an answer that conformed to no IG
  line was relayed at every level. A provider at `structural` or `strict` paired
  with a payer whose answers do not conform now sees those answers refused.

- **2026-10-19 — How many identifiers a PAS Claim may carry (§6.1a).**
  §6.1a now says it: exactly one at PAS 2.0.1 (`Claim.identifier` 1..1), two at
  2.1.0 and 2.2.1. A payer echoes the Claim into its answer, so a 2.0.1 Claim with
  a second identifier, such as a `urn:shn:correlation` added beside its own, makes
  both the request and the answer non-conformant. At 2.0.1, make
  `urn:shn:correlation` the Claim's one identifier, or send the existing
  identifier's value as `X-Correlation-Id`.

- **2026-10-18 — From shn-sdk v0.63.0, the SDK names no `pa.pdex@2.1` (§1a, §2.4, §8.6).**
  No gateway declares `pa.pdex@2.1` from shn-gateway v0.62.0, and shn-sdk v0.63.0 drops it
  the same way: `shnsdk.NativeContractVersions()` and `shnsdk.SupportedContractVersions()`
  no longer list it, and `shnsdk.ParseDeclaredContractVersions` refuses a set naming it,
  saying to remove it. `shn register` declares `pa.crd@2.0,pa.dtr@2.0,pa.pas@2.0` by
  default, and `shn register` and `shn rotate --contract-versions` refuse the token; `shn
  rotate` without the option still re-declares the set the registrar holds, as held. The
  discovery descriptor's `bridgedContractVersions` no longer names it.
  `shnsdk.ContractPAPDex21` stays, Deprecated, for a later release to remove. No exchange,
  route or line selection changes: no gateway declares the line.

- **2026-10-18 — From shn-gateway v0.63.0, a module ingress client's request is the gateway's own.**
  A participant can register one of its provider ingress clients as a module ingress client
  (`"module": "on-behalf"` in `INGRESS_CLIENTS_FILE`): a module that builds Da Vinci requests on
  its behalf and sends them to the ingress as its EHR would. Each such request names its builder
  in the `SHN-Builder` header. The gateway seals it as its own message by that builder, sends it
  as built, and records it on the access line as `ownership: authored` with its `builder`.
  An access line for a sent request now also names its `ownership` (`relayed` or `edited` for a
  participant's own request). From shn-gateway v0.63.0 the gateway refuses `422`, as a fidelity
  refusal, at every level and before any leg is sent: a request from the participant's own system
  that sends `SHN-Builder`; a module request that names no builder or repeats the header; a module
  request whose builder is not its module's or does not build the leg's request; and a module
  request the gateway would have to edit. The participant's own requests are carried exactly as
  before.

- **2026-10-18 — From shn-gateway v0.63.0, a payer gateway builds no decision ExplanationOfBenefit (§8.4).**
  From shn-gateway v0.63.0, a payer gateway records the payer's decision on its pend ledger
  (decided, with the payer's outcome and date) and relays the payer's answer exactly as before,
  on the PAS submit leg and from an inquiry's answer, and builds, validates and stores no
  ExplanationOfBenefit from it. The observer events `pa.decision-eob-not-written`,
  `pend.inquiry-eob-withheld` and `pend.eob-removed` are no longer emitted, and at `observe`
  no check waits on the request path but a translated payload's. Before shn-gateway v0.63.0 a
  payer gateway built and stored a base FHIR R4 decision ExplanationOfBenefit, served by no API
  since the Patient Access API went. No network leg, Hub route or exchange changes.

- **2026-10-18 — From shn-gateway v0.63.0, a pended request's follow-up is carried when its pinned line has no reach (§8.6).**
  An amendment or inquiry the gateway builds about a pended prior authorization on its
  participant's behalf still goes to the pend's payer about that pend. (Your system's own
  amendment or inquiry is carried exactly as sent, as before.) When nothing reaches the line the pend was pinned at any more (a lane removed,
  a line no longer declared, or a default lane not yet qualified again after a restart), it is
  built at a line the gateway declares (one the payer also declares, else the gateway's
  highest) and carried as sent, and the difference is recorded: the
  observer event `contract.line-carried`, whose detail names the pinned line, and the route's
  `pinned` on `leg.originated`. Before v0.63.0 it was refused `422 … no bridge to the pinned line
  … remains available` at every level; from v0.63.0 only `REQUIRE_SHARED_LINE=true` refuses it,
  as routing. A follow-up whose pend or payer cannot be resolved is refused as before.

- **2026-10-18 — From shn-gateway v0.63.0, a provider's own system sends a consented federated query through its gateway.**
  From shn-gateway v0.63.0, the provider gateway's Da Vinci ingress serves `POST /Task`: the Da
  Vinci CDex task-based data request a data consumer sends a data source
  (<https://hl7.org/fhir/us/davinci-cdex/task-based-approach.html>), a `cdex-task-data-request`
  Task with one `data-query`. It is carried exactly as sent on the `federated-query` leg to the
  facility its `owner` names by holder identifier (`http://smarthealth.network/ids/holder`; no
  default), and the facility's answer, the Task fulfilled with the records, is relayed exactly.
  Consent is checked as for every federated query: the Authorization Framework for the Task's
  patient with that facility as custodian, then the facility's own backstop, which also binds the
  queried patient to the consented one. The requesting gateway relays the answer exactly:
  refused at every level when it repeats a member name; at `strict` when it reads as about
  another patient (a best-effort content check); at `structural` and `strict` when it is not a
  Task fulfilled with a records Bundle; and as its `$validate` result decides at the provider's
  level. The ingress
  `CapabilityStatement` lists the interaction from a later shn-sdk release; the gateway serves it
  before then.

- **2026-10-17 — From shn-gateway v0.63.0, a provider's own system sends a coverage eligibility request through its gateway.**
  From shn-gateway v0.63.0, the provider gateway's Da Vinci ingress serves `POST
  /CoverageEligibilityRequest/$submit`, the base FHIR R4 operation (IHE FAIS ITI-124): the request
  itself, a `Bundle` carrying it with the resources it references, a `Bundle` that is a batch of
  requests for one payer, or a `Parameters` holding any of these in its `resource` parameter,
  carried to the payer exactly as sent and routed by its `insurer` (or a Coverage's payor), with
  the payer's answer relayed exactly. The first request's patient is the exchange's; every other
  request's is named on its involved list. From shn-gateway v0.63.0, a payer gateway reads every
  form as the requests it holds, and one answering from its records answers a batch `501`. From
  shn-gateway v0.63.0 a batch carries at most 17 requests, the exchange's patient and the 16
  others the Hub records one leg under; each gateway refuses a batch of more `413` at every
  level, before anything is read from it. The ingress `CapabilityStatement` lists the operation from the shn-sdk release
  after v0.62.0; the gateway serves it before then.
- **2026-10-17 — From shn-gateway v0.63.0, no gateway serves a Patient Access API (§4.3, §8.4).**
  A payer gateway no longer serves `GET /metadata` or `GET /ExplanationOfBenefit[/{id}]`,
  and the gateway settings `PATIENT_ACCESS_API`, `AUDIT_URL` and `PHG_URL` are gone: no
  gateway appends patient-access-read records to the Audit Plane, and a provider gateway
  no longer calls the PHG for a denied prior authorization. A payer gateway still builds
  and stores its decision ExplanationOfBenefit, served by no API. The `patient-access`
  frame and the `patient-access-read` operation stay in the authorization policy for a
  future relay of a payer's own Patient Access API. The Audit Plane, a network service,
  no longer counts a participant's key among its network signers (it counted the
  network's own reference payer's, for those records): they are the Hub's audit-signing
  key and the Authorization Framework, plus the Registrar's and the Accounts service's
  keys. No network leg, Hub route or exchange changes.

- **2026-10-17 — The manifest publishes `consentAdminPub`.** It verifies the Trust's
  consent admin, the only caller that can issue, modify or revoke a consent at the
  Global Person Consent service. No participant holds its private half, and nothing
  a participant sends or receives changes.

- **2026-10-17 — From shn-gateway v0.62.0, a patient reference is read in every form on eligibility and federated query.**
  From shn-gateway v0.62.0, a coverage-eligibility request's `patient`, and a federated query's
  `Task.for` and query `patient`, name their patient as a relative reference does when written
  absolute (with or without a version) or contained (the one `urn:shn:member` identifier the
  contained Patient carries; its local id is never read as a member). Before, such a reference
  was read as a literal member id on eligibility and refused on federated query. A contained
  reference that names no contained Patient, or more than one, is refused (`400 parse member
  failed`, where a payer forwarding to its own endpoint carried it before; `403 query rejected:
  …`). Any other reference that is not a well-formed one is read
  as before, as is a request this gateway cannot read strictly (a repeated or case-folded member
  name, among others).

- **2026-10-17 — From shn-gateway v0.62.0, a pair that shares no IG line is carried by default (§6.3, §8.6).**
  - **Requests.** From shn-gateway v0.62.0, a leg to a recipient that shares no declared line,
    and that native reach and transform chains do not reach, is carried at the originating
    gateway's own highest declared line, exactly as built (it was `422 no shared contract line
    …`). A request whose walk to the payer's line would change it is carried as sent, at the
    line it is in: a CDS Hooks or questionnaire-package request from a provider's own system,
    and a questionnaire-package request or PAS inquiry the gateway built (it was `502 … cannot
    be carried to the payer's line unchanged`). A payer gateway forwards to a Da Vinci partner
    whose declared lines share none with its own (it refused `422`).
  - **Claims and stamps.** From shn-gateway v0.62.0, a request frame claiming a line the
    receiver cannot build or validate at is answered as a bare request is (it was `422`), and a
    claim on a version-neutral leg is ignored. An answer stamped with another line than the leg
    routed is relayed (it was `502 … response contract version mismatch …`).
  - **Recorded.** From shn-gateway v0.62.0, each carry is recorded: the observer event
    `contract.line-carried`, and the exchange record's `LineCarried` (`request`, `answer`).
  - **The participant's setting.** From shn-gateway v0.62.0, `REQUIRE_SHARED_LINE=true` makes
    a gateway refuse each of these as before, recorded as `routing` in the exchange record of a
    Da Vinci ingress call or an inbound leg. It never changes the line
    a pair that shares one routes at. Apart from it, a gateway refuses on an IG line only to
    keep its own edits faithful (a transform chain that would lose content of a message the
    gateway built) and when nothing reaches the line a pended request's follow-up is pinned
    to.

- **2026-10-17 — From shn-gateway v0.62.0, one patient-match rule on eligibility, federated query and patient-authored DTR.**
  - **Eligibility.** From shn-gateway v0.62.0, a payer's gateway no longer compares the token's patient with the member the request names.
    The payer answers about the member the request names, from its records, at every
    conformance level, as on the CRD, DTR, PAS and inquiry legs. When the two differ it emits
    `subject.binding-differs`, and, when the Hub lists `involved`, names its own binding on the
    answer (`payer-held`, or `payer-derived` on a payer's own endpoint for a member its records
    do not hold). A payer answering from its records still answers a member they do not hold
    `400 unknown member`.
  - **Federated query.** From shn-gateway v0.62.0, a queried patient the facility cannot match to the token's patient,
    whether the facility does not hold it or it is another patient, is refused at every
    level with one answer, `403 the queried patient cannot be matched to the patient the
    leg's consent covers`, so the answer does not say whether the facility holds the
    patient. It was `400 unknown member` or `403 token subject does not match queried
    patient`. A patient whose records the facility's system answers out of shape gets the
    same answer (it was `502`); an outage of that system is still `503`.
  - **Patient-authored DTR.** From shn-gateway v0.62.0, the same for the patient the PHG would sign as: `403 the patient
    cannot be matched to the patient the leg's authority names` (was `400 unknown member` or
    `403 token subject does not match patient`). A request naming no patient is `400
    patient-dtr request names no patient`.

- **2026-10-17 — A recipient's gateway refuses a sender it does not know yet before acting, and the Hub relays it as retryable (§6.1, §6.1b, §6.2).**
  A Smart Gateway answering a leg used to look its requester up only when sealing the
  answer: for a holder that had just registered, it could act on the leg (adjudicate and
  record a submission) and then answer `500`, which the requester read as "may have
  received this request". From shn-gateway v0.62.0 the answering gateway resolves the
  requester before acting, re-reads the registrar feed once on a miss, and refuses a
  requester still unknown with `503`, `Retry-After` and `X-SHN-Not-Acted:
  requester-unknown`, its statement that it took no action. The Hub relays that answer as a
  `503` not delivered, with the header and the `Retry-After`; the requester's Smart Gateway
  tells its caller to resend after that wait. The Hub change is live with the Hub's next
  deploy; the gateway changes reach a participant with its gateway release.

- **2026-10-16 — `POST /authorize` names a holder it has not read from the feed yet (§4.1).**
  The Authorization Framework answers a holder assertion whose holder it does not know yet
  `401 {"error":"unknown sender"}`, as the Hub does, so a holder that has just registered can
  tell the registrar-poll wait apart from a failed authentication and retry only that. Every
  other assertion failure is still `401 {"error":"unauthorized"}`. The registrar's
  `/holders` feed already publishes who is registered, so the answer reveals nothing new.
- **2026-10-16 — The Hub's replay record holds across a restart, and the Hub uses a holder assertion once (§5.1, §6.1a).**
  The record of routed envelopes is now one the Hub keeps for all its
  instances, where each instance used to keep its own and lose it when it
  restarted; an envelope is refused while its request token lives (up to an
  hour), not for two hours. The Hub now refuses an `X-Holder-Assertion` it has
  seen (409 `replay detected`), as the Authorization Framework already does,
  and a request token the Framework minted more than 5 minutes earlier (400
  `stale or future timestamp`). If the Hub cannot reach its record it refuses
  the leg (503 `replay guard unavailable`, not delivered). The Smart Gateway
  and the SDK send a fresh assertion and a fresh token with every leg, so
  nothing changes for them; a client that reuses one assertion header for
  several requests must issue one per request.

- **2026-10-16 — From shn-sdk v0.62.0, a prior authorization the payer pends again on its amendment can be resumed again (§7b.2).**
  `ResumePriorAuth` returns a
  fresh `Resume` handle when the payer pends the amendment. That handle is now the
  submission's handle with only the payer's continuation, the needed items and the pended
  answer (`PendedResponse`, the amendment's own) replaced, so it keeps the requesting
  provider's and the member's coverage records (`ProviderJSON`, `CoverageJSON`), and the
  next amendment still continues the original submission. Before, it dropped the two
  records, and a second `ResumePriorAuth` with it was refused for want of the payer's
  Organization record.
- **2026-10-16 — From shn-gateway v0.62.0, a provider gateway that declares one DTR line receives a payer's questionnaire package answer under its own line's parameter names (§7a.4).**
  The DTR `$questionnaire-package` output names its package parameter `PackageBundle` at DTR
  2.0.1 and 2.1.0 and `packagebundle` at 2.2.0, and its outcome `operationOutcome` at 2.0.1 and
  2.1.0 (the output profile's name) and `outcome` at 2.2.0. A reader on one line misses the
  other line's names. From shn-gateway v0.62.0, a provider's gateway that declares exactly one
  DTR line renames those parameters of a payer's answer to its own line's names before the
  answer reaches its EHR (registered edit E-08, `dtr-answer-line-names`), when the answer is
  valid at its own line. Beside the names, its package's QuestionnaireResponse crosses the
  lines through the network's registered DTR steps (the Coverage context's place and the
  intended-use code system); every other byte is the payer's. `outcome` is never renamed: it
  is every line's operation name. An answer that cannot be valid at the provider's line once renamed is
  refused at every level, never filled. Before, every answer reached the EHR exactly as the
  payer sent it. A gateway declaring several DTR lines (the provider test endpoint declares 2.0
  and 2.2) still carries the answer exactly.
- **2026-10-10 — From shn-sdk v0.62.0 and shn-gateway v0.62.0, no eligibility request, Coverage or prior-authorization answer names a placeholder payer. Breaking.**
  Through shn-sdk v0.61.x, the SDK's eligibility request and answer, its
  Coverage builder and its prior-authorization answers named the payer
  `Organization/payer`, a reference to no resource and no participant's record, and the
  answers stated the claim type `professional` whatever the request said. From shn-sdk
  v0.62.0, `RunEligibility`'s request names its payer by the identifier the member's
  Coverage names (`Payer.Identity`; `shn eligibility --payer-identifier system=value`), as
  a Smart Gateway's eligibility request does from shn-gateway v0.62.0. The `Responder`'s
  eligibility answer restates the insurer its request named, as written (an identifier, or
  the literal reference an earlier release sends), and its prior-authorization answers
  restate the request Claim's own type and insurer as sent. The builders that do this are
  new in shn-sdk v0.62.0: `BuildEligibilityRequestExact`, `BuildEligibilityAnswer`,
  `BuildEligibilityResponseExact`, `BuildCoverageExact` (a Coverage names the payer it is
  given as its payor) and the PAS answer builders named with `Exact`. Without the value,
  each refuses rather than build: `shnsdk.ErrPayerRecordAbsent`,
  `shnsdk.ErrPASAnswerSourceAbsent`, and a 400 from a Responder answering an eligibility
  request that names no insurer, or a prior-authorization request whose Claim states no
  type or insurer. The earlier builders (`BuildEligibilityRequest`,
  `BuildEligibilityResponse`, `BuildCoverage` and the PAS answer builders without `Exact`)
  keep their shn-sdk v0.61.1 output, Deprecated, and a later SDK release removes them,
  named in that release's notes. The exact API changes are in the SDK's release notes.
- **2026-10-10 — From shn-gateway v0.62.0 and shn-sdk v0.62.0, an amendment carries the caller's own supplemental report, and the SDK builds none (§7b.2). Breaking.**
  `ResumePriorAuth` used to build the
  amendment's DiagnosticReport from a report id, a CPT code and a display, writing an
  effective date and a category no participant's system stated. `SupplementalReport.Report`
  is now the DiagnosticReport the caller's own system holds, as JSON, carried as it is
  apart from the bundle builder's own edits (§7b.2); `ReportID`, `CPT`, `Display` and
  `BuildDiagnosticReport` are removed. A report that is absent, not a `DiagnosticReport`,
  or about another subject than the authorization's patient is refused before anything is
  sent. `shn priorauth resume` takes `--report-file` in place of `--report-id`,
  `--report-cpt` and `--report-display`. The discovery descriptor states each amending
  persona's report (`supplementalReport`), which `shn doctor` sends; with none stated,
  doctor sends no amendment.
- **2026-10-06 — From shn-sdk v0.62.0 and shn-gateway v0.62.0, a prior-authorization Claim states the requester's own request facts (§7a.3, §7b.2). Breaking.**
  From shn-sdk v0.62.0, the PAS request builders named with `Exact`
  (`BuildConformantClaimBundleExact`, `BuildConformantClaimUpdateBundleExact` and their
  `AtLine` forms) and `RunPriorAuth` (`PriorAuthRequest.ClaimFacts`) take the Claim's facts
  (`shnsdk.PASClaimFacts`), and `ResumePriorAuth` reads them from the resume handle
  (`claimFacts`): the Claim's type, priority, item category, place of service and request
  type, each a coding the requester states and the build carries as stated. Through
  shn-sdk v0.61.x the builders wrote the same constants on every request (`professional`,
  priority `normal` without a system, X12 1365 `1`, place of service `11`, request type
  `IN`); the earlier builders (`BuildConformantClaimBundle`,
  `BuildConformantClaimUpdateBundle` and their `AtLine` forms) still do, Deprecated, ignore
  the facts, and a later SDK release removes them, named in that release's notes. Nothing is read from the
  order, and nothing is defaulted. A fact the PAS Claim profile requires at the line and the requester does not
  state is refused before anything is sent, with an error wrapping
  `shnsdk.ErrPASClaimFactAbsent` that names the element (`shnsdk.CheckPASClaimFactsAtLine`
  answers the same without building anything). An amendment states its own
  `CertificationType` (X12 1322, required from PAS 2.1) and restates the submission it
  continues (`PriorClaim`, read off the bytes sent with `shnsdk.PASPriorClaimOf`); a resume
  handle written before shn-sdk v0.62.0 carries no `claimFacts` or `submission` and is
  refused. `shn priorauth`
  reads the facts from the discovery descriptor's persona `order` block, or from
  `--claim-type`, `--priority`, `--service-category`, `--place-of-service` and
  `--request-type`. A Smart Gateway's prior-authorization origination routes take the same
  facts in their request body (`claimFacts`, `certificationType`, with the `member` and the
  `order` they are stated for) and refuse a missing one with 422 before any leg.
- **2026-10-06 — From shn-sdk v0.62.0 and shn-gateway v0.62.0, an amendment's `infoChanged` marker is derived, and its attached answer is linked to the item the payer asked about (§7b.2).**
  An amendment used to carry the PAS `infoChanged` item extension (`changed`) on
  every item. From shn-sdk v0.62.0, an amendment that `ResumePriorAuth` or
  `BuildConformantClaimUpdateBundleExact` (and its `AtLine` form) builds carries it only on
  an item that differs from the recorded submission (`changed`) or that the submission had
  no item for (`added`); an item re-sent exactly as submitted carries none, and no one
  states the marker. The Deprecated `BuildConformantClaimUpdateBundle` and its `AtLine` form
  still mark every item, and a later SDK release removes them, named in that release's notes. When the payer's pended answer (`ConformantClaimUpdateInputs.Pend`, the resume
  handle's `pendedResponse`) names an item's line with a need the amendment's attached
  answer meets, the Claim gains a `supportingInfo` entry for the answer, that item an
  `informationSequence` pointing at it, and the item `infoChanged` `added`; nothing is
  linked at PAS 2.2, whose `supportingInfo` slice requires a report type no source states.
  A payer that re-evaluates only marked items answers an unmarked amendment with the
  decision it already holds.
- **2026-10-06 — From shn-gateway v0.62.0 and shn-sdk v0.62.0, a decision ExplanationOfBenefit states only what the payer's answer and the request supply (§8.4).**
  The payer gateway's Patient Access
  decision EOB reads every element from the request Claim or the payer's ClaimResponse:
  its item adjudication is the payer's own for the request item that codes the order, and
  the payer's PAS review action is re-expressed value for value in the PDex review action
  extension, the one defined for the EOB adjudication context. It used to write a
  `submitted` `0 USD` amount, a reviewer `Practitioner`, an `Organization/payer` insurer, a
  fixed appeal note and a CARC `50` on a denial; none is written now. The EOB is base FHIR
  R4 and claims no profile. A decision is never refused over this record: where the EOB
  cannot state the decision as the payer wrote it, the decision is relayed exactly and
  recorded without an EOB, and the gateway emits `pa.decision-eob-not-written` naming the
  detail by its position only. From shn-sdk v0.62.0, `shnsdk.BuildPADecisionEOBExact` takes
  these sources: `PADecisionEOBExactParams` holds the payer's and the request's own values
  where `PADecisionEOBParams` holds `Decision`, `AuthNumber`, `ReviewAction` and
  `DenialReasons`. `BuildPADecisionEOB`, `PADecisionEOBParams`, `PADecision` (with
  `PADecisionApproved` and `PADecisionDenied`) and `EOBAppealNote` keep their shn-sdk
  v0.61.1 behaviour, Deprecated, and are removed in shn-sdk v0.63.0.
- **2026-10-06 — From shn-gateway v0.62.0, no gateway declares `pa.pdex@2.1` (§2.3, §8.4, §8.6).**
  The payer gateway's
  Patient Access decision ExplanationOfBenefit carries exactly what the payer stated, as
  base FHIR R4, and the Patient Access CapabilityStatement claims no PDex, so the
  `pa.pdex@2.1` contract line no longer describes anything a gateway does. It leaves the
  gateway's native set and build default (discovery's `bridgedContractVersions` keeps
  naming it until shn-sdk v0.63.0, which drops it); a payer that derives its declaration from its system's versions declares only
  that system's CRD, DTR and PAS lines. **Breaking (configuration):** a gateway whose
  `SHN_CONTRACT_VERSIONS` still names `pa.pdex@2.1` refuses to boot, saying to remove it;
  remove it before upgrading (the set without it boots on earlier releases too).
  shn-sdk v0.62.0 still names `pa.pdex@2.1` in `shnsdk.NativeContractVersions()` and its
  default set, and `shn register` / `shn rotate --contract-versions` still accept it;
  shn-sdk v0.63.0 drops it from both sets and refuses a declared set that names it. Patient Access is not a network leg, so no
  exchange, route or line selection changes. A peer's own PDex publication is still read
  by the connectivity checks; it is not version drift.
- **2026-10-02 — From shn-gateway v0.62.0, a PAS answer is read at its IG line, at the answer's candidate lines (§8.1).**
  A payer's PAS `$submit` or amendment answer is read by the graph rule of its IG line, as
  each line's specification states it: at PAS 2.0.1 every reference the answer makes resolves
  in the Bundle, the request Claim's included (as before); at 2.1.0 the answer need carry only
  its ClaimResponse and what the decision made or changed, so `ClaimResponse.request` must name
  the request Claim, by a reference to a Claim or by an identifier, and no reference need resolve; at 2.2.1
  `ClaimResponse.request` must name the request Claim, a reference to that Claim need not
  resolve, and every other reference must. An answer is read at its candidate lines, in the
  order its FHIR profile is certified at (the routed line, then the lines the answer's claims
  name where they are narrower than every line, then 2.2, 2.1 and 2.0), at the routed line and the lines the gateway has a validator lane
  for (a validator serving several lines judges an answer once, at the first of them): valid
  on any line is valid, and an answer read at a line
  after the first is recorded at that line. So a gateway with a 2.1 validator lane carries any
  answer that names its request Claim, however incomplete for 2.0.1 or 2.2.1, and a rule only
  one line states refuses only where every candidate line carries it. An `$inquire` answer's
  graph is not read at any line (it may name a Claim it does not carry); at 2.2.1 each
  ClaimResponse it carries names its Claim by a reference to a Claim or by an identifier, or gives a Data Absent
  Reason on its `request`. The rule is `answer.shape`, as before: relayed unread at `none` and
  `observe` (recorded at `observe`), refused at `structural` and `strict`. The patient check
  (`patient.answer`) reads an answer at the line its graph rule held on; at 2.1.0 a subject no
  entry resolves binds by the patient its `Patient/<id>` names, and the Bundle need not carry
  the ClaimResponse's patient.
- **2026-10-01 — From shn-gateway v0.61.0, a PAS request is read for another patient everywhere in it, contained resources included (§8.1).**
  At `strict` (`patient.mixed`), a PAS `$submit`, amendment or `$inquire` that carries or names
  another patient anywhere in it (the Bundle's own elements, every entry, every contained
  resource and every element nested in them) is refused `403 inconsistent patient in PAS
  bundle` (`403 inconsistent patient in PAS inquiry` for an inquiry), by the provider's gateway
  before it is routed and by the payer's gateway before the payer's system sees it. A
  `Patient` entry is the request's patient by its id or the member identifier (a `fullUrl`
  alone does not make it so), and a contained one by the member identifier; a `Patient`
  carrying another member's member identifier is another patient, unless it is a Coverage's
  party. A literal reference names the patient whose `Patient/<id>` it names, compared without
  any `/_history/<version>` and under any base. A reference whose identifier is in the member
  system names that member, in any element, beside a literal reference or not. Any other
  reference naming a patient by identifier alone (in `patient`, `subject`, `beneficiary`,
  `for`, `subjectReference` or `patientReference`, or typed `Patient`) carries an identifier of
  the request's patient. A Coverage's party, the parent a dependent's Coverage (an entry of the
  Bundle; a Coverage carried inside another resource has none) names as a contained Patient
  through `subscriber` or `policyHolder`, is not itself read as the
  request's patient (its own identity, member identifier included, is not checked), but what
  it references is; the slot's reference, and an identifier beside it that the party carries,
  name the party. The parent carried as a `Patient` entry of its own is another patient, even
  when the member's Coverage names it: the PAS IG allows that conformant shape, and it is
  refused at `strict` until a later release reads it as a party; carry the parent contained in
  the Coverage instead. Such a request is recorded and carried at `observe` and `structural`,
  and not checked at `none`. Before, a request whose Coverage contained a resource naming
  another member (a `RelatedPerson`, a `Patient`, or a reference by identifier) was carried at
  every level.
  From shn-sdk v0.61.0, a standalone
  `shnsdk.Responder` reads a PAS request the same way and refuses one that carries or names
  another patient anywhere in it: `403 inconsistent patient in PAS bundle` on a `$submit` or an
  amendment, and `403 inconsistent patient in PAS inquiry` on an `$inquire`. The Responder has
  no conformance levels, so it refuses the parent carried as a `Patient` entry of its own too.
  Earlier releases read only the entries' own `patient`, `subject` and `beneficiary` (the last
  entry of each kind), and on an inquiry only each Coverage's `beneficiary`.
- **2026-10-01 — From shn-gateway v0.61.0, a PAS answer carrying a dependent's Coverage is relayed and read (§7a.3).**
  From shn-gateway v0.61.0, the check that a `Claim/$submit` answer (an amendment's included)
  or a `Claim/$inquire` answer names one patient (`patient.answer`) reads a Coverage entry's
  party as part of that Coverage, not as a second patient, at the payer's gateway and the
  provider's. The party is the one `shnsdk.CoverageParty` names (§7a.3): a contained `Patient`
  whose `id` no other resource the Coverage contains has, that the Coverage's `subscriber` or
  `policyHolder` names by the slot's own `reference`, that nothing else in the Coverage
  references, that holds as a contained resource (it contains nothing, and its `identifier`,
  if present, is a list), and where every member the rule reads is spelled exactly (no
  `Reference` in the slot, no `ResourceType`, `Id`, `Contained` or `Identifier` in the party,
  no `ResourceType`, `Subscriber`, `PolicyHolder` or `Contained` beside the Coverage's own). The slot naming it is not read as a reference to
  the patient. Only a Coverage that is itself an entry of the answer has one. The check a provider's gateway applies to the PAS
  request it completes from its system of record (`ORIGINATION_PROFILE=provider-data`) reads
  the party the same way. Before, such an answer was refused at `strict` (`403` at the payer's
  gateway, `502` at the provider's), and below `strict` relayed without a pend or decision
  recorded from it. Unchanged: a contained Patient no slot names, a party also referenced
  elsewhere in the Coverage, a contained Patient whose `id` another contained resource shares,
  one that contains anything, whose `identifier` is not a list or that spells a member the
  rule reads in another case, a parent carried as its own entry, and a Patient contained in a
  Coverage that is not an entry are another patient. On a `Claim/$submit` answer, one whose
  `id` another contained resource shares, or that contains anything, is refused first by the
  answer's graph check (`answer.shape`).
- **2026-10-01 — From shn-gateway v0.61.0 and shn-sdk v0.61.0, a versioned Patient reference names the patient it versions (§5.1, §7b.2a, §8.1).**
  A reference `Patient/<id>/_history/<version>`, relative or absolute, names the patient
  `<id>`; only a trailing `/_history/<version>` is a version, so a base whose path contains
  `/_history/` is part of the reference. From shn-gateway v0.61.0, at every conformance level,
  a PAS `$submit`, amendment or `$inquire` whose `Claim.patient` is versioned is bound to that
  member, and the subjects it is compared with (the order's, Coverage's,
  QuestionnaireResponse's and DiagnosticReport's, and on an inquiry every `patient`,
  `subject`, `beneficiary` and `for`) are read without the version. The involved list (§5.1)
  names another member a versioned reference names, and never names the request's own
  patient again for a versioned reference to it. Before, the version was read as part of the
  member id: a versioned `Claim.patient` named no member the provider's system holds, and
  another member named by a versioned reference was left off the involved list. The member
  is bound by its id; the version is not compared with the `Patient` entry the request
  carries. From shn-sdk v0.61.0, a
  standalone `shnsdk.Responder` binds a PAS `$submit` or amendment the same way. Before, a
  versioned `Claim.patient` was refused `403 inconsistent patient in PAS bundle`, unless every
  subject carried the same version, in which case the member bound was
  `<id>/_history/<version>`. Its `$inquire` reader already read a versioned reference this
  way. The CRD legs' own patient check (`patient.mixed`) is unchanged: it compares the
  version as written.
- **2026-10-01 — From shn-sdk v0.60.0, the PAS builders and `shnsdk.Responder` carry a dependent's Coverage that names the parent as a contained Patient (§7a.3).**
  From shn-sdk v0.60.0, `BuildConformantClaimBundle` and
  `BuildConformantClaimUpdateBundle` (and their `AtLine` forms) accept a Coverage whose
  `subscriber` or `policyHolder` (or both) names the Coverage's party: a contained `Patient`,
  typically a dependent's parent carrying only an MRN, that those slots name by their own
  `reference` (`#<id>`), whose `id` no other contained resource has, and that nothing else in
  the Coverage references. The slots and the contained Patient are carried with the same JSON
  values your record has (the Coverage is re-encoded, compacted and HTML-escaped, as every
  carried record is), and the `beneficiary` still names the request's Patient. The party
  contains nothing and its `identifier`, if present, is a list; a reference it makes, or one
  elsewhere in a slot naming it, to a record the request does not carry is refused, naming the
  element. Other contained resources are carried as your record has them, and the references
  they make are not checked. A Coverage `beneficiary`, `payor` entry, `subscriber` or
  `policyHolder` that carries a member named `reference` in another case (for example both
  `reference` and `Reference`, or `Reference` alone) is now refused, naming the element and the
  member, not resolved: earlier releases read such an element ignoring case, the last member
  winning, and re-pointed it on that reading. A Coverage record that repeats a member name in
  any object, exactly or in another case (for example two `reference` members, or
  `resourceType` and `ResourceType`), or that is not strict JSON, is now refused before
  anything is sent, naming the element and the member: earlier releases read such a record
  keeping the last occurrence, and the network refuses a request that carries one. A member
  named `reference` in another case elsewhere in the Coverage is now read as a reference, so
  one naming a record the request does not carry is refused. A contained resource in the
  Coverage or the Claim whose `id` member is spelled in another case (`Id`) is now refused:
  earlier releases named it by that member. A payer Organization the Coverage or the Claim
  contains is dropped only when its `resourceType` and `id` are spelled exactly and nothing
  else in that resource names it, under a member named `reference` in any case. One spelled
  `ResourceType`, which earlier releases dropped, is now kept and the request refused; one
  another contained resource (the party, say) names is kept, carried in the resource; and one
  named only under a member spelled `Reference`, which earlier releases dropped, is kept and
  the request refused. `shnsdk.CoverageParty` itself requires that the
  party holds as a contained resource and that every member the rule reads is spelled
  exactly, and it answers only for an element of the Coverage's own `contained` list.
  `shnsdk.Responder` answers such a submission or amendment: the PAS response it builds retains
  the Coverage with its party and does not read the party as the patient. Earlier releases
  refused the request (`names someone other than the member it covers`), and a Responder
  refused to build the response. The new `shnsdk.CoverageParty` decides whether a contained
  resource is a Coverage's party. Unchanged: a `subscriber` or `policyHolder` naming a
  `RelatedPerson`, an `Organization` or another Patient record is refused when the
  `beneficiary` names a literal Patient, as before, as is a contained
  Patient that anything else in the Coverage references or whose `id` another contained
  resource shares; a Responder still refuses a response whose Coverage beneficiary, or a
  Patient entry, is not the request's patient.
  A `subscriber` or `policyHolder` is re-pointed to the request's Patient only when it and the
  `beneficiary` name the same Patient by a literal reference (`Patient/<id>`, relative or
  absolute, with or without `/_history/<version>`); when the `beneficiary` names no literal
  Patient (an identifier only, a reference to no `Patient/<id>` such as a `urn:uuid` or a
  contained `#id`, or none), one naming no literal Patient either (an
  `Organization`, a `RelatedPerson`, a contained `#id`, an identifier) was re-pointed by
  earlier releases and is now refused, naming the element. A Smart Gateway reads the party as
  part of the Coverage, and carries and reads the answer to such a request, from shn-gateway
  v0.61.0. An earlier gateway's check of a PAS
  answer reads the contained parent as a second patient: at `strict` it refuses an answer that
  retains the Coverage (as a `shnsdk.Responder`'s answer does), and below `strict` it relays
  the payer's answer as sent but records no pend or decision from it.
- **2026-10-01 — From shn-gateway v0.61.0, under the enrichment opt-in, a request whose patient the provider's system of record names by another id is routed as without the opt-in, where it was refused `422` (§7a.4).**
  From shn-gateway v0.61.0, a provider's gateway that has opted in to enrichment
  (`ENRICH_NATIVE_REQUESTS=true`), and whose system of record names the patient by an id
  other than the request's member id, routes a CDS Hooks request that carries its `patient`
  but no `prefetch.coverage`, and a `$questionnaire-package` request that carries no
  `coverage` parameter, exactly as without the opt-in: by the Coverage read from its system
  of record under that system's own Patient id, only to choose the payer, and checked against
  that id alone (a Coverage naming `Patient/<member id>`, another patient there, is refused
  `502`). Nothing is added to either request: a value from that system would name the
  patient by an id the request does not use. Before, both were refused `422 system of record
  names the patient differently from …`, although the same request without the opt-in was
  routed; the opt-in now never leaves a member with less to route by than the default. A CDS Hooks
  request that also leaves out `patient` is still refused `422` at `strict` and sent without
  it below `strict`, now with the text `system of record names the patient differently from
  context.patientId; supply the patient prefetch in the request` (before, `… supply patient
  and coverage prefetch in the request`).
- **2026-10-01 — From shn-gateway v0.61.0, a dependent's Coverage that names the parent as a contained Patient routes (§7a.4).**
  From shn-gateway v0.61.0, the provider's gateway accepts a dependent's Coverage whose
  `subscriber` or `policyHolder` (or both) references a contained `Patient`, the parent,
  whatever identifiers it carries (for example only an MRN). The contained Patient is a party
  to the coverage, carried byte for byte as part of the Coverage, and binds nothing: the
  Coverage's `beneficiary` must still be the request's patient, and the contained Patient must
  be the Coverage's party as `shnsdk.CoverageParty` decides it (§7a.3): referenced by those two
  slots' own references only, its `id` unique among the Coverage's contained resources,
  containing nothing, its `identifier` a list, and every member the rule reads spelled exactly.
  It is never read
  as the patient when a gateway derives the identity of a member it does not hold. It applies to a Coverage read through the
  request's `fhirServer`, read from the provider's system of record, sent by the EHR in
  `prefetch.coverage`, and to the `$questionnaire-package` coverage. Before, such a Coverage
  was refused (`412` on the `fhirServer` read, `502` from the system of record, `403` at
  `strict` for one the EHR sent). Unchanged: a Coverage whose beneficiary names another
  patient, another Patient carried as a standalone entry, and a contained Patient referenced
  from any other element are refused as before.
- **2026-10-01 — From shn-gateway v0.61.0, a provider gateway carries the Coverage it read through a CRD request's own fhirServer as `prefetch.coverage` (§7a.4).**
  From shn-gateway v0.61.0, when a CDS Hooks request carries no `prefetch.coverage` key, the
  provider's system of record names no patient for the member, and the provider's gateway
  routes the request by the Coverage it read through the request's `fhirServer`, the gateway
  adds that coverage as `prefetch.coverage`: a `searchset` it writes, with one `match` entry
  for each Coverage the payer was chosen by and one `include` entry for the payor
  Organization the payer was chosen by for each (returned by the search, or read by the
  gateway), each resource byte for byte as the provider's FHIR server returned it (any
  reference it holds, an absolute one on that server included, carried as written), under `urn:uuid:` entry
  addresses, `total` the number of Coverages, and none of that server's links, entry
  addresses, Bundle id, meta or `OperationOutcome` entries. The one exception: an included
  payor Organization that a carried Coverage names by an absolute reference on the
  request's `fhirServer` base (the base compared normalised) has that reference, exactly as
  the Coverage writes it, as its `fullUrl`, so the reference resolves; it is already in the
  Coverage's own bytes. This is registered edit E-07
  (`cds-callback-coverage-carry`), made by default: the callback removal (E-01) leaves the
  payer no way to read that Coverage, and a payer that needs it (the Da Vinci reference
  payer answers `400` without one) can now decide. Before, nothing that read returned was
  carried. A payer may therefore receive a gateway-written coverage `searchset`, which it
  recognises by its `urn:uuid:` entries. Unchanged: a coverage key the EHR sends, even `null`,
  is never changed or replaced; with `CDS_FHIR_SERVER_READ=off`, or no `fhirServer`, nothing
  is read or carried and the request is refused `412` as before; a member the system of
  record names is routed by that system and nothing is added without the enrichment opt-in;
  the payor Organization read for a coverage the EHR sent is never carried; a request refused
  while routing carries nothing.
- **2026-10-01 — From shn-gateway v0.60.0, a payer gateway that maps its payer identity carries a CRD request with no Coverage as sent, where it answered `400` (§7a.4).**
  A CDS Hooks request that carries no Coverage at all has no payor for payer backend
  identity mapping to map: its `prefetch`, or `prefetch.coverage`, is absent or `null`, or
  `prefetch.coverage` is a Bundle whose `entry` is absent, `null`, or holds only entries
  whose `resource` is an `OperationOutcome`; and no `"resourceType": "Coverage"` object
  appears anywhere else in the request (another prefetch member, `context`, a nested Bundle,
  a contained resource), the `resourceType` member matched without regard to case in its name
  and its value, and a `prefetch`, `coverage` or `entry` member named in another case counting
  as present. The payer's gateway sends it to the payer's own system as it
  arrived, and that system answers it. Earlier releases refused it `400 payer backend
  identity mapping: inbound Coverage carries no resolvable payor identifier …`. A provider
  gateway sends such a request when it chose the payer by a Coverage it read only to route,
  from its system of record, or through `fhirServer` before shn-gateway v0.61.0 (which
  carries that Coverage). A Coverage whose payor cannot be read,
  or that names another payer, is still refused `400`, and so are a coverage Bundle with any
  other entry and a request whose only Coverage is outside `prefetch.coverage`; a PAS Bundle
  with no Coverage is unchanged. Send `prefetch.coverage`, with a payor that names the
  payer, for the payer to decide on the member's coverage.
- **2026-10-01 — From shn-gateway v0.60.0, the CRD discovery's prefetch templates are the Da Vinci reference payer's (§7a.4).**
  Every service a provider's gateway lists at `/cds-services` advertises
  `Coverage?patient={{context.patientId}}&status=active`,
  `ServiceRequest?patient={{context.patientId}}&status=active,completed`,
  `DeviceRequest?patient={{context.patientId}}&status=active,on-hold,completed`,
  `MedicationRequest?patient={{context.patientId}}&status=active,completed` and
  `QuestionnaireResponse?patient={{context.patientId}}&status=completed` (with
  `Patient/{{context.patientId}}` unchanged): the patient by its bare id, a status filter,
  and no `_include`, which CDS Hooks does not list among the query features a client
  supports. Before, the templates named `Patient/{{context.patientId}}`, had no status
  filter, and asked for `_include=Coverage:payor` and `_include=DeviceRequest:performer`. An
  EHR that fulfils the templates sends only its active coverage and its current and
  completed orders, and a coverage that names its payor Organization only by reference. The
  provider's gateway resolves such a payor, only to route and with nothing added to or
  changed in the request, on the server the reference's id belongs to: through its system of
  record when that system names the patient by `context.patientId` and the request names no
  `fhirServer` or one at the system of record's own FHIR base; otherwise, or when that
  system holds no such Organization, by one read of the Organization through the request's
  own `fhirServer` (with its `fhirAuthorization` token; not with `CDS_FHIR_SERVER_READ=off`,
  nor for a request naming no `fhirServer`). A request whose `fhirServer` is at another base
  is never resolved from the system of record. A refused `fhirServer` read keeps that read's
  status (`412`, or `502` for an answer that is not the Organization asked for) and gives
  its reason after `no payer identifier on member coverage: ` (for example `412 no payer
  identifier on member coverage: fhirServer refused the fhirAuthorization token`). When
  nothing can read the payor, the request is refused `422` with the remedy that resolves
  that reference: for `Organization/<id>`, `no payer identifier on member coverage:
  Coverage.payor is a reference to an Organization the gateway could not read; send the
  payor Organization with the coverage, or a payor identifier`; for an absolute reference
  that a Bundle entry's `fullUrl` can be (no `/_history/`, query, fragment or dot segment),
  `no payer identifier on member coverage: Coverage.payor is a reference to an Organization
  the gateway could not resolve; send the payor Organization as a Bundle entry whose fullUrl
  is that reference, or a payor identifier`; for any other reference to an Organization
  (versioned, with a fragment, a leading slash or a dot segment, never read), `no payer
  identifier on member coverage: Coverage.payor is a reference to an Organization the
  gateway does not read; send a payor identifier with the coverage`; and, from
  shn-gateway v0.61.0, for a `urn:uuid:` or `urn:oid:` reference, `no payer identifier on
  member coverage: Coverage.payor is a urn reference no Bundle entry's fullUrl matches; send
  the payor Organization as a Bundle entry whose fullUrl is that reference, or a payor
  identifier`. A payor of another kind that nothing resolves (a `RelatedPerson`, a
  `Patient`) keeps the bare `422 no payer identifier on member coverage`. From v0.61.0 a
  payor reference that resolved to a resource
  naming no payer identifier is refused with its reason (`the payor Organization carries no
  identifier with both a system and a value, such as a NAIC code or payer id`, or
  `Coverage.payor references a resource that is not an Organization`); v0.60.0 answers the
  bare text. Before shn-gateway v1.9.0, two different Organizations named by
  reference alone and left for the `fhirServer` read are `422 no payer identifier on member
  coverage: the request's coverages name more than one payor Organization by reference
  alone`; from v1.9.0 up to five are read, and more are `422 no payer identifier on member
  coverage: the request's coverages name more payor Organizations by reference alone than
  this gateway reads for one request (5)`. Under
  the old templates `_include=Coverage:payor` brought the Organization with the coverage, so
  such a request was routed with no read. Now it is routed only when the system of record
  resolves the payor as above or the `fhirServer` read succeeds, and is otherwise refused
  with the reason: for example a member the system of record does not hold, or holds without
  the Organization, and no `fhirServer` (`422`); `CDS_FHIR_SERVER_READ=off` (`422`); or a
  token that does not allow the Organization read (`412`). An EHR that sends a payor
  identifier is routed as before and avoids all of these, and so is one that sends the payor
  Organization with the coverage where its reference resolves: as another prefetch value
  for `Organization/<id>`, or as an entry of a Bundle the request carries whose `fullUrl` is
  the absolute reference. An Organization sent as another prefetch value does not resolve any
  other form of reference. The gateway's own search of its participant's system of record for the same
  values (the opt-in fill) uses the same status filter and keeps the two includes, since the
  payer cannot fetch those records itself. The coverage it chooses the payer by, for a
  request that carries none without the opt-in and for a CRD request the gateway originates
  itself, comes from a search of every Coverage: the active ones, or, when none is active,
  the others if they name one payer, so a cancelled coverage naming another payer no longer
  makes routing ambiguous. With the opt-in, a request that carries none is routed on the
  filled search when that finds a Coverage, chosen the same way, and otherwise (none found,
  or a search the system of record cannot answer) on the search of every Coverage; either
  way a member never has less to route by than without the opt-in (before shn-gateway v0.61.0,
  except when the system of record names the patient by another id); a prefetch value the
  opt-in cannot fill is decided by `strict`, and one with no active
  coverage is routed as without it, carrying `null` coverage. An originated request carries
  that coverage, and its
  questionnaire and PAS legs, and the inquiry about a pended PAS submission, name the same
  one. A `$questionnaire-package` request whose `coverage` parameter names its payor
  Organization only by reference, with no such Organization in the request, has it read from
  the provider's system of record when that system names the patient by the request's member
  id, only to route; otherwise (a system that cannot name the patient counts as one that
  does not hold it) it is refused with the same `422`. Only `Organization/<id>` is read
  there; a reference written any other way is refused with the remedy that resolves it, as
  on CDS Hooks: an absolute one naming the Organization as an entry of a Bundle parameter
  whose `fullUrl` is that reference, or a payor identifier; a versioned one, or one with a
  fragment, a leading slash or a dot segment, a payor identifier only. Before, a request the
  gateway edited (under the enrichment opt-in, its Patient appended) had its payor
  reference read from the system of record however it was written; a reference written any
  way but `Organization/<id>` (versioned, with a fragment or a query, for example) is now
  refused there too, as it already was without the opt-in.
- **2026-09-30 — From shn-gateway v0.60.0, a PAS Bundle's payor reference resolves by `fullUrl`, and the `no payer identifier` refusal says why.**
  On `Claim/$submit` and `Claim/$inquire`, your provider gateway reads the Coverage's
  `payor` reference among the Bundle's entries: an absolute reference (a URL, or a
  `urn:uuid`) names the entry whose `fullUrl` equals it, and a relative
  `Organization/<id>` the entry with that type and id, whatever its `fullUrl`. Before,
  only the relative form resolved. A reference several entries answer routes when they
  all name the same payer identifier, as a repeated payor Organization did before; when
  they name different payers, or one names none, it is refused, where before the first
  was taken when it named a payer. One no entry answers is refused as before: the payor
  Organization must be an entry of the Bundle.
  The `422 no payer identifier on member coverage` now adds which part failed after a
  colon, such as `Coverage.payor is an absolute reference that is no entry's fullUrl`, or
  a payor Organization with no identifier carrying both a system and a value.
- **2026-09-30 — From shn-gateway v0.60.0, a provider gateway reads a CRD request's Coverage through its own fhirServer by default, only to route; `CDS_FHIR_SERVER_READ=off` turns it off (§7a.4).**
  A CDS Hooks request with no `prefetch.coverage`, for a member the provider's system of
  record does not hold, has its Coverage searched through the `fhirServer` it names
  (the provider's own FHIR server, with its `fhirAuthorization` token), and a payor
  Organization the Coverage names only by reference read there once more, instead of being
  refused. The reads only choose the payer: nothing they return is carried, and `fhirServer`
  and `fhirAuthorization` are still removed. (From shn-gateway v0.61.0 the records the payer
  was chosen by are carried; see that entry.) `CDS_FHIR_SERVER_READ` is `private` by default
  (an `https` server in the provider's own network, on any port at a private address, or on
  the internet, on port 443 at a public address; never a loopback, link-local, metadata or
  reserved address), `public` (port 443 at a public address only; a gateway SHN hosts runs
  this) or `off`.
- **2026-09-30 — From shn-gateway v0.60.0, a CRD request with no coverage to route by is a `412`, not a `422` (§7a.4).**
  A provider gateway that cannot obtain a coverage to route a CDS Hooks request by (none in
  the request or its system of record, none read through `fhirServer`, or the read off)
  answers CDS Hooks' `412`, the service could not obtain the data it needs, with a reason
  that begins `no coverage in request or system of record` or `no coverage to route by:`. A
  Coverage about another patient and an answer that is not the payor Organization stay `502`;
  routing ambiguity stays `422`; DTR and PAS are unchanged.
- **2026-09-30 — From shn-gateway v0.60.0, an Authorization Framework that does not answer is a `503`, not a `502 authorization failed` (§6.1b).**
  When `POST {authz}/authorize` gets no response (refused, reset or closed, or none within
  the client timeout), or a `503` or `504` from whatever is in front of the Framework, the
  request leg is `unreachable` and your caller gets your gateway's own `503`: `the
  authorization service could not be reached, so this leg was not sent to the payer`. On a
  Da Vinci ingress call nothing reached the payer, so resending is safe. When the first
  attempt failed before the request was written, the call is tried once more with a fresh
  holder assertion. A `403` denial, and any other answer from the Framework or one that
  cannot be read, are answered as before, and never retried.
- **2026-09-30 — From shn-sdk v0.60.0, `shn register` and `shn rotate` declare your gateway's contract versions, and `shn rotate` keeps the set you declared (§2.4).**
  Both commands take `--contract-versions` (for example `pa.crd@2.2,pa.dtr@2.2,pa.pas@2.2,pa.pdex@2.1`),
  the set your Smart Gateway declares; a blank list, a token the CLI cannot build, a token
  listed twice and a second use are refused. Without it, `shn register` declares its
  build's default, as before, and `shn rotate` re-declares the set the registrar holds for
  you now, read from its `/holders` feed, where it used to declare the build's default: a
  set other than the default is kept, and an entry that declares none stays that way.
  `shn rotate` refuses, sending nothing and keeping your keys, when it cannot read that
  set. Every run prints the set it sends.

- **2026-09-30 — From shn-gateway v0.59.0, a payer's gateway answers for a system slower than its deadline (§6.3).**
  A payer's gateway waits for its payer's own system at most its deadline
  (`PAYER_DAVINCI_BACKEND_TIMEOUT`, 25 s by default, counted from the leg's arrival),
  under the requester's 30 s leg budget. A system slower than that is answered to the
  requester as the gateway's own framed `504`, saying whether the payer's system
  received the request and may have acted on it, while the requester is still waiting;
  before, the requester's own leg timeout ran out first. A payer system that answered
  between that deadline and the requester's budget got through before and now gets the
  `504`; its gateway can raise the deadline to at most 28 s. If the gateway's own work
  before the call used the whole deadline, it does not ask its system and answers a
  `504` saying the payer's system did not receive the request.
- **2026-09-29 — From shn-gateway v0.58.0, one id finds every record of an exchange (§6.1a).**
  Each SHN gateway writes one access line per exchange it answers, with the leg's id,
  the caller's trace value, the outcome and who refused on which network rule, and,
  on the payer's side, how the payer's own system answered. A payer's gateway sends
  the leg's id to the payer's own system in `X-Correlation-Id`. The Hub's audit
  record is unchanged: the lines carry the hashes it records.
- **2026-09-27 — From shn-gateway v0.57.0, the supplemental report on an amendment a provider's gateway builds keeps the system of record's bytes (§7b.2).**
  The report is read exactly as the provider's system holds it, and the only
  change to its content is registered edit E-06: its `subject.reference` is
  re-pointed to the member's network patient when it names the Patient that
  system holds the member under. Earlier releases replaced the whole
  `subject`, whatever patient it named. The SDK's update builder still gives
  the report its bundle-local id, drops its `meta.profile` and re-encodes it in
  the bundle. A report with no `subject.reference`, naming another subject, or
  carrying a signature that covers it when the re-point would change it is now refused
  (`422`), and an unreadable one (`502`), before the amendment is sent; a report the
  system already names by the member id is carried as held, signed or not.

- **2026-09-27 — From shn-gateway v0.57.0, a gateway's refusal of a request frame is framed (§6.2, §8.6).**
  A refusal a recipient gateway writes about a request frame after the leg is
  authenticated (a contract line it cannot build or validate, a contract-line
  claim on a version-neutral leg, a frame that does not decode, an operation
  header on a leg that defines none) is framed as its answer with `200` to the
  Hub, like a leg handler's refusal. The requester now reads the gateway's
  status and reason. Earlier releases wrote these refusals bare, and the
  requester saw the Hub's failed forward. The no-validator-lane reason for a
  request frame no longer ends in an internal requirement reference in
  parentheses; a gateway's other refusals for a missing validator lane still do.

- **2026-09-27 — From shn-gateway v0.57.0, a payer's CDS Hooks answer reaches the EHR with the payer's media type (§6.2).**
  A payer's gateway frames every success answer it relays (CDS Hooks,
  questionnaire package, PAS) with the media type the payer's system stated,
  and the provider's CRD ingress writes that type to the EHR, for example the
  reference payer's `text/json;charset=UTF-8`. Earlier releases framed every
  success as `application/fhir+json`, and the CRD ingress always wrote
  `application/json`. The provider's DTR and PAS ingress still write
  `application/fhir+json`. A CDS Hooks answer framed
  `application/fhir+json` (as every earlier payer gateway frames it), stating
  no type, or stating one that does not parse as a media type is still written
  as `application/json`.

- **2026-09-27 — From shn-gateway v0.57.0, an empty application error body reaches the requester empty (§6.2).**
  When a participant's system answers a leg non-2xx with an empty body, the
  requester now receives that status with an empty body and the media type the
  system stated, or none, where earlier releases substituted
  `{"error":"<leg>: recipient answered <status> with no error detail"}`. A
  requester that negotiated no frame still sees the Hub's failed forward, as
  before; the gateway's own refusals keep their `{"error": …}` body.

- **2026-09-27 — From shn-sdk v0.59.0, `shnsdk.Responder` frames its refusals once a leg is open (§6.3).**
  A payer that answers with this SDK's `Responder` now follows the §6.3 rule
  for its own refusals of a request it has authenticated and decrypted: each
  is its answer, sealed into the response leg with `200` to the Hub, its status
  and reason inside, to a requester that decodes frames. That covers a request
  frame it cannot decode (`400`) and the attestation check on a PAS submit or
  update (`403`, naming the item); the attestation refusal is byte for byte the
  one a payer gateway frames. Earlier releases wrote both bare, so the
  requester saw the Hub's failed forward and never the reason. Its refusals
  before the leg is authenticated and decrypted, and a response leg it cannot
  build, stay bare; a requester that does not decode frames receives the same
  bare answer as before.

- **2026-09-27 — From shn-sdk v0.59.0, the PAS claim builders name only the payer you supply (§7a, §7b).**
  `BuildConformantClaimBundle` and `BuildConformantClaimUpdateBundle` (and their `AtLine`
  forms) require `Insurer`, your own Organization record for the payer your member's
  Coverage names, on every call. It rides the Bundle as its own entry, as you supplied
  it, less any `meta.profile` (a record that carries `meta` is re-encoded to remove it,
  its top-level members then in name order), and `Claim.insurer` and `Coverage.payor` both name it; a
  call without it, or with a record that does not carry the `Payer` identity the leg is
  routed on, is refused. This is a breaking change: earlier releases, unless
  `PayerOrgEntry` was set, named a payer Organization the SDK made up (a contained
  `cms-payer` Organization, or a `Claim.insurer` reference to an `Organization/payer` the
  request did not carry). A Coverage that contains an Organization under an id other than
  the payer entry's, which nothing in it references, is now refused; earlier releases
  dropped such a record silently when its id was `cms-payer`. `PayerOrgEntry` and
  `ContainedInsurer` are deprecated and have no effect, and every amendment now carries,
  as it did with `PayerOrgEntry` set, a prior Claim entry the SDK synthesizes: a
  restatement carrying the original submission's correlation identifier, not your original
  Claim (its `created` is the amendment's time, and its type and priority are the
  SDK's own). With `AbsoluteRefs`, an entry none of whose references changes keeps its
  JSON content, key order and number spelling.

- **2026-09-27 — From shn-sdk v0.59.0, the deprecated CRD request builders refuse (§7a).**
  `BuildConformantOrderSelectRequest` and `BuildConformantOrderDispatchRequest` take
  a patient id and no `Patient` record, so the only request they could build carried a
  Patient they made up (an id-only `Patient`), with a placeholder `fhirServer` and user on
  `order-select`, and a Coverage with its payor rewritten beside a payer `Organization` of
  their own on `order-dispatch`. They now build nothing and return an error naming
  `BuildCRDRequest`, whatever their inputs; their signatures are unchanged, and a later
  release removes them. Build a CRD request with `BuildCRDRequest` from your own
  `Patient` and Coverage search result: it carries each exactly and names no FHIR server.

- **2026-09-27 — From shn-gateway v0.56.0, a provider's gateway resends an amendment it builds once after a payer's `409` (§7b.2).**
  When a provider's gateway builds a PAS amendment for its participant and the
  payer answers `409` (a version conflict: its store refused the amendment
  because it was resolving the same claim, and kept nothing), the gateway builds
  and sends the amendment once more under a new correlation identifier and
  relays the payer's answer to that one; a second `409` is relayed as it came.
  Both attempts are separate legs with their own audit records, linked by the
  gateway's `leg.resent` observer event. An amendment the participant sends
  through its gateway's Da Vinci ingress is relayed as before: its `409`
  reaches the participant, who decides whether to resend.

- **2026-09-26 — From shn-gateway v0.56.0, a provider's gateway checks a CDS Hooks answer on a leg it originates (§8.1).**
  A provider's gateway now checks the payer's CDS Hooks answer on a CRD leg it
  originates itself against the CDS Hooks response rules, at its own
  conformance level, as it already did for an answer it relays and as the
  payer's gateway does for its own system's answer: `none` does not check,
  `observe` records, `structural` refuses a broken structure and records the
  rest, `strict` refuses any broken required rule (`502`). A provider at
  `structural` or `strict` paired with a payer whose answers break a required
  rule now sees that refusal on its own originated legs too.

- **2026-09-25 — Which payer answers a provider's gateway validates (§8.1).**
  The validation that arrives in shn-gateway v0.55.0 covers the payer's answers
  on the legs the gateway originates itself: the DTR `$questionnaire-package`
  and `$next-question` answers and the PAS ClaimResponse answer to a submit or
  update. No release validates `$inquire` answers at the gateway's level, or
  the answers it relays to PAS and questionnaire requests its participant's own
  system sent through its Da Vinci ingress. A CDS Hooks answer is still checked
  against the CDS Hooks response rules, by the payer's gateway and by a
  provider's gateway that relays it, but not by a provider's gateway on a leg it
  originated, which reads the payer's coverage information from it. The earlier
  wording could be read more widely; the behavior is unchanged.
- **2026-09-25 — An exchange is recorded under every patient it involves (§4.1, §5.1).**
  An envelope may carry `involved`: the other patients the leg involves, each as
  its own token for the leg, requested from `/authorize` with an `involvement`.
  The Hub records the exchange under each of them as well as the leg token's
  patient, so an exchange about several patients reaches each patient's record.
  It is recording only; a leg without `involved` is routed and recorded as
  before, and recipients ignore it. The Hub refuses a request whose `involved`
  it cannot read or verify (400); on an answer it drops such entries and
  delivers the answer. Send `involved` only when the discovery descriptor's new
  `hubAccepts` lists it.

- **2026-09-25 — From shn-gateway v0.55.0, a provider's gateway validates a payer's answers (§8.1).**
  The DTR `$questionnaire-package` and `$next-question` answers and the PAS
  ClaimResponse answers a provider's gateway receives are validated at its
  conformance level for every payer, on every origination lane; before, a
  gateway on the `provider-data` or `demo` lane validated no payer's answers.
  Each answer is judged against the IG lines the gateway supports, starting at
  the line the leg was sent at, and refused only when it conforms to none; the
  conformance finding records that line (`declaredLine`) and each line tried
  (`lines`). At `strict` a check that cannot run refuses a partner payer's
  answer. Only the answers of SHN's reference payers (payer identities `00001`,
  `00300` and `00301`, and the two bridging-demo payers that front `00001`) on
  those two lanes are left unvalidated.
- **2026-09-25 — Conformance enforcement adds `structural` (§8.1).**
  `CONFORMANCE_ENFORCEMENT` is `none`, `observe`, `structural` or `strict`. `structural`
  runs every check, refuses a message whose structure is broken, with the status
  and body `strict` uses, and records every other defect as `observe` does; a
  validator that cannot run is recorded. The default when the value is unset is
  still `observe`. A gateway now sends a `Parameters` resource to its validator
  inside the operation's `resource` parameter, so the validator reads it; a
  validator that answers that it was given no resource is treated as unavailable
  at every level. Ships in shn-gateway v0.54.0.
- **2026-09-25 — Native requests carried as sent unless the provider opts in (§7a.4).**
  From Smart Gateway v0.54.0, a provider's gateway adds nothing to a CDS Hooks or
  `$questionnaire-package` request its EHR sends, apart from removing the callback. The
  prefetch, Coverage and Patient edits run only when the provider's gateway sets
  `ENRICH_NATIVE_REQUESTS=true`. A Coverage a request leaves out is still read from the
  provider's system of record to choose the payer, and is not added. Send every prefetch
  value the payer should see, or opt in.
- **2026-09-24 — Members and the payer's patient.** On the CRD, DTR, PAS and
  inquiry legs, a member a system of record does not hold is carried unless the
  gateway sets `REQUIRE_KNOWN_MEMBERS=true`; eligibility, federated query and
  patient-authored DTR still refuse it (`400 unknown member`). On the CRD, DTR,
  PAS and inquiry legs a payer gateway identifies the patient the request names
  by its own system and no longer compares it with the token's patient; the
  receiving gateway on eligibility, federated query and patient-authored DTR
  keeps that comparison. Everything a payer gateway keeps about an exchange (the
  pended authorization, the decision ExplanationOfBenefit, the correlation and
  an inquiry's decision) is filed under its own identification of the member,
  never under the token's patient, and it emits `subject.binding-differs` when
  the two differ. Ships in shn-gateway v0.53.0.
- **2026-09-24 — The requester sees what happened behind the Hub (§6.1,
  §6.1b outcomes).** A Smart Gateway no longer reports every failure behind the
  Hub as `502 hub routing failed`. The Hub's own refusal reaches the caller with
  the Hub's status and reason (`hub refused the exchange: …`); an Authorization
  Framework denial is a `403`; a leg the recipient was reached for, whose answer
  was lost, says so and that the recipient may have acted on the request. The
  Hub marks errors after the forward with `X-SHN-Delivered` and names the
  recipient's own status on a failed forward; every Hub error carries the
  marker, `no` when nothing was forwarded. `hub routing failed` now means only
  that your gateway could not reach the Hub. A Hub `4xx` other than `409` is a
  `502` to the caller. A responding gateway's own
  failure after the leg is authenticated (its participant's system unreachable
  or silent, a system-of-record read that failed, a validator it cannot reach)
  is framed as its answer with `200` to the Hub, like its `4xx` refusals (§8,
  "Mechanical vs. application status"), so the requester reads that gateway's
  status and message; it is an `answered` leg. On a PAS submit or update, any
  refusal the payer gateway makes after its payer's system answered says so, so
  the requester checks before resending. Ships in shn-gateway v0.54.0.
- **2026-09-24 — A payer gateway's pend ledger records and never gates (§7b.2).** A
  Smart Gateway serving a payer sends every PAS amendment to its payer's system and
  relays the answer, whatever its own ledger holds for the authorization. Earlier it
  refused an amendment itself with `409` when it held no pend for the prior claim, had
  already recorded a decision, or had another amendment in progress. A payer's own
  `409` (a version conflict while it resolves the same claim) is relayed as its answer,
  where the gateway used to re-send the amendment once. A record the gateway cannot
  write after the payer answered no longer withholds the answer. A re-pend never reopens
  an amendment still with the payer. Ships in shn-gateway v0.54.0.
- **2026-09-24 — The Hub spends an envelope, never a `correlationId` (§5.1,
  §6.1a).** The Hub's replay guard now keys the pair its token binds — the
  `correlationId` and the ciphertext's hash — so only a byte-identical envelope
  is refused (`409`). A retry sealed afresh is routed under the same
  `correlationId` or a new one; before this change any reuse of a
  `correlationId` within two hours was refused. At an SHN gateway's Da Vinci
  ingress the caller's `X-Correlation-Id` is a trace value only: each call's leg
  is sent under a freshly minted id, except a PAS `$submit`'s, which is sent under the
  Claim's `urn:shn:correlation` identifier when it carries one, else under the
  caller's `X-Correlation-Id` when that value is one of the Claim's own identifiers;
  and every answer also carries `X-SHN-Leg-Id`. A payer gateway keys a PAS
  submit's authorization on the Claim's correlation, as before.
- **2026-09-24 — Conformance enforcement has three levels (§8.1).**
  `CONFORMANCE_ENFORCEMENT` is `none`, `observe` or `strict`. `none` now runs no
  payload conformance check and records no finding; `observe`, the new level and
  now the default when the value is unset, runs every check, records each defect
  as a finding and carries the message as sent, apart from the gateway's
  registered edits (§7a.4); `strict`'s conformance refusals are unchanged. An
  answer a gateway cannot read is now refused only at `strict`. Authentication,
  authority, consent, the patient binding, routing, replay, a repeated member
  name, the contract line stamped on an answer's frame and the check of a payload
  a gateway translated between IG lines refuse at every level. Ships in
  shn-gateway v0.53.0.
- **2026-09-21 — The Smart Gateway names a Hub leg that timed out (§6.1b outcome
  table).** An originating gateway whose Hub leg produced no answer within its
  HTTP client's timeout (30 seconds in the published gateway) collapsed the
  timeout into the generic `502 hub routing failed`, indistinguishable from a
  Hub that could not be reached, so the only way to learn the cause was the
  Hub's own log. The requester now reads `504` with `error` set to `no answer
  on the hub leg within 30s (hub leg timeout)`, the number taken from the
  client's own timeout, applied by the gateway as its own deadline on the leg
  (`hub leg timed out`, no number, when the caller's own request deadline
  ended the wait first; a connection that gives up before the Hub is reached
  is not called a timeout and stays the `502`), and the
  gateway logs one line with the leg, the counterpart and the correlation id.
  The leg outcome stays `unreachable`; every other Hub-leg transport fault is
  still `502 hub routing failed`. Ships in shn-gateway v0.52.0.
- **2026-09-21 — `RunPriorAuth` is made under the payer the caller's Coverage
  names.** The prior-authorization loop read the payer identity for its
  questionnaire request and its claim from a constant (the CMS test identity):
  the DTR leg sent a Coverage built under that identity in place of the
  caller's, and the claim's insurer check compared against it, so a payer that
  maps payer identity at its edge refused the questionnaire request of every
  caller whose Coverage names another payer, after the CRD leg had passed with
  the caller's own record. The loop now reads the payer identity from the
  caller's Coverage search result (`ParseCoveragePayer`), sends that result's
  first Coverage on the DTR leg (id-stamped as before) together with the payor
  Organization it names as a `referenced` parameter, and checks the claim's
  insurer against that identity. `QuestionnairePackageInputs` gains
  `Referenced` (records the payer needs to resolve references in the coverages
  or orders, embedded exactly). A payor reference the payer cannot resolve
  from those records (an absolute reference, say) is refused before any leg,
  naming the reference. `shn doctor` and `shn priorauth` supply the caller's
  records already and take the fix as is. Ships in sdk v0.53.0.
- **2026-09-20 — The Smart Gateway no longer answers the older questionnaire
  request (§6.3 receiver obligation).** A payer gateway refuses a
  `dtr-questionnaire-fetch` request that names no operation with `400
  questionnaire request names no operation: …`, framed as its answer, before
  its payer's system sees it; it no longer rebuilds a `$questionnaire-package`
  request from the `canonical`/`coverage`/`order` envelope (a rebuild carried
  only those and lost every other parameter, including `referenced` and
  `context`). A `questionnaire-package` or `next-question` operation's own
  input is sent to the payer's system exactly, as before. Every routable
  gateway payer declares `"v1op"`. A requester that reads the payer's
  `requestFrames` from the `/holders` feed sends the framed operation:
  `RunPriorAuth` does, given `Payer.RequestFrames`; `shn doctor`, `shn
  priorauth` and the sample participant do from sdk v0.52.0, while the
  published `shn` CLI before it (sdk v0.51.1) did not read the payer's
  `requestFrames` and sent the older request. This refusal therefore ships in
  shn-gateway v0.49.0, the gateway release that follows sdk v0.52.0.
  `shnsdk.Responder` still
  answers the older request.
- **2026-09-20 — The `shn` CLI and the sample participant carry the payer's
  declared request frames (§6.3).** `shn doctor` and `shn priorauth` build
  their view of a payer from its `/holders` row and now carry that row's
  `messageFrames` and `requestFrames`, so their questionnaire request is sent
  as the framed `questionnaire-package` operation to a payer declaring
  `"v1op"`; the published CLI before this (sdk v0.51.1) did not read the
  payer's `requestFrames` and sent the older questionnaire request. Callers of
  `RunPriorAuth` pass `Payer.RequestFrames` from the payer's `/holders` row
  the same way. The sample participant reads the row when given the feed URL
  and refuses a prior-authorization run, before anything is sent, against a
  payer that does not declare `"v1op"`. A payer gateway that refuses the older
  questionnaire request arrives with shn-gateway v0.49.0, the gateway release
  that follows sdk v0.52.0; every routable gateway payer already declares `"v1op"`.
- **2026-09-20 — A recipient gateway's refusal of its own participant's answer
  travels framed (§8, "Mechanical vs. application status").** After the payer's
  system has answered, a `4xx` its gateway writes about that answer — a PAS
  response whose patient linkage is inconsistent or that names another patient
  (`403`), a questionnaire package carrying a subject (`403`), an answer that
  repeats a member name (`403`), an answer that fails validation at `strict`
  (`422`) — is framed as the gateway's answer with `200` to the Hub, so the
  requester reads that status and reason instead of `502 hub routing failed`.
  A `5xx` about the answer and a response-leg build failure stay bare, as before.
- **2026-09-17 — SDK: CRD card builders retired, card and evidence readers corrected,
  decision EOBs state the payer's own reason.** `BuildCards` / `BuildCardsAtLine` now
  build nothing and return `ErrBuildCardsReplaced`: a CRD answer returns the requested
  order with its coverage information, and a `CardCoverage` names no order, Coverage,
  assertion date or `coverage-assertion-id`; build answers with `BuildCRDResponse`.
  `ParseCards` and `ParseCRDResponse` read a card's `extension` object as coverage only
  when it has the shape earlier SDK card builders wrote (a `covered` value and only
  `covered`, `paNeeded`, `questionnaires`, `satisfiedPaId`); any other card extension
  object is the card author's own, so the coverage the answer states elsewhere is read
  (earlier, a payer's own card extension object hid it). `ExtractCDexEvidence` returns
  the records' last `DiagnosticReport` with the `Provenance` whose target names that
  report (`DiagnosticReport/<id>` or the report entry's `fullUrl`), and refuses records
  with no such `Provenance`; earlier it returned the last `Provenance` whatever it
  attributed. `PADecisionEOBParams` gains `ReviewAction` (`PASReviewAction`: the payer's
  X12 306 decision code and X12 886 reasons) and `DenialReasons` (the payer's CARC or
  RARC codes). With either set (an empty `DenialReasons` included), a denied EOB carries
  a `denialreason` adjudication only for each code the payer supplied, and carries the
  decision as the PDex `reviewAction` extension on the amount adjudication (`submitted`,
  0 USD, as approvals use): the payer's review action, or `A3` Not Certified when none
  is given. A review action that contradicts the decision (`A1` or `A6` on a denial, `A3`
  on an approval) is refused; `A2` is carried on either. With neither set, a denied EOB keeps the fixed CARC 50 `denialreason`
  (deprecated, removed in a later release). `PriorAuthResult` gains `ProcessNotes` (the
  payer's notes with their types, on approvals and denials), `ReviewAction` and
  `DenialReasons`; new constants `X12ReviewDecisionSystem`,
  `X12ReviewDecisionReasonSystem`, `CARCSystem`, `RARCSystem`.

- **2026-09-17 — What the network changes in a CRD or DTR message (§7a.4).** New
  section listing the four edits a Smart Gateway (v0.44.0) makes to a CDS Hooks or
  `$questionnaire-package` message, and nothing else: callback removed, prefetch obtained,
  coverage obtained, payer identity mapping. Also: signatures inside the payload travel
  untouched and transport signatures are not carried; the payer's service is chosen by
  hook and a hook it does not offer is refused with the offered hooks; answer bodies are
  relayed exactly; the member id limitation and the patient naming of gateway-originated
  requests; and the framed questionnaire requirement for self-registered payers.

- **2026-09-17 — Framed DTR operations are declared (§6.3).**
  `SupportedRequestFrames()` now returns `["v1","v1op"]`, so every registration
  built with this SDK declares that it accepts framed DTR operations; the
  network declares it for its reference participants, and for hosted gateways
  whose pinned release serves them (v0.44.0 or later). `RunPriorAuth` therefore
  sends a framed `questionnaire-package` operation to a payer whose registry
  entry lists `"v1op"` (pass the entry's `requestFrames` in
  `Payer.RequestFrames`); a `Payer` without it still receives the older
  questionnaire request. A self-registered payer keeps the frames it declared:
  one built on an earlier SDK must rebuild on this version (v0.50.1) and run
  `shn rotate` to receive framed DTR operations. `shn register` and `shn rotate`
  take `--request-frames` (for example `--request-frames v1` for a Smart Gateway
  older than v0.44.0); unsupported tokens are refused. A `PUT /register/{id}`
  that keeps both keys (a re-declaration) is audited as `redeclared` instead of
  `rotated` (§2.4, §2.5).

- **2026-09-16 — PAS: profiled pended Task, inquiry and continuation (§7b).** New:
  `BuildPendedTasks` and `BuildPendedClaimResponseAtLine` (the PAS `profile-task` at
  each line, from the payer's facts only), `ParsePendedResponseDetail` (needs per
  request line; values in a form the line does not define are reported, never
  converted), `BuildPASInquiryBundle`, `PriorAuthContinuation` /
  `NewPriorAuthContinuation`, `PriorAuthResume.Continuation`, `Identity.Inquire`,
  `RunPriorAuthWith` / `ResumePriorAuthWith` with `WithWait` and
  `WithInquiryRecords`, `InquiryAdjudicator`, and `ResponderConfig.PublicBaseURL`.
  The submit and update builders write one item trace number per item, and
  `shnsdk.Responder` echoes it on its answers. Behavior changes:
  `shnsdk.Responder` answers an amendment its `Adjudicator` pends again or denies
  with that decision (it used to answer `422 amendment still insufficient`); a
  pended decision must carry `PendedItems` and the Task facts (`500` otherwise);
  `PASDecision.NeededItems` alone is refused; `BuildPendedResponse` /
  `BuildPendedResponseAtLine` return `ErrPendedResponseNeedsTaskFacts`. The
  Responder frames each answer with its own media type (`application/json` for a
  CDS Hooks answer, `application/fhir+json` for FHIR); an `Adjudicator` error that is
  an `*AppAnswerError` is relayed with its status, exact body and media type (no
  `Content-Type` when it names none). `PASDecision.PendedItems`, `TaskIdentifier`,
  `TaskStatus`, `TaskRequester`, `TaskOwner` and `PayerURL` are new; `NeededItems` is
  deprecated. The inquiry leg needs Smart Gateway v0.45.0 or later; framed DTR
  operations need Smart Gateway v0.44.0 or later.

- **2026-09-16 — CRD: coverage information as a system action; request and response
  builders; response certifier (§7a).** `shnsdk.Responder` now answers a CRD request
  the way Da Vinci CRD defines it: `cards: []` and one `update` system action returning
  the requested order (its own bytes plus the coverage-information extension: covered,
  `pa-needed`, and for a prior authorization with a questionnaire, `doc-needed`
  `clinical` and the questionnaire), with a fresh `coverage-assertion-id`. An
  `Adjudicator` that also implements `CoverageAssertionRecorder` receives each
  assertion after its answer is sent. New: `BuildCRDResponse`, `ParseCRDResponse`
  (coverage information from system actions, from card suggestions, and from the card
  extension object earlier SDK versions wrote; every value exactly as sent, unknown
  sub-extensions included), `BuildCRDRequest`, `CheckCDSHooksResponse` /
  `CDSHooksRules`, and `ParseCoveragePayer`. `ParsePayerIdentifier` and
  `ParseCoverageBeneficiary` also accept a Bundle of Coverages when every Coverage names
  the same payer (respectively beneficiary). `RunPriorAuth` reads the CRD answer with
  `ParseCRDResponse`, so it understands both answer shapes. Deprecated:
  `BuildCards` / `BuildCardsAtLine` (output unchanged in shn-sdk v0.50.0; from v0.50.1
  they build nothing and return `ErrBuildCardsReplaced`), `ParseCards` (now a wrapper that keeps its
  earlier result for the card extension object and otherwise returns the first
  coverage information), `BuildConformantOrderSelectRequest` and
  `BuildConformantOrderDispatchRequest` (output unchanged; replaced by
  `BuildCRDRequest`). A requester on an earlier SDK that reads only the card extension
  object cannot read a current `shnsdk.Responder`'s CRD answer. `BuildCRDRequest` omits
  `fhirServer` and `fhirAuthorization`, which CRD 2.2.1's request model marks `1..1`,
  by design: the payer answers from context and prefetch, and the network never hands
  a payer a route into the provider's system. `BuildCRDResponse` enforces `crd-ci-q3`
  in both directions and the `withpa` rule of `crd-ci-q4` as CRD 2.2.1 states it at
  every line, writes `contact` as a `ContactPoint` at 2.0/2.1 and a `ContactDetail` at
  2.2 (refusing the other shape), and requires a card `uuid` at 2.2.
- **2026-09-16 — DTR: framed operations (`operation` header, `v1op`) and the package
  request builder (§6.3).** The frame header allowlist gains `operation`
  (`questionnaire-package`, `next-question`) for `dtr-questionnaire-fetch` request
  frames, declared by the `requestFrames` token `"v1op"`; a requester sends a framed
  DTR operation only to a recipient that declares it (`ErrFramedDTRUnsupported`
  otherwise). New: `BuildQuestionnairePackageParameters`, `SupportsRequestFrameV1Op`,
  `NextQuestionAdjudicator`. `RunPriorAuth` sends the framed operation to a payer that
  declares `"v1op"` and the older request otherwise; `shnsdk.Responder` serves both.
  Behavior change: a `nextQuestion` round sent in the older questionnaire request is
  now answered by your `NextQuestionAdjudicator`, or refused with `422` when the
  `Adjudicator` does not implement it; it is no longer answered with a questionnaire
  package. Declaring `"v1op"` implies accepting `dtr-questionnaire-fetch` request
  frames (a requester frames the operation to a `"v1op"` peer without `"v1"`).
  `SupportedRequestFrames()` is unchanged (`["v1"]`). Deprecated:
  `BuildQuestionnaireFetch` / `BuildQuestionnaireFetchWithCoverage` (output unchanged).
- **2026-09-16 — Denials carry only the payer's own reason and notes (§7b.3).** A
  `shnsdk.Responder` denial now carries `ClaimResponse.disposition` only when the
  adjudicator's `PASDecision.DenyReason` is set (exactly as given), and
  `ClaimResponse.processNote` only for the adjudicator's own
  `PASDecision.ProcessNotes`. The SDK no longer supplies a default rationale or a fixed
  appeal note. `shnsdk.BuildDeniedResponse` no longer emits the fixed appeal note;
  `shnsdk.BuildDeniedResponseWithNotesAtLine` carries supplied notes. A decision that
  sets `ProcessNotes` with an outcome other than denied is refused (`500`).
- **2026-09-17 — A facility's records reach the requester exactly as its system holds them.**
  A facility gateway answers a CDex data request with **every** record of each requested
  type whose date falls in the requested range, in the order its FHIR server returned
  them (earlier releases sent the first record of each type). Each record is carried as
  the server's own bytes: its `subject` is no longer rewritten to the network member id,
  and nothing is re-encoded. The facility's own `Patient` record is **not** sent (minimum
  necessary): the records `Bundle` (id `results`) carries only an identity binding the
  facility gateway writes, a `Patient` with the facility's Patient `id` and the
  `urn:shn:member` identifier, plus one gateway `Provenance` (with an id) per record
  (`search.mode` `match` for records, `include` for the others). Entries are identified as
  `urn:shn:fedquery:<n>`, never by the facility's server URLs. The facility's search is
  narrowed to the requested dates (`date=ge…&date=le…`, widened by one day on each side), and the facility still selects
  records by their own dates (`DiagnosticReport` by `effectiveDateTime`, else
  `effectivePeriod` end, else start; `DocumentReference` by `date`). More records than one
  search's bounds (10 pages, 200 entries, 4 MiB) is a `422`
  (`records exceed the per-answer bound for <type>`), never a partial answer. Before
  anything is sent, the member must have a `Patient` in the facility's system (`404` when
  there is none), and every record must be about that member (a record about anyone else,
  or the same record twice, is a `502`). The requester checks the same on receipt: a
  record binds to the member through its patient reference, directly or through the
  identity binding, and an answer naming anyone else is refused before use
  (`federated response refused: …`). **Requester-side
  change:** a provider that forwards a facility report as prior-authorization evidence
  (the `pas-claim-update` `ClaimUpdate`, its own message) sends a copy of the report
  whose `subject` names the Claim's patient, re-encoded; the facility's bytes are only
  those in the facility's answer. The evidence is the `DiagnosticReport` with the latest
  date (as above), compared as instants: a year, month or date alone is the start of that
  period in UTC, and a date-time keeps its own offset. A report without a readable date
  comes before dated ones, and of equal instants the later entry wins. The evidence also
  includes the `Provenance` that targets it.
- **2026-09-16 — CDex fulfillment keeps the request Task and the records exactly.**
  `shnsdk.BuildCDexQueryResult` now extends the payer's request `Task` instead of
  rebuilding it. The Task keeps its own bytes apart from three changes: `status` becomes
  `completed`, the records searchset `Bundle` is appended to `contained`, and one
  `data-query` `output` referencing it is appended to `output` (each array is created when
  absent). The facility's records `Bundle` is embedded as its own bytes, so decimal and
  large-integer lexemes, unknown elements and member order survive. A contained id is
  written into it only when it has none, or when its id is already used in the Task
  (`results`, else `results-<n>`); a records `Bundle` with an empty `id` is refused. A
  request Task that carries a `Signature`, or that a
  signed `Provenance` targets, is refused with `ErrCDexSignedContent`; so is a signed
  records `Bundle` that would need an id. A Task whose status is not `requested`,
  `received`, `accepted` or `in-progress` is refused with `ErrCDexTaskStatus`.
  `shnsdk.BuildCDexFulfillment` (new) returns the same Task plus the spans it copied
  unchanged. `shnsdk.ExtractCDexEvidence` now follows the Task's last `data-query`
  output to the contained `Bundle` it references, instead of taking the first contained
  `Bundle`, and refuses a reference that more than one contained resource answers. Both
  functions refuse a document that repeats a member name at any depth.
- **2026-09-02 — Leg outcomes (§6.1b) and operator-attested `payerIds` (§1a, §2.3).**
  Documentation only — no `wireProtocolVersion` bump, no wire change. §6.1b defines
  the five outcomes an origination leg can end in (`routed`, `answered`, `denied`,
  `unreachable`, `failed`), what the originator's caller sees for each, and which
  refusals are not leg outcomes at all. §1a and §2.3 now state how a payer row's
  `payerIds` come to exist — operator-attested, never self-asserted —
  with the registration field and its rejections (`400` on a non-payer role,
  `409` on a duplicate payer-id); the earlier text called them "declared claims
  at registration" and left who attests them unstated.
- **2026-08-20 — Extension preservation obligation (§8.7).** Documentation only — no
  `wireProtocolVersion` bump, no wire change. States the peer obligation the carry
  mechanism (§8.6) has always depended on: preserve extensions you do not recognise
  and return them unmodified, `shn-carried-content` specifically. Latent until the
  first non-native line is published; recorded now so participants build to it.
- **2026-08-14 — Persona `payerId` + directory-resolved test counterparties (`demoPersonas[].payerId`, §1a;
  the descriptor's demo fields carried a different prefix at the time, renamed since — §1a).**
  Additive, no `wireProtocolVersion` bump. Each advertised `demoPersonas[]` entry now
  also carries `payerId` — the seeded member's Coverage payor identity (fixture truth). As
  of sdk v0.41.0, the `shn` CLI (`shn doctor`, `shn priorauth`) and the network's deploy-time
  scenario smoke test resolve their test counterparty by matching a persona's `payerId` against the
  operator-attested `payerIds` (§2.3) in
  the registrar `/holders` feed (§2.3), instead of the legacy `demoResponders[]` hint.
  `demoResponders[]` is still populated for older consumers that have not migrated; see
  its field-table entry above for the deprecation note.
- **2026-09-13 — Silent-recipient rule stated exactly (§8.6).** A silent recipient is answered at the originator's highest declared line, not its highest native line; the code has always done this (`selectContractToken` over the declared set) — the prose is corrected to match.
- **2026-08-12 — Tri-line native builders + request frames (`requestFrames`, §6.3, §8.6).**
  Two additive changes, no `wireProtocolVersion` bump, no new frame version.
  (1) **Tri-line native.** The Smart Gateway and this SDK now build every PA
  contract at three lines (`pa.crd`/`pa.dtr`/`pa.pas` at `@2.0`, `@2.1`, `@2.2`),
  each validated against its own line's `$validate` lane. What a deployment
  *declares* stays a configurable subset of that native capability and still
  defaults to the canonical `2.0` line, so **nothing about an existing
  deployment's wire behavior changes** until an operator opts a line in — the
  `2.0` payload bytes are frozen and fenced by regression tests. §8.6 gains the
  native-vs-declared distinction and the grow-only rule for declared sets.
  (2) **Request frames.** A new, independently negotiated `requestFrames`
  registry capability lets the **request** leg of a contract-mapped exchange
  carry the line it was built at, in the same v1 frame the response direction
  already uses (§6.3). Receivers that declare it MUST accept both framed and
  bare requests; a peer that does not declare it keeps receiving byte-identical
  bare requests. A claim the receiver cannot both build and validate for is
  refused with a legible `422` (§6.3, ingress refusal) rather than silently
  answered at another line. `coverage-eligibility` is version-neutral and is
  never framed. Also in shn-sdk v0.38.0: an SDK-based `Responder` can opt into
  stamping `contractVersion` on its framed success answers
  (`ResponderConfig.StampContractVersion`), and the SDK's own originators verify
  the stamp — the published-library parity for what SHN gateways have done since
  v0.37.0. Absence is tolerated in every direction, as before.
- **2026-08-11 — Version-matched routing + frame-header allowlist widened (`contractVersion`, §6.3, §8.6).**
  The message-frame header allowlist (§6.3) widens from `Content-Type` alone to
  `{Content-Type, contractVersion}`. `contractVersion` carries the full
  `<contract>@<line>` token of the exchange-contract line the response body was
  **built at**; it is stamped only by SHN gateways on every framed **success**
  (2xx) answer for a contract-mapped leg (§8.6), and verified only by originators
  on **≥v0.37.0** of this library against the line the leg actually routed to —
  disagreement is rejected before the body reaches any parser. An **absent**
  stamp is always tolerated, exactly like an absent frame: a pre-version
  responder, or one on an older published build that predates the stamp, is
  never treated as an error. This is additive to message frame v1 (§6.3) and
  rides the version-matched routing added the same day (§8.6) — no new frame
  version, no `wireProtocolVersion` bump.
- **2026-08-11 — Contract-version declaration + surfacing (`contractVersions`, §1a, §2.3, §2.4).**
  Registration and rotation MAY carry a self-declared `contractVersions` array of
  `<contract>@<line>` tokens (grammar `^[a-z0-9]+(\.[a-z0-9]+)*@[0-9]+(\.[0-9]+)*$`, ≤16
  tokens, each 3–48 bytes), outside the PoP payload, and the `/holders` feed republishes
  them verbatim. The discovery descriptor then also advertised the network's own
  native set (`pa.crd@2.0`, `pa.dtr@2.0`, `pa.pas@2.0`, `pa.pdex@2.1`); since
  2026-08-13 its `contractVersions` is no longer populated (§1a). This is
  **additive** — no `wireProtocolVersion` bump — and tokens are self-asserted
  capability, not admission-verified identity (contrast the operator-vouched
  `payerIds`). Nothing in this change branched behavior on the declared tokens;
  version-matched routing (§8.6) and cross-version translation have consumed them since.
- **2026-07-17 — Message frame v1: negotiated, sealed application answers (§6.2, §6.3).** A
  frame-capable responder now carries its real application status (success or not) and body
  inside the sealed response leg, versus the Hub's implicit `200`-on-bare-payload / generic
  `"hub routing failed"` collapse. Negotiated per exchange from each holder's registry-advertised
  `messageFrames` capability (self-declared automatically by a codec-capable build at
  registration/rotation) — there is no flag and no sniffing. A pair where either side is not
  frame-capable stays byte-identical to the original, pre-message-frame contract. This
  **replaces** the interim, single-release `RESPONDER_RELAY_ERRORS` JSON-wrapper mechanism
  (removed): that wrapper's `{__shnStatus,__shnBody}` shape, its flag, and the response sniff it
  depended on are gone.
- **2026-06-24 — `federated-query` is now Da Vinci CDex (Task-Based Approach).** UC-05's federated
  external retrieval moved from a bespoke FHIR `Parameters` query to **Da Vinci CDex** (Clinical Data
  Exchange). The **request** is a `Task` conforming to `cdex-task-data-request`
  (`http://hl7.org/fhir/us/davinci-cdex/StructureDefinition/cdex-task-data-request`): `status=requested`,
  `intent=order`, `code=data-request-query` (cdex-temp), `for=Patient/<member>`, `authoredOn`, `requester`
  (the data-consumer), `owner` (the data-source facility), EXACTLY ONE hrex-temp `data-query` input — a
  `valueString` FHIR RESTful query `<Type>?patient=Patient/<m>&date=ge<start>&date=le<end>` — and a
  `purpose-of-use` input (cdex-temp, `valueCodeableConcept` TREAT). The **response** is the **same Task
  transitioned** to `status=completed`: it RETAINS the request `input` and adds an `output` → a `contained`
  US-Core searchset `Bundle` (the `DiagnosticReport` + `DocumentReference` + a source `Provenance`),
  FHIR-validated against CDex. Per CDex invariant **cdex-9** a Task Data Request carries EXACTLY ONE
  data-query, so the two document types UC-05 names federate as **two CDex legs — one Task per named type**.
  New exports `BuildCDexTaskDataRequest(patientRef, resourceType, start, end, CDexTaskMeta)`,
  `ParseCDexTaskDataRequest(taskJSON)` (the narrowness validator), `BuildCDexQueryResult(requestTaskJSON,
  searchsetBundle)` (the completed-Task wrapper), `ExtractCDexEvidence(taskJSON)`, and
  `CDexTaskMeta{AuthoredOn, Requester, Owner}`; the shared `BuildRecordsBundle` / `AllowedTypes` US-Core
  searchset assembler is unchanged. The bespoke `BuildQuery` / `ParseQuery` / `ExtractOperativeEvidence`
  are **REMOVED** (breaking). The network is unchanged: the `federated-query` op names, the
  `consentRef`/`custodian` consent gate (§4–§5), payload-blind routing, and non-aggregation are the same —
  only the leg CONTENT became CDex; the purpose-of-use in the Task is partner-asserted and NOT load-bearing
  for authorization (the network re-checks consent).
- **2026-06-18 — DTR-fetch returns a `$questionnaire-package`.** The `dtr-questionnaire-fetch`
  response is now a Da Vinci `$questionnaire-package` collection Bundle (the Questionnaire plus its
  dependent Libraries/ValueSets), not a bare Questionnaire — so the questionnaire's CQL/value-set
  dependencies survive the wire. New exports `BuildQuestionnairePackage` /
  `ExtractQuestionnaireFromPackage`; `Responder` wraps the Questionnaire into a package and
  `RunPriorAuth` extracts it before the canonical-substitution check + auto-fill. A manual
  leg-by-leg client MUST call `ExtractQuestionnaireFromPackage(dtrResp)` before
  `ParseQuestionnaireURL`/`FillQuestionnaire`. The worked-example lumbar-MRI questionnaire is also
  CQL-backed (a `cqf-library` extension + a per-item SDC `initialExpression`), so an operated SDC
  `Questionnaire/$populate` CQL engine can populate it; `FillQuestionnaire` ignores those extensions
  and fills by `linkId`, so the managed `QuestionnaireResponse` is byte-unchanged. (The demo-fill
  helper this shipped with — renamed since to `DemoLumbarContext`/`FillQuestionnaire`, §7a.3 —
  accepted `valueInteger` **or** `valueDecimal` for `conservative-therapy-weeks`, a `$populate`
  engine emitting a CQL numeric as `valueDecimal`.)
- **2026-06-13 — PA-chain responder available.** `Adjudicator` grows three new methods —
  `OrderSelect(cpt string) (paRequired bool, questionnaireCanonical string)`,
  `Questionnaire(canonical string) (questionnaireJSON []byte, ok bool)`, and
  `PriorAuth(qrJSON []byte, hasDiagnosticReport bool) (PASDecision, error)` — served by
  `shnsdk.Responder` across four transaction types: `crd-order-select`,
  `dtr-questionnaire-fetch`, `pas-claim`, `pas-claim-update`. Demo/worked-example helpers
  (renamed since to `Demo*`, then two of the three — `DemoLumbarQuestionnaire()` and
  `QuestionnaireCanonicalLumbarMRI` — retired outright rather than shipped on a later
  breaking release; `DemoLumbarContext()` still ships. See `docs/PREVIEW.md` §3c and §7b.2
  here for a self-contained worked example that does not depend on any of them): the pended-claim ledger is per-process;
  deployments needing durable pends across replicas front it with their own store. See
  `docs/PREVIEW.md` §3c for the updated quickstart.
- **2026-06-12 — Payer responder (eligibility) delivered.** `shnsdk.Responder` is now
  available in the public SDK (`github.com/SmartHealthNetwork/shn-sdk`). It implements
  the full inbound pipeline — `X-Hub-Assertion` verification (§6.2a) first, then authz
  token `VerifyBound`, decryption, `Adjudicator.Eligibility`, and a sealed-and-authorized
  response — for the `coverage-eligibility` transaction type. See `docs/PREVIEW.md` §3c
  for the quickstart.
- **2026-06-12 — Inbound transport authentication (`X-Hub-Assertion`).** The Hub
  now signs every forward to `/substrate/inbound` with an `X-Hub-Assertion` header
  (same assertion shape as `X-Holder-Assertion`; `holderId == "hub"`; 2-minute TTL;
  single-use `jti`). Responders MUST verify it — signature, issuer pin, audience,
  expiry, jti-once — before processing the envelope (§6.2a); failure → 403
  `{"error":"missing or invalid hub assertion"}` (stable string). The verification
  key is `hubTransportKeyURL` from the discovery descriptor → Hub `GET /transport-key`
  → `{"pubkey": "<base64 ed25519>"}`. This header is mandatory with no off state;
  a responder built before this version simply receives an extra header (safe to
  ignore for continuity, required to verify for conformance). The discovery descriptor
  now carries `hubTransportKeyURL`; see §1a field table.
- **2026-06-10 — Prior-authorization (UC-03, CRD→DTR→PAS).** Added §7a: the three-leg
  prior-auth sequence (frames/operations/transaction-types, the no-PA short-circuit and
  canonical-substitution guards), the `PriorAuthResult` outcome vocabulary
  (`approved`/`no-pa-required` initially; `pended`/`denied` added since — §7a.2), and the
  manual leg-by-leg path via the exported SDK builders
  (`BuildConformantOrderSelectRequest`→`ParseCards`→`BuildQuestionnaireFetch`→`ParseQuestionnaireURL`→`FillQuestionnaire`→`BuildConformantClaimBundle`→`ParseClaimResponse`)
  as the escape hatch beyond the one-call `shnsdk.Identity.RunPriorAuth`. `shn priorauth`
  runs it; `shn doctor` now also validates it. See `docs/PREVIEW.md` §3a.
- **2026-06-10 — Discovery descriptor.** Added §1a: `GET {accounts}/discovery`
  serves a machine-readable descriptor (endpoints, demo responders, seeded personas,
  `wireProtocolVersion`, `demo`/`syntheticDataOnly` — the demo-prefixed field names were
  renamed since, §1a). It is sufficient to drive the
  loop — keys are resolved live (payer `encPub` from `/holders`, authz pub from
  `/pubkey`). `shn doctor` and a live deploy probe consume it. See
  `docs/PREVIEW.md` for the getting-started path.
- **2026-06-09 — BREAKING: authz token wire format changed (`payloadHash`).** The
  token now carries a signed `payloadHash` field — `sha256hex` (64 lowercase hex) of
  the envelope **ciphertext**. It is **REQUIRED on every envelope-borne operation**
  and **MUST be ABSENT on `patient-access-read`** (the one REST bearer read). Senders
  must **seal-then-authorize**: seal the payload first, then call `/authorize` against
  `sha256hex(ciphertext)` so the minted token binds THIS payload. Recipients
  (and the Hub per leg) **strictly verify** `sha256hex(received ciphertext) ==
  token.payloadHash` — an empty want or an empty token hash is **rejected**. This is
  breaking: a participant minting or verifying tokens the old way (no `payloadHash`)
  is now rejected. Contract: §4.1 (request), §4.2 (token struct), §4.4 (`VerifyBound`
  / `VerifyBoundNoPayload`).

### What is implemented today (preview network)

- **Static admission** — holders provisioned via an operator manifest bundle.
- **Dynamic admission** — Trust-admin-gated `POST /register` (with
  participant proof-of-possession) via the Trust-operated Registrar;
  Hub and Authorization Framework poll `GET /holders` (~3-second interval);
  `registry = manifest ∪ dynamic`, no restart required. See §2.3.
- **Self-serve registration (preview environment)** — a developer signed in to
  the Accounts service registers, lists and revokes its own clients with no Trust
  admin credential of its own; the Accounts service makes the admin-gated
  `POST /register` on its behalf. See §2.3a.
- **Credential lifecycle** — Trust-operated `POST /revoke`, holder-initiated
  `DELETE /register/{id}` (RFC 7592), and holder-initiated `PUT /register/{id}`
  key-rotation (RFC 7592 re-key); removal/rotation converges to the registry on the
  next poll. Every transition is registrar-signed to the audit chain (fail-closed).
  See §2.4–§2.5.
- **Assertion one-time-use** — assertions carry a required `jti`; the Authorization
  Framework, the Registrar and the Hub enforce single-use within the assertion window.
  See §3.4.
- **Bundle-minted keys** — X25519 and Ed25519 keys generated at bootstrap time,
  written to `manifest.json` (public) and `secrets/` (private); the bundle now
  includes `adminPub` (Trust admin key for `POST /register`).
- **Originator path** — a participant can call `POST {authz}/authorize` and
  `POST {hub}/route` to originate network legs.
- **Reference inbound receiver** — the Hub forwards to `POST {holder}/substrate/inbound`;
  the Smart Gateway implements this surface. An direct-integration participant implementing it
  natively must follow the protocol in §6.2.
- **Reference direct-integration participant** — a reference implementation runs the full
  eligibility round-trip (both the covered and not-covered branches) and the
  prior-auth round-trips (approved, pended, and denied) against the live network
  by delegating to the public SDK (`Identity.RunEligibility` / `Identity.RunPriorAuth`),
  without importing any Smart Gateway internals on the originate path. Each run's
  outcome is checked against the one expected for its seeded member (the reference
  participant does not read the run's `AuditEvent`). The deploy pipeline runs all of
  these against the public preview environment on every network deploy.

### What's coming next

| Feature | Notes |
|---|---|
| **Push-notify on admission** | Hub + authz poll today (~3-second cycle); push-notify is planned, not scheduled |
| **Audit reader access control** | Today: the Audit Plane's read views are not exposed outside the network (only appends reach it), and operators read the chain through the Accounts service's operator-gated admin API; goal: role-separated reads for auditors and patients |

### Deferred credentialing features (additive, not yet built)

Each of these is an additive extension of the §2–§3 contract; none is load-bearing
today and none changes the shapes above when added.

- **Overlapping dual-key rotation window** — zero-gap rotation in which the registry
  accepts a `prevSignPub` (with a `validUntil`) alongside the new key during the
  propagation interval, so no in-flight leg is ever rejected mid-convergence. Today's
  `PUT /register/{id}` (§2.4) does an atomic swap and relies on the holder-side
  propagation-window discipline instead.
- **Relay of a payer's own Patient Access API** — the network's leg taxonomy has no
  patient-access read today; a relay would add one as a reviewed taxonomy row. No Smart
  Gateway from shn-gateway v0.63.0 serves one.
  (A provider gateway's Da Vinci ingress already serves SMART Backend Services —
  `client_credentials` with `private_key_jwt` at `/oauth/token` — and its
  `/.well-known/smart-configuration`.)
- **UDAP PKI / X.509 trust chains** — replace the bare-key PoP with a UDAP software
  statement and certificate-based trust.
- **`jwks_url` live key resolution** — resolve holder keys from a published JWKS
  endpoint rather than the manifest / registration body.
- **mTLS / DPoP transport binding** — channel-level sender constraint on top of the
  application-layer assertions.
- **Open self-service registration** — registration that needs no Trust-provisioned
  admin credential anywhere. The preview environment's self-serve path (§2.3a) already
  spares the participant one: the Accounts service holds it and registers on the
  participant's behalf after its own sign-in.
- **OAuth token revocation (RFC 7009) / introspection (RFC 7662)** — not applicable
  as-is: there is no standing bearer token to revoke or introspect (§4 authority is
  per-leg, per-operation). Revoking the **registration** (§2.4) stops all future
  per-operation authority.
