# Monero Node Add-On Guide

The optional Monero add-on runs a pruned Monero mainnet daemon (`monerod`)
routed exclusively through Tor, with a Tor v3 hidden service so your phone or
laptop wallet can connect privately to your own node from anywhere.

The node holds no wallet, seed phrase, or keys. Your wallet stays on your
phone or computer and uses the node to sync the blockchain and broadcast
transactions over Tor.

## Requirements

- A finished Virtual Private Node installation with Tor active.
- At least **150 GiB of free disk space on `/var/lib`**. A pruned Monero
  mainnet blockchain takes roughly 105 GiB and grows by about 10–12 GiB per
  year; the rest is headroom for LMDB database resizes, logs, and Debian
  updates.
- The base installer enforces no storage requirement. The Monero add-on checks
  free space before changing anything on the machine and refuses cleanly if
  space is short.

## Step 1. Install Monero on Your Node

1. SSH into your Node as `vpn`.
2. Open the **Add-On** section in the sidebar.
3. Select **Monero** and press Enter.
4. Review the summary and select **Proceed**.

The node downloads `monero-linux-x64-v0.18.5.5.tar.bz2` through Tor and checks
it against the SHA-256 hash pinned in this release of vpn. You can leave the
tab while installation runs in the background; reopening it attaches to the
running job.

To bring the archive yourself instead of downloading through Tor:

1. Download `monero-linux-x64-v0.18.5.5.tar.bz2` from
   [getmonero.org](https://www.getmonero.org/downloads/) and verify it against
   the GPG-signed `hashes.txt` (or run `go run ./cmd/pincheck` in this
   repository).
2. Copy the file into `/home/vpn/releases/` on your Node before pressing
   **Proceed**.
3. The node uses your file only if it matches the pinned SHA-256 hash. A file
   that does not match stops the installation before anything changes on the
   machine. Once Monero is enabled, the TUI removes the used archive.

## Step 2. Wait for Blockchain Sync

Open **Add-On → Monero** to watch sync progress, block height, peer counts,
and database size.

Because all `monerod` traffic goes through Tor, initial sync takes longer than
over clearnet (typically several days depending on CPU, disk speed, and Tor
circuit bandwidth). Your node stays usable while syncing; you can check
progress at any time in the TUI.

## Step 3. Connect Your Phone or Laptop Wallet

Once Monero is installed, open **Add-On → Monero → Wallet Connection** to view
the connection credentials:

- **Tor Onion Host:** your node's 56-character `.onion` address
- **Port:** `18089`
- **Username:** `vpn`
- **Password:** hidden by default; select **Show Password** to reveal it

Configure your wallet as a remote node over Tor:

- **Cake Wallet (iOS / Android):** enable Tor (built-in Tor or Orbot), add a
  new Monero node with `<onion-host>`, port `18089`, username `vpn`, your
  password, and leave **Use SSL** switched off.
- **Feather Wallet (Linux / macOS / Windows):** in **Settings → Network →
  Node**, add `<onion-host>:18089` with your username and password and ensure
  Tor routing is enabled.
- **Monero GUI / `monero-wallet-cli`:** connect through your local Tor SOCKS5
  proxy (`127.0.0.1:9050`) to `<onion-host>:18089` with `--daemon-login` and
  `--daemon-ssl disabled`.

Leave TLS/SSL disabled in your wallet's node settings: Tor v3 hidden services
authenticate and encrypt the connection end-to-end by design.

## Updating Monero

New `monerod` versions are delivered through **System → Updates → Node
Updates** alongside vpn releases. See [Updating Your Node](updating.md).

- **Data and hidden service stay intact:** upgrades replace only
  `/usr/local/bin/monerod`. Your pruned blockchain in `/var/lib/monero`, RPC
  password, and `.onion` address are untouched.
- **Brief restart only when Monero changes:** `vpn`-only releases do not
  restart `monerod`. When a release bumps Monero, the review screen shows
  `Monero: <old> → <new>` and warns that Monero restarts during the update.
- **Keep `monerod` running before updating:** the updater verifies the running
  `monerod` process before changing anything. If `monerod` is stopped, start
  it under **System → Services** first.
- **Bringing the archive yourself:** you can copy
  `monero-linux-x64-v<version>.tar.bz2` into `/home/vpn/releases/` before
  installing an update; the updater checks it against the pinned SHA-256 hash
  before stopping `monerod`.

## Privacy & Security

- **Tor-only outbound traffic:** `monerod` runs with `proxy=127.0.0.1:9050`
  (without DNS leaks), `tx-proxy=tor,127.0.0.1:9050,16`,
  `p2p-bind-ip=127.0.0.1`, `hide-my-port=1`, `no-zmq=1`,
  `disable-dns-checkpoints=1`, and `check-updates=disabled`. On a home
  connection, your ISP sees Tor traffic, not Monero.
- **No open firewall ports:** the nftables firewall remains SSH-only. Neither clearnet P2P nor
  RPC is exposed to the internet, and no `--anonymous-inbound` P2P hidden
  service is published.
- **Debian's Tor configuration stays untouched:** the hidden service is
  registered via Debian's `/run/tor/control` socket with a root-only Ed25519
  v3 key under `/var/lib/vpn/private/`, so `/etc/tor/torrc` remains Debian's
  own file and all base Promises checks continue to pass.
- **Restricted RPC for remote wallets:** port `18089` runs in restricted mode
  with HTTP Digest authentication. Local admin RPC (`127.0.0.1:18081`) is
  bound to loopback only and never forwarded over Tor.
- **Hardened systemd service:** `monerod` runs as a dedicated unprivileged
  `monero` system user with `ProtectSystem=strict`, `PrivateTmp=yes`,
  `NoNewPrivileges=yes`, and write access limited to `/var/lib/monero` and
  `/var/log/monero`.

## Service Control and Troubleshooting

- **Start, stop, restart, and logs:** once Monero is enabled, `monerod`
  appears alongside `tor` under **System → Services**. Press `a`, `s`, `r`, or
  `l` on the `monerod` row.
- **Tor onion address unavailable:** the `vpn-monero-onion.service` oneshot
  unit re-registers the hidden service whenever `tor@default.service` starts
  or restarts. Inspect it with `systemctl status vpn-monero-onion.service`.
- **Installation refused due to residue:** if an earlier install failed after
  creating files or accounts on the machine, retained-state recovery is not
  supported. Inspect `/var/log/vpn.log` and `journalctl -t vpnd`.