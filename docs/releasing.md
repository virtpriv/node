# Releasing

For maintainers and contributors. This page covers how a vpn release is built
and published, the update plan it carries, and how a managed update runs on a
node. Owners updating their node read [Updating Your Node](updating.md).

vpn's managed updater coordinates `vpn`, optional installed Monero (`monerod`),
and explicitly implemented host changes on Debian 13 amd64. Base-only nodes (and
`vpn`-only releases with no `host_steps`) keep the fast 3-step `vpn`-only update
and never download or touch Monero.

## Release authoring

The release archive contains `vpn` and `update.json`. The vpn signature over
the release manifest authenticates both through the archive checksum. When a
node has the Monero add-on enabled and the release upgrades Monero, the
`monerod` archive is taken from the owner's releases folder or downloaded
through Tor, and checked against the archive hash pinned in the release and
named in `update.json`. That hash is checked against upstream's clearsigned
`hashes.txt` at the bump with `go run ./cmd/pincheck` against binaryFate's
PGP key. Discovery of a GitHub release alone never authorizes installation.

Every signature check, vpn's on the node and Monero's in `pincheck`, follows
one rule. A pinned signer counts only when gpg reports its signature as good.
A signature made with a revoked key, or a revoked signing subkey, never
counts, whatever date the signature carries. An expired key still counts.

The node reads the vpn release key from two places on every review: the file
`keys/ripsline.asc` in this repository and keys.openpgp.org. It uses both
together, so a revocation or a new signing subkey published in either one is
seen, and only material signed by the pinned key has any effect. If the
keyserver cannot be reached, the review continues with the repository file and
says so on the review screen. If neither can be fetched, the review is refused.
Both addresses are fixed in installed nodes. Keep the repository file current
whenever the key changes, and keep at least one of the two addresses working
until nodes have installed a release that knows a replacement.

Build a managed release from the repository root:

(local PC)

```sh
GOTOOLCHAIN=local go run ./cmd/release -sign VERSION path/to/tested-update-plan.json
```

The command refuses a Git checkout with changes or with files Git does not
ignore. It validates the plan against the version being built, the pinned
Monero version and archive SHA-256 in `internal/component/versions.go`, and
implemented host steps (refusing unknown step IDs or missing `host_services`
entries), then builds and packages vpn. It ignores Go settings saved with
`go env -w`, so set any you need, such as `GOPROXY`, in the shell. The exact
reviewed plan bytes go into the archive. A build without a plan produces a
bootstrap archive without a managed plan.

With `-sign` the command signs the manifest with the release key in your local
GPG keyring, which can prompt through your normal GPG setup, then checks the
signature against `keys/ripsline.asc` in the checkout using an isolated keyring
and the updater's pinned signer policy. It writes `vpn-VERSION-x86_64.tar.gz`,
its manifest `vpn-VERSION-manifest.txt` and, with `-sign`, the signature
`vpn-VERSION-manifest.txt.asc` to `release/VERSION/`, refusing an existing
version directory. An ordinary failure removes only the new incomplete
directory. After a forced termination, inspect any leftover directory before
removing it and retrying.

The base requires a fresh installation. This protocol does not provide an
upgrade from v0.6.x, from a Bitcoin and Lightning node or from an unmarked
installation. The first test baseline must itself contain the managed updater.

The plan has these fields:

