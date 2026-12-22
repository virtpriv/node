## Release Verification

Install a release only after you have checked its signature and its checksum.
The steps below install vpn on a fresh Debian 13 server and download the
release and its signing key through Tor.

After installation, the node checks every later release itself, with the same
key and checksum rules, when you select Review, before you can install it.
Managed release archives also contain `update.json`. Its integrity is covered
by the same signed archive checksum. The node verifies that plan before it
shows the review. See [Updating Your Node](updating.md).

Use these steps for `v0.8.0` and later releases. The `v0.7.0` candidates are
test builds of the retired Bitcoin and Lightning node, and releases up to
v0.6.3 ship a program called rlvpn, neither is installed with these steps.

### 1. Install Tor

Log in to the fresh server and open a root shell (`sudo -i` if you logged in as
another account), then run:

```bash
apt-get update
apt-get install -y tor gnupg curl ca-certificates
```

These packages come from Debian's mirrors over the normal internet, because Tor
is not on the server yet. The downloads below go through Tor. The installer
later restarts Tor and checks it. Before it does, it refreshes Debian's
package list and installs its base tools over the normal internet once more,
as listed in the README under
[Privacy & Network Traffic](../README.md#privacy--network-traffic).

### 2. Check that Tor works

```bash
curl --socks5-hostname 127.0.0.1:9050 -fsSL https://check.torproject.org/api/ip && echo
```

The answer must contain `"IsTor":true`. If Tor is still starting, wait a minute
and run it again.

### 3. Download the release and the signing key

Set `VERSION` to the release you install, without the `v`:

```bash
VERSION="X.Y.Z"
cd /root
curl --socks5-hostname 127.0.0.1:9050 -fsSLO "https://github.com/virtpriv/node/releases/download/v${VERSION}/vpn-${VERSION}-x86_64.tar.gz"
curl --socks5-hostname 127.0.0.1:9050 -fsSLO "https://github.com/virtpriv/node/releases/download/v${VERSION}/vpn-${VERSION}-manifest.txt"
curl --socks5-hostname 127.0.0.1:9050 -fsSLO "https://github.com/virtpriv/node/releases/download/v${VERSION}/vpn-${VERSION}-manifest.txt.asc"
curl --socks5-hostname 127.0.0.1:9050 -fsSL -o ripsline.asc "https://keys.openpgp.org/vks/v1/by-fingerprint/AFA0EBACDC9A4C4AA7B0154AC97CE10F170BA5FE"
gpg --import ripsline.asc
```

If the keyserver cannot be reached, the same public key is kept in this
repository as [`keys/ripsline.asc`](../keys/ripsline.asc):

```bash
curl --socks5-hostname 127.0.0.1:9050 -fsSL -o ripsline.asc "https://raw.githubusercontent.com/virtpriv/node/main/keys/ripsline.asc"
gpg --import ripsline.asc
```

### 4. Verify the signature

```bash
gpg --verify "vpn-${VERSION}-manifest.txt.asc" "vpn-${VERSION}-manifest.txt"
```

A good result names the project key as the primary key:

```text
gpg: Good signature from "..."
Primary key fingerprint: AFA0 EBAC DC9A 4C4A A7B0  154A C97C E10F 170B A5FE
```

The line `using ... key` may show a different key, a signing subkey of the
project key. That is expected. The primary key fingerprint is the one to
compare.

Do not install the release if gpg prints
`WARNING: This key has been revoked by its owner!` or
`WARNING: This subkey has been revoked by its owner!`. gpg still reports
"Good signature" in both cases, so read the whole output. A warning that the
key is not certified with a trusted signature is normal for a key you imported
yourself.

### 5. Verify the checksum

```bash
sha256sum --check --ignore-missing "vpn-${VERSION}-manifest.txt"
```

It must print the archive's name and `OK`, for example
`vpn-X.Y.Z-x86_64.tar.gz: OK`. Stop if it prints anything else.

### 6. Install

```bash
tar -xzf "vpn-${VERSION}-x86_64.tar.gz" vpn
./vpn version
```

`./vpn version` prints the version you downloaded. Then start the installer.
It copies itself to `/usr/local/bin/vpn`:

```bash
./vpn install
```

To install without screens, pass the login password you want for `vpn` (at least
16 characters) via `--password-file`:

```bash
./vpn install --unattended --password-file /path/to/password
```

Use `--password-file -` to read the password from stdin instead of a file. Once
the `vpn` account step has been recorded, continuing an unattended install with
`sudo vpn install --unattended` does not need `--password-file` again.

Once installation starts, it runs in a background systemd service
(`vpn-install.service`), so an SSH disconnect or `Ctrl+C` detaches without
interrupting the install. To re-attach and watch progress, or to continue after
a failed step, run `./vpn install` (before step 1 finishes) or:

```bash
sudo vpn install
```

### Verify on your own computer instead

You can run steps 3 to 5 and the `tar` line of step 6 on your own computer.
Leave out `cd /root` and use an empty folder of your own. Then copy `vpn` to
the server (for example with `scp`) and run `./vpn install` there as root. On
your own computer the downloads go through Tor only if you run Tor locally (for
example on port 9050, or Tor Browser's port 9150) and pass `--socks5-hostname`.