# Updating Your Node

An update installs a new release of vpn, together with the tested Monero
(`monerod`) version when the optional Monero add-on is installed. On a
base-only node, an update replaces only `vpn` and never downloads or touches
Monero. You review every update and approve it in the TUI. Nothing is
installed without your approval.

## Before you update

- If the Monero add-on is installed, `monerod` should be running. If an update
  changes Monero and `monerod` is stopped or running a different executable,
  the update stops at its first check before changing anything and tells you
  to start or restart `monerod` on **System**.

## How to update

1. Open **System → Updates → Node Updates**. It shows the newer release as
   "Available", or "No update available."
2. Select **Review**. The node downloads the release through Tor and checks
   its signature. Then it shows the current and new version of vpn (and of
   Monero when installed), the release's summary, and whether Monero will
   restart.
3. Select **Install** to approve it. On a base-only node (or a `vpn`-only
   release), the update checks the node and free space, then replaces `vpn`.
   When Monero is upgraded, the update stages and verifies the new `monerod`
   archive over Tor before stopping `monerod`, installs the new binary, starts
   `monerod` and verifies its local RPC health and version, then replaces
   `vpn`. Your blockchain database and Tor hidden service address are kept.
4. You can close the screen while the update runs. It continues, and the
   screen shows it again when you come back. While it runs, the node holds
   off restarts. Debian's daily restart waits, and **Reboot** is refused. A
   restart from your provider's panel may cut the power instead. A 3-step
   `vpn`-only update continues by itself when the node is back; if a Monero
   service start was interrupted, select **Continue** when the node is back.
5. When the screen says "Update complete.", select **Relaunch** to open the
   new version.

## Updating from files

You can bring a release's files to the node yourself, so it downloads no
release file from GitHub. Use this to check each release on your own
computer first, or when GitHub does not answer over Tor. The node checks the
files exactly as it checks a download.

Put the release's three files in `/home/vpn/releases`, the releases folder
the install made. Either download them on the node, logged in as `vpn`:

```bash
VERSION="X.Y.Z"
cd ~/releases
curl --socks5-hostname 127.0.0.1:9050 -fsSLO "https://github.com/virtpriv/node/releases/download/v${VERSION}/vpn-${VERSION}-x86_64.tar.gz"
curl --socks5-hostname 127.0.0.1:9050 -fsSLO "https://github.com/virtpriv/node/releases/download/v${VERSION}/vpn-${VERSION}-manifest.txt"
curl --socks5-hostname 127.0.0.1:9050 -fsSLO "https://github.com/virtpriv/node/releases/download/v${VERSION}/vpn-${VERSION}-manifest.txt.asc"
```

Or copy them from your own computer, after checking them there as in
[Verify on your own computer instead](verifying.md#verify-on-your-own-computer-instead):

```bash
scp vpn-X.Y.Z-x86_64.tar.gz vpn-X.Y.Z-manifest.txt vpn-X.Y.Z-manifest.txt.asc vpn@YOUR_SERVER:releases/
```

Node Updates then shows the release as "Available" with "In your releases
folder.", and the review says the release comes from that folder. All three
vpn files must be there. With one or two the review is
refused and names the file that is missing. If a check fails while a copy is
still running, review again when it ends.

The node reads the release key from this repository and from
keys.openpgp.org. If neither gives the key, it uses `ripsline.asc` in the
releases folder, if you put a copy there. Save it under that name as in
[Release Verification](verifying.md). The review then says the key server was
not reached.

An update that upgrades Monero also takes `monero-linux-x64-v<version>.tar.bz2`
from `/home/vpn/releases` when it is there, instead of downloading it through
Tor. The file must match the exact SHA-256 hash pinned in the new release; a
mismatch stops the update before anything changes on the machine.

After an update is complete and you relaunch, vpn removes its own release
files that are not newer than the version now running, and (when Monero is
enabled) Monero archives of the pinned version or older. Newer ones and other
files stay, `ripsline.asc` too. If the folder is missing, make it again,
logged in as `vpn`:

```bash
mkdir -m 700 ~/releases
```

## If an update stops

A failed step shows its error under the step, and for the cases vpn knows,
the next step to take:

- **The update was interrupted, for example by a restart:** shown without an
  error; select **Continue**.
- **`monerod` is not running, or not running its installed version:** select
  **Cancel update**, start or restart `monerod` on **System**, then review
  again.

For any other failure the screen says whether the update changed anything:

- **Nothing was changed:** select **Retry**, or **Cancel update** to leave
  the node as it was.
- **The update may have changed this machine:** select **Retry**. Cancel is
  no longer offered, because the update must finish or be repaired.

If the screen says "The update is not running. Retry continues it.", select
**Retry**. Press `l` to read the update log. If an update stopped `monerod`
and failed before completing, `monerod` stays stopped until the update
continues.

## How updates are checked

- **The vpn release:** signed with the same release key you checked at
  install, with the pinned fingerprint
  `AFA0 EBAC DC9A 4C4A A7B0  154A C97C E10F 170B A5FE`. The node reads the
  key both from this repository and from keys.openpgp.org, so a revocation
  published in either place is seen. A signature from a revoked key is
  refused. If the keyserver cannot be reached, the review says "Key server
  not reached. A new key revocation would be missed."
- **Monero (`monerod`):** checked against the exact SHA-256 archive hash the
  new release pins and its signed plan names, just as during installation.
  The maintainer checks upstream's clearsigned `hashes.txt` against
  binaryFate's PGP key with `go run ./cmd/pincheck` before pinning a version.
- **Which release:** the node offers the newest stable release, from GitHub's
  latest release or your releases folder, and remembers GitHub's answer for
  up to a day. Release candidates are never offered by themselves.
- **Older nodes:** a node that is several releases behind is guided through
  them one at a time, each one its own reviewed update.

## Testing a release candidate

On a test node only, open **System → Settings → Test release** and enter the
exact release tag of the candidate. This selects one update. If that
release's files are in your releases folder, they are used. Normal updates
keep offering stable releases only.

## What an update does not do

An update does not install or remove Debian packages, restore databases, or
restart the server. Debian's own security updates continue separately, see
[Running Your Node](running.md#updates-and-restarts).

Do not upgrade Debian to a new major version yourself. Updates need Debian 13,
so a node you upgraded takes no further update.

How releases and updates work inside is in [Releasing](releasing.md).