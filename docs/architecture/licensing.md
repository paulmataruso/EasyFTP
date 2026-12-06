# Licensing Assessment

Status: **Phase 1 proposal**, awaiting review. Decision pending with the product owner.
Related: [overview](overview.md) · [sftpgo-assessment](sftpgo-assessment.md) · [file-transfer](file-transfer.md) · [security](security.md) · [implementation-plan](implementation-plan.md)

> **Not legal advice.** This is an engineering reading of publicly posted licence texts as of 2026-12-06. Have qualified open-source/IP counsel review it before any distribution, sale, or hosting of EasyShare for third parties. Licence pages can change; re-check at the Phase 3 version pin.

## 1. Summary verdict

| Question | Answer |
|---|---|
| Can we run SFTPGo v2.7.6 (OSS) as the protocol engine? | Yes, but it brings AGPL-3.0-only plus additional terms (NOTICE, AGPL s7.3(b)/13.1) |
| Is EasyShare's NOTICE trigger condition met? | **Yes.** SFTPGo is offered over the network and is configured through our frontend (REST API + hooks), even though unmodified |
| Is EasyShare a derivative work of SFTPGo? | **Uncertain.** SFTPGo's authors say tightly coupled integrations may be; many lawyers say arm's-length network communication with a separate unmodified program is not. Practical risk is a dispute with the licensor |
| Is the proprietary SFTPGo theme a problem? | No. We disable WebAdmin/WebClient, so it is not used |
| Is there a commercial licence for the OSS edition? | None stated. Enterprise is under a separate EULA; whether it covers embedding behind our own UI is unknown |
| Any other copyleft concern? | ClamAV (GPL-2.0) runs as a separate daemon over clamd's socket protocol, no linking. River and resvg need verification (section 2) |
| Recommendation | Single company, internal use, no plan to sell: **Option A** (publish EasyShare under AGPL-3.0). Commercial product: **contact SFTPGo first**; keep **Option C** as fallback |

The architecture keeps a "transfer engine" boundary (section 6) so Option C remains possible without redesign.

## 2. Component licences

"Verify at Phase 3 pin" means we are not certain of the licence text for that version and must check it when exact versions are pinned.