| Field | Meaning |
| --- | --- |
| `protocol` | `2`. Number 1 was the plan of the Bitcoin and Lightning node |
| `version` | Canonical vpn version without `v`: `MAJOR.MINOR.PATCH` or `MAJOR.MINOR.PATCH-rc.N`, where N is a positive integer without leading zeros |
| `platform` | `debian-13-amd64` |
| `summary` | Short plain-text release explanation |
| `minimum_free_mib` | Free space, at least 1024 MiB, that must remain on the update staging filesystem (`/var/lib/vpn/private/updates`) and on `/var/lib/monero` when Monero is affected. Checked before downloading (when Monero is affected) and again before any service stops or `vpn` is replaced |
| `sources` | Exact tested objects containing `vpn` and optional `monero`. An empty or omitted `monero` version means the Monero add-on is not installed |
| `monero` | Object with four-part numeric `version` and lowercase upstream archive `sha256`, both equal to the values pinned in `internal/component/versions.go` at the release commit |
| `host_steps` | Ordered operation IDs implemented in the target worker (`internal/update/host_steps.go`). Currently implemented: `fail2ban-ssh-normal-mode`, `ufw-to-nftables` |
| `host_services` | Optional affected component names (such as `monero`) for host steps. Absent add-ons are never enabled or affected; an affected component whose binary version did not change is guarded, stopped, started, and health-checked without redownloading its archive |
| `recovery_from` | Optional exact vpn archive digests this release can repair |
| `bridge` | Optional earlier vpn version. A node this plan does not admit is told to install that release first. The bridge of a stable release must be stable |

Do not invent checksums or mark a transition tested merely because it compiles.
Unit tests do not certify a transition. Each supported source combination needs
its own update test on a node, including Monero database compatibility when
`monero` changes. Sources are complete combinations, not independently mixed
version ranges. Component downgrades and older or equal vpn releases are
refused.

Each stable release admits the stable release directly before it, both without
Monero and with its pinned Monero version, and names that release as its
`bridge`. A node that skipped releases is guided through them one at a time.
Every hop is a full reviewed update with its own downloads. When the releases
in between changed only `vpn`, with the same Monero version and no host step,
a release should also admit those older sources, so that a node behind by
`vpn`-only releases updates in one step. Each admitted source still needs its
own transition test, which is light when no component or host change is
skipped.

Every host operation named in `host_steps` must be explicitly implemented in
`internal/update/host_steps.go`; both `cmd/release` and the worker refuse
unknown step IDs or host steps whose required services are missing from
`host_services`. Host steps must be repeat-safe (idempotent across crashes,
reboots, and Retries), verify their own postconditions, converge only vpn's own
managed files, and preserve intentional vpn-managed host state (such as
observed SSH ports, the SSH password-login toggle, apt components, and Monero
RPC credentials). The plan cannot supply shell commands, file destinations,
signing keys, or arbitrary URLs.

Currently implemented host steps:

- `fail2ban-ssh-normal-mode`: converges `/etc/fail2ban/jail.local` to the
  current release's normal-mode SSH jail for sshd's observed ports, ensures
  `fail2ban.service` is enabled and active, and verifies the live jail. It is a
  no-op when the file already matches, `fail2ban.service` is active, and the
  live jail passes verification.
- `ufw-to-nftables`: migrates a `v0.8.0` node from UFW to vpn's native nftables
  firewall. Its pre-mutation check observes sshd's ports, confirms `nft` and
  `nftables.service` are available, and refuses competing firewalls or custom
  non-vpn rules. It loads `table inet vpn_firewall` and enables
  `nftables.service` before disabling UFW and `ufw.service`, restores
  `IPV6=yes` in `/etc/default/ufw`, deletes empty or disabled-UFW no-op
  leftover `ip`/`ip6` tables, removes `/var/lib/vpn/private/firewall-rules`,
  and verifies the live ruleset, persisted files, and preservation of
  fail2ban's `table inet f2b-table`. It is a no-op once already migrated.

Retire a step from `host_steps.go` once no admitted source release still needs
it.

## Release candidates and publication

Publication is separate from preparation: the release command does not push
tags or upload files. GitHub Releases holds the signed release assets. A future
website can link to those same assets and release notes, giving browser downloads
and TUI updates one release source without another packaging process.

Publish numbered candidates, with a tag that ends in `-rc.N`, as GitHub
prereleases in the existing vpn repository. Use the normal release signing
key, archive layout, component verification and signed plan. Upload all three
release assets to a draft before publishing. The RC suffix and GitHub's
prerelease flag are both required by the publishing process. Keep published
tags and assets unchanged. Any revised candidate receives a new RC number.

Normal discovery uses GitHub's latest stable release and rejects RC tags,
drafts and prereleases. It caches stable discovery for up to 24 hours. Each
check makes up to three tries of 10 s, each on its own Tor circuit. After a
check that found nothing, the TUI asks again every 10 minutes while it stays
open. To test an exact release, open System > Settings > Test release and
enter its tag. This bypasses latest-release discovery, including that cache,
but retains the normal Tor download, signature, source admission and explicit
approval path. No alternate repository, signing key or persistent testing
channel is used. An RC selection is not kept as a setting. Its review is kept
as a job: a Node Updates screen opened later waits for a review that still
runs, and shows a finished one this TUI has not shown yet, for 24 hours. A
saved job retains its exact release and remains available for Retry after
reconnect.

A node also takes a release's three files from the owner's releases folder,
`/home/vpn/releases`, in place of the download, with the same checks. Prepare
copies them into its private folder before checking them, follows no link out
of the folder and reads only regular files, the archive up to 2 GiB and the
other files up to 1 MiB. The owner's `ripsline.asc` there is used only when
neither key source gives the pinned key. When an update upgrades Monero, the
worker also takes `monero-linux-x64-vVERSION.tar.bz2` from `/home/vpn/releases`
if present and checks it against the pinned hash before unpacking. Every
installed node reads that path and the release file names, so they never
change.

Use only disposable test nodes. For the first release, fresh-install an RC
baseline, then use the TUI to update to a later RC, testing both a base-only
node and a node with Monero enabled. For subsequent releases, test each
supported stable source directly to the new RC. RC-to-RC success alone does
not certify the update from the stable source. If a candidate fails after host
changes may have begun, the same database preservation and corrective-release
requirements apply as for stable updates.

After RC qualification, build and sign the final stable version and its exact
plan from the approved source. Its version and plan make this a different
archive. Publish it initially with GitHub's prerelease flag still set and use
Test release to validate that exact stable tag on the test node. Keep it out
of normal discovery until its required checks pass, then clear the prerelease
flag and mark it latest without replacing its assets. A failed final artifact
must be superseded by a new version, not overwritten. Test the actual
supported source-to-stable transitions. Updating an RC node only checks that
RC-to-stable transition. Returning from an RC to an older stable release is a
downgrade and remains refused.

## Runtime and recovery

Prepare Update is a job of the vpn API: `vpnd` starts it in its own service,
which observes the installed `vpn` and (when enabled) `monerod` versions and
verifies the vpn archive before the TUI shows its plan. Leaving the screen
does not stop it, and the review comes back from its record. Approval binds
the archive, the observed versions, the configuration hash, and any previous
failed update. Each review has its own token, so a second terminal cannot
silently change what the first terminal approves. A new review replaces every
earlier one, so Install on an older review in another terminal is refused.

On acceptance, vpn saves the update's record under
`/var/lib/vpn/private/updates` with its job ID, retains the working launcher,
and starts `vpn-update.service`. The verified target binary implements the
worker. The TUI can close and reconnect to the same saved job. The worker
holds the operations lock for its run, and `vpnd` takes it briefly to accept
each change, both waiting up to 10 seconds for it before refusing. Reads
remain available. An unfinished record keeps every other change out even if
its worker has exited, and Start and Retry are refused while another job runs.
Root's independent maintenance authority remains.

When no managed service is affected (a base-only node or a `vpn`-only release),
the worker runs "Check the node", "Check free space", any listed `host_steps`
(saving `host_changes_begun` before the first host step), and "Finish VPN
update". When `host_steps` is empty, it keeps the fast three-step path. It
verifies that the node's settings still load and match the reviewed
configuration hash (plus any read-only host-step preconditions), checks free
space on staging and `/usr/local/bin`, runs any listed host steps, checks the
approved `vpn` binary against its hash, atomically replaces `/usr/local/bin/vpn`,
and verifies the hash again. No Monero archive is downloaded and `monerod` is
never touched.