| Component | Licence | Role | Notes |
|---|---|---|---|
| **SFTPGo v2.7.6 (OSS)** | **AGPL-3.0-only + additional terms** | SFTP/FTP/FTPS/WebDAV engine, separate container | See section 3. Enterprise edition: separate EULA, not used |
| SFTPGo WebAdmin/WebClient theme | Proprietary (KeenThemes) | Not used | UIs disabled; cannot be used outside SFTPGo |
| SFTPGo plugins (eventstore, eventsearch, auth/LDAP, pubsub, kms, geoipfilter) | AGPL-3.0 | Not used in v1 | If adopted later, re-assess |
| Go toolchain and stdlib | BSD-3-Clause | Build/runtime | |
| golang.org/x/* | BSD-3-Clause | Library | |
| pgx v5 | MIT | Library | |
| sqlc | MIT | Build-time only | Generated code is ours |
| PostgreSQL | PostgreSQL License | Database container | Permissive |
| React | MIT | Frontend | |
| Vite | MIT | Build-time | |
| TypeScript | Apache-2.0 | Build-time | |
| TanStack Router/Query/Virtual | MIT | Frontend | |
| tus-js-client | MIT | Frontend | |
| tusd | MIT | Embedded Go library | |
| pdf.js | Apache-2.0 | Frontend preview | |
| Caddy | Apache-2.0 | Web container | |
| ClamAV | GPL-2.0 | Optional separate daemon | Talks to us over clamd socket protocol; no linking, no shared code. Ship its source offer if we redistribute images |
| resvg | **Verify** (believed Apache-2.0/MIT) | SVG rasterising | Confirm it is not MPL-2.0; if MPL-2.0, file-level copyleft on resvg files only. Verify at Phase 3 pin |
| River (job queue candidate) | **Verify** (MPL-2.0 or LGPL?) | Queue library | Unsure. MPL-2.0 is workable unmodified; LGPL in a static Go binary is awkward. If problematic, use a small in-house `SELECT ... FOR UPDATE SKIP LOCKED` queue. Verify at Phase 3 pin |
| github.com/pkg/sftp | BSD-2-Clause | Option C only | |
| fclairamb/ftpserverlib | MIT | Option C only | |
| golang.org/x/net/webdav | BSD-3-Clause | Option C only | |

Transitive dependencies are not enumerated here. Phase 3 produces an SBOM and a licence scan (for example `go-licenses`, `license-checker`); any copyleft hit in the transitive tree is reviewed before release.

## 3. SFTPGo deep-dive

Sources: [README](https://github.com/drakkan/sftpgo), [NOTICE](https://github.com/drakkan/sftpgo/blob/main/NOTICE), [licensing page](https://sftpgo.com/licensing), [Enterprise EULA](https://sftpgo.com/assets/LICENSE.pdf), [Enterprise features](https://sftpgo.com/on-premises).

### 3.1 What the licence says

The OSS edition is "GNU AGPL-3.0-only with additional terms". The NOTICE ("Additional terms under GNU AGPL version 3 section 7.3(b) and 13.1") applies when **both** hold:

1. SFTPGo is offered through network interaction, including via an external UI or integration, even unmodified.
2. SFTPGo is partly, fully, or optionally configured via your frontend.

Then you must:

| # | Term | Meaning for EasyShare |
|---|---|---|
| a | Reasonable but clear attribution to the SFTPGo project and authors | About/legal page entry |
| b | Do not imply endorsement or affiliation | No SFTPGo logos or "official" wording |
| c | Prominently offer all remote users the opportunity to receive the Corresponding Source of the SFTPGo version you include, by linking to it in the SFTPGo source repository | Link to the exact tag for the running version, visible to users |

The page states these terms "cannot be removed without our written permission".

EasyShare meets condition 1 (users connect to SFTPGo directly over SFTP/FTP/FTPS/WebDAV) and condition 2 (the app creates users, folders and permissions through the REST API and decides every login and operation through hooks). We should assume the terms apply.

### 3.2 The derivative-work question

| Position | Source | Consequence |
|---|---|---|
| Arm's-length network communication (HTTP hooks, REST) between separate programs, one unmodified, does not create a combined work | Common view among many lawyers; FSF-style analysis is more cautious for intimate data exchange | EasyShare stays outside the AGPL; only NOTICE terms apply |
| Tight coupling via REST makes the integrator's SaaS a derivative work, "unchanged by the involvement of containers"; a managed file transfer product "essentially only an interface around SFTPGo" will most likely be a derivative work | SFTPGo licensing page | EasyShare itself would need to be AGPL-3.0 with source offered to network users |
| Unmodified use where users clearly know SFTPGo is used has "basically no obligations" beyond attribution and source availability for the exact version | SFTPGo licensing page | The best case for us |

Where EasyShare sits:

- **Against us:** protocol access (SFTP/FTP/FTPS/WebDAV) is delivered by SFTPGo; we configure it through REST and gate every login and operation by hook. Part of our audit design depends on its event stream. A reviewer could call this tightly coupled.
- **For us:** EasyShare is far more than a SFTPGo interface (web UI, project/client model, audit chain, tus uploads, previews, sharing, AV). SFTPGo is replaceable behind a boundary and is used unmodified in its own container. The web data path does not touch SFTPGo.

**Uncertainty:** no court has settled this for SFTPGo's additional terms, and the licensor has published a contrary interpretation. The realistic risk is not litigation over the law but a dispute or takedown request from the licensor against a commercial product. For a company self-hosting for its own use, with source published (Option A), the risk is negligible.

### 3.3 Trademark

- "You may not use the SFTPGo trademark in anything that you produce commercially."
- Required attribution line: "SFTPGo is a [registered] trademark of Nicola Murino".
- Unmodified binaries may not be charged for.

Consequences: do not name the product with "SFTPGo"; do not use "Powered by SFTPGo" as product branding or in marketing. Use nominative attribution only (About/legal page). Whether even that is acceptable in a commercial product is a question for SFTPGo (support@sftpgo.com).

### 3.4 Enterprise edition

Enterprise-only features (ICAP AV/DLP, PGP, WOPI editing, IMAP ingestion, Execute Before File Publish, share email auth and group delegation, share restrictions, role resource isolation, advanced EventManager logic, in-memory cloud streaming, advanced HA/SSO; tier-limited plugin count) are **not required by this design**. If we ever need them, they come under the EULA, which we have not reviewed in depth.

## 4. Obligations checklist (if we proceed with SFTPGo)

| # | Obligation | Where | Owner |
|---|---|---|---|
| 1 | About/legal page naming SFTPGo and its authors | Web UI footer link, `/about` | Frontend |
| 2 | Trademark line: "SFTPGo is a [registered] trademark of Nicola Murino" (choose the wording SFTPGo currently uses) | About page | Frontend |
| 3 | Exact running SFTPGo version (v2.7.6 at time of writing), read from the pinned image, not hard-coded | About page, generated at build | Build |
| 4 | Prominent link to that version's Corresponding Source in the SFTPGo repository (tag URL) | About page and a footer link; also in the protocol connection instructions shown to users | Frontend |
| 5 | No endorsement or affiliation wording; no SFTPGo logo | All copy | Product |
| 6 | Nominative attribution only; no "Powered by SFTPGo" product branding; product name must not contain SFTPGo | Branding config validation | Product |
| 7 | Keep SFTPGo unmodified; if we ever patch it, publish the patched source and update the link | Build | Backend |
| 8 | Do not charge for the unmodified SFTPGo binary itself | Pricing | Business |
| 9 | Keep the NOTICE and LICENSE files shipped with the image; include them in release artefacts | Packaging | Build |
| 10 | Ship third-party licence texts for all components (SBOM + notices file) | Packaging | Build |
| 11 | Re-verify the SFTPGo version, source link and licence text on every SFTPGo upgrade | Upgrade runbook | Backend |
| 12 | If EasyShare is treated as derivative or we choose Option A: publish EasyShare source under AGPL-3.0 and offer it to network users (section 5, Option A) | Footer/About | Business |

The version and source link should be a single build-time value so the UI cannot drift from the deployed image.

## 5. Decision options

| | A. License EasyShare under AGPL-3.0 | B. Stay proprietary, get SFTPGo's permission | C. Replace SFTPGo with an in-house gateway |
|---|---|---|---|
| Idea | Publish all EasyShare source under AGPL-3.0-only | Ask the SFTPGo team for written permission or a commercial agreement | Build the protocol gateway on pkg/sftp, ftpserverlib and x/net/webdav (the permissive libraries SFTPGo itself uses) |
| Compliance | Compliant regardless of how the derivative-work question resolves | Depends on the agreement; cost and time unknown | No AGPL component; compliant |
| Cost | Lowest | Unknown (licence fee, negotiation time) | About 6-10 extra engineering weeks, plus ongoing maintenance |
| Fit with a company self-hosting for itself | Good; AGPL allows internal use, and source is offered to its own users | Good | Good |
| Blocks | Proprietary resale or closed distribution | Nothing, if granted | Nothing |
| Audit | Post-only events for rename/mkdir/copy remain (see [audit-system](audit-system.md)) | Same as A | Pre-operation hooks for every operation; closes audit gaps |
| Security ownership | SFTPGo project handles protocol CVEs; we upgrade promptly | Same | We own protocol security. SFTPGo shipped multiple fixes in 2026 (CVE-2026-30914, CVE-2026-30915, CVE-2026-49244, CVE-2026-49245, GHSA-q7pc-356p-hggc, GHSA-5jhj-cjcp-jr8r), which indicates the surface area |
| Brief conformance | Matches (SFTPGo mandated) | Matches | Deviates from the brief's mandated SFTPGo; needs sign-off |
| Main risk | Closes off sale as proprietary software; contributors and customers must accept AGPL | Request may be refused or priced beyond value; Enterprise EULA may not cover embedding behind our own UI (to ask) | Schedule, protocol bugs, interoperability with client tools (FileZilla, WinSCP, Windows WebDAV) |

### Questions to put to SFTPGo (Option B)

Contact support@sftpgo.com; get answers in writing.

1. Does EasyShare's architecture (own UI, SFTPGo unmodified in its own container, configured via REST and hooks) fall under the NOTICE terms only, or is it a derivative work in your view?
2. Is there a commercial licence or AGPL exception for the OSS edition?
3. Does the Enterprise EULA permit embedding behind our own UI, and under what terms?
4. May a commercial product carry a nominative attribution to SFTPGo on its About page?

### AGPL obligations for our own code (Option A)

| Obligation | Implementation |
|---|---|
| Offer Corresponding Source to all users interacting over the network | Footer/About link to the public repository, pinned to the running release tag (build-time value) |
| Preserve licence and copyright notices | `LICENSE`, SPDX headers, notices file in the image |
| Modified versions run by the operator | The operating company must keep the source offer for any local modifications it deploys |
| Compatible dependencies | All permissive dependencies above are AGPL-compatible (Apache-2.0 is compatible with GPLv3/AGPLv3). The GPL-2.0-only ClamAV is a separate program, not combined |
| Contributions | Add a contributor licence statement (DCO or CLA) if outside contributors are expected |

For a single construction company running its own deployment, A costs almost nothing: users of its portal receive a link to source they will never use. It blocks only selling EasyShare as closed software.

## 6. Recommendation

| Situation | Path |
|---|---|
| One company, internal use, no plan to sell or distribute | **A.** Publish under AGPL-3.0, meet the section 4 checklist |
| Product may be sold, licensed, or hosted for others | **Contact SFTPGo first (B).** Start the conversation before Phase 3 so the answer informs the plan. Keep **C** as the fallback if permission is refused or too costly |
| Undecided | Proceed with Phases 1-2 using SFTPGo behind the boundary below; decide before the first distribution |

### Keeping option C open

The design isolates SFTPGo behind a **transfer engine** boundary:

- The app talks to it only through the internal hook listener (`:8081`) and a small `internal/transfer/engine` interface for user sync, disconnect, and event ingestion.
- No business logic depends on SFTPGo-specific payloads beyond the normalised event type stored in `audit.events`.
- The storage layout (`/data/projects/<uuid>/files`, trash moves and copy/reflink versions) is engine-independent.
- A replacement gateway would implement the same hook semantics in-process (authz, quota, audit before the operation), reusing the same authorisation functions.

## 7. Open items

| Item | Needed by | Owner |
|---|---|---|
| Decide: sell/distribute EasyShare or not | Before Phase 3 | Product owner |
| Counsel review of this document | Before any distribution | Product owner |
| Email SFTPGo (questions in section 5) if commercial | Before Phase 3 | Product owner |
| Verify River and resvg licences | Phase 3 pin | Backend |
| Licence scan of full dependency tree, SBOM, notices file | Phase 3 | Build |
| Confirm the exact trademark wording SFTPGo currently requires | Phase 3 | Frontend |