When Monero is affected, the worker runs the guarded service workflow:

1. **Check the node:** verifies that the node's settings still match the
   reviewed hash, checks `/proc/<pid>/exe` against `/usr/local/bin/monerod` so
   a stopped or externally replaced `monerod` refuses the update while it can
   still be canceled, and runs any read-only host-step preconditions.
2. **Download and verify release files (binary upgrades and repairs only):**
   checks floor free space before downloading, takes
   `monero-linux-x64-vVERSION.tar.bz2` from `/home/vpn/releases` or downloads
   it over Tor, verifies its pinned SHA-256, extracts only `monerod`, and
   records the extracted binary's SHA-256. Skipped when Monero is affected only
   by `host_services` at the same version on a non-repair update.
3. **Check free space:** counts each filesystem once across staging,
   `/var/lib/monero`, and `/usr/local/bin` (1024 MiB floor plus the staged
   `vpn` binary size and, when upgrading Monero, the staged `monerod` size). A
   refusal leaves `monerod` untouched; before host changes begin, staged files
   are discarded and the update can be canceled.
4. **Prepare services and Stop monero:** records `host_changes_begun` before
   writing `/etc/systemd/system/monerod.service.d/90-vpn-update.conf`
   (`ConditionPathExists=/run/vpn/update-allow-monero` and `Restart=no`),
   reloads systemd, and stops `monerod.service`, requiring `MainPID=0`,
   `ControlPID=0`, `ActiveState=inactive`, and `Result=success`.
5. **Install new files (binary upgrades and repairs only) and host steps:**
   when upgrading Monero, re-verifies the staged `monerod` hash, atomically
   replaces `/usr/local/bin/monerod` (mode `0755`), and verifies the installed
   hash. No data directory (`/var/lib/monero`) is copied back, deleted, or
   restored. Any listed `host_steps` then run in order while affected services
   are stopped and guarded.
6. **Start and check monero:** durably records that `monerod` may have run
   before writing `/run/vpn/update-allow-monero`, starts `monerod.service`,
   immediately removes the permit file, and polls loopback RPC `get_info` on
   `127.0.0.1:18081` until `monerod` runs the installed inode and reports
   `status: "OK"`, `mainnet: true`, `nettype: "mainnet"`, and the exact target
   version (`X.Y.Z.W` or `X.Y.Z.W-release`). Chain synchronization is normal
   runtime progress and does not block readiness.
7. **Finish VPN update:** re-checks the running `monerod` inode, verifies and
   atomically replaces `/usr/local/bin/vpn`, verifies `/usr/local/bin/vpn`,
   removes the temporary systemd guard drop-in, reloads systemd, marks the
   update complete, and removes any staged component files.

An update does not touch Tor or SSH and does not request a host reboot. A
`vpnd` still in memory after completion refuses its next request and exits,
and the socket starts the new program.

A new review first removes every earlier review's record, the files of
earlier reviews that never became an update and the folder of a review that
was stopped. The folders of updates stay. Every installed node's review does
this, so a later release keeps everything its update needs inside its own
job's folder, makes no other folder there named by a 64 character digest or
starting with `prepare-`, and needs no review record after Start.

Once `host_changes_begun` is saved (before the first service guard on a Monero
update, or before the first host step or replacing `/usr/local/bin/vpn` on a
base-only update), cancellation is refused, and completion or repair is required
instead. On a Monero update, any failure after host changes begin quarantines
`monerod` (keeps the guard in place and stops `monerod.service`). Because
permits live under `/run`, a reboot closes the gate so an unverified binary
cannot start independently of recovery. An uncertain start interrupted by a
reboot or crash is checked against the surviving process; if absent, the worker
records `start_interrupted` and requires an explicit Continue/Retry.

A failed update waits for an explicit Retry (or Continue for an interrupted
start), which uses the same approved release and preserves `may_have_run`
history. After a restart of the machine, the launcher hands an unfinished
update that has not failed to its worker again. Corrective releases must
acknowledge the exact failed release in `recovery_from` and the observed
installed version combination in `sources`. A corrective worker reads the
retained `result.json` chain from earlier failed updates to inherit their
`affected` services, `may_have_run` history, and `host_changes_begun`
boundary. A corrective release is not a generic force-update or rollback
option.

## Installed vpnd and later releases

`vpnd` and the launcher on a node are older than the worker of every update
they start. They read only these fields of the job record: `schema`,
`review.digest`, `review.manifest.version`, `job_id`, `worker_hash`,
`config_hash`, `phase`, `step`, `error` and `host_changes_begun`. The
installed side writes `job_id` and `accepted` at Start, and the worker writes
`ended` when the update completes. They act on three phase words, `failed`,
`complete` and `canceled`, and treat any other as work in progress. Retry only
sets `phase` to `retry`, and the worker decides where to resume. Cancel sets
`phase` to `canceled`, the step text and `ended`. Both remove `error`,
`failure`, `next` and `advice`, write `updated` and keep every other field as
the worker wrote it. A worker may add fields, phases and steps, but must keep
these meanings for as long as its plan admits a source with this `vpnd`.

For Node Updates only, `vpnd` also passes `steps`, `step_number`,
`step_starts`, `step_ends`, `failure`, `next` and `advice`, each only in a
shape it can read, and the last three only with an error. `step_starts` and
`step_ends` hold when each listed step began and ended, no more entries than
steps, none more than a minute ahead of the node's clock, no end before its
start, and no end for a step that has not begun. `advice` is at most 400
characters of printable text and line breaks, its last part, after an empty
line, the sentence that names the button. A worker sends `next` and `advice`
together. `next` is `continue`, `retry` or `cancel`, the button the advice
names, and `cancel` only before host changes began. Each value keeps its
meaning in every release. A later worker may add failure codes and `next`
values: `vpnd` passes them, and a screen that does not know the value, or did
not get both, uses its own release's next step and words for the failure. The
screen scrolls the list, so a worker may list as many steps as it needs.

Once a job exists, the launcher, Retry and Cancel no longer check the Debian
version or read the node configuration. They hand the job to the worker, which
makes its own checks. A later worker can therefore change either part way
through an update and still be resumed.

`vpnd` likewise ignores plan fields and `host_services` names it does not
know, accepts component versions in later safe formats so a repair can be
reviewed after a partial update, and still enforces exact source, newer-version
and recovery checks (and refuses component downgrades when both versions use a
format it knows). The worker reads the approved plan bytes in full and refuses
a plan it does not completely understand. A plan with a later `protocol` number
than `vpnd` knows is refused with "this release needs a newer VPN first, see
its release notes". A plan with an earlier number, such as a plan of the
Bitcoin and Lightning node on a base node, is refused with "this release was
made for an older VPN and cannot update this node". A plan that names a
`bridge` the node can install first gets neither sentence. The node is told to
install that release first. A corrective worker reads the failed update's
retained record, `result.json` in that update's folder.

## Limits

Local tests exercise release admission, approval identity, selected tar
members, pinned-hash staging, durable replacement, shared locking, service
guard/stop/start/health checks, quarantine, repair-chain inheritance, and
interruption before and after worker side effects. They simulate process loss
and reboot, but do not prove native systemd behavior, upstream database
migrations, or a released artifact's signature.

This worker does not yet implement Debian package migrations, automatic
database restoration, replacement of the pinned release key, or
reboot-requiring host changes. Those need explicit release operations and
their own validation.