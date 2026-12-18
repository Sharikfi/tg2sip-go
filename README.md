# tg2sip-go

Make and receive Telegram calls on a desk phone or softphone. The gateway uses a **Telegram user account** for calls. A separate admin bot manages phones, speed dial and voicemail greetings. One gateway handles one Telegram call at a time.

[Ubuntu installation](#production-deployment-on-ubuntu-2404-lts) · [Local setup](#quick-start-with-docker-compose) · [Register a phone](#4-register-the-phone) · [Numbers](#phone-numbers) · [Admin bot](#5-docker-admin-bot) · [Incoming calls](#choose-which-phone-rings-for-incoming-telegram-calls) · [Voicemail](#voicemail-and-message-indicator) · [Speed dial](#per-account-speed-dial) · [Personal accounts](#optional-personal-telegram-accounts) · [Development](#development)

## Phone numbers

The included Ubuntu Asterisk configuration uses these numbers:

| Dial | Purpose |
| --- | --- |
| `101`-`199` | Call a registered SIP phone. `101` is the initial account. |
| `600` | Test audio with the local echo service. |
| `700`-`799` | Call a Telegram contact saved for this phone. |
| `8000` | Call back the last incoming Telegram caller. |
| `8001` | Listen to this phone's voicemail. Press `#` to skip a recording. |

## How calls work

- **SIP → Telegram:** dial a phone number, username or known user ID through the gateway. The PBX receives `180 Ringing` while Telegram connects, not an early `200 OK`. An unanswered call gets `480`; a second call gets `486`.
- **Telegram → SIP:** route permitted callers to extensions or SIP URIs. The gateway waits for the SIP destination to answer before accepting the Telegram call. With no inbound routes, all incoming Telegram calls are declined.
- **Media:** two-way audio and optional one-way video from a camera or file to Telegram. Go handles SIP/RTP (Diago/sipgo), MTProto signaling (gotd), routing and control. NTgCalls handles the Telegram key exchange and encrypted media through cgo. The gateway terminates both media legs; Telegram encryption does not extend to the PBX.

## Quick start with Docker Compose

The [default stack](docker-compose.yml) targets **Linux with host networking**. It includes the gateway and a loopback NATS broker, **not a PBX**. Have a SIP registrar such as Asterisk ready. For a private Docker Desktop lab, see [Local echo test](#local-echo-test).

### 1. Prepare local files

From the repository root, on first setup only:

```sh
mkdir -p config sessions
cp -n .env.example .env
cp -n config.example.yaml config/config.yaml
chmod 600 .env
chmod 700 sessions
```

The container runs as UID 1000. Make sure it can read the YAML and write the session directory. On Windows, use `New-Item -ItemType Directory -Force config,sessions` and `Copy-Item` for the two examples **only if the destinations do not exist**.

### 2. Configure Telegram and SIP

Sign in at [my.telegram.org](https://my.telegram.org/apps), open **API development tools** and create an application if necessary. Copy **App api_id** and **App api_hash** into `.env`. These are not BotFather credentials.

```dotenv
TG_API_ID=123456
TG_API_HASH=replace_with_your_app_api_hash
TG_FORWARD_USER_ID=

SIP_USERNAME=tg2sip
SIP_PASSWORD=replace_with_the_pbx_endpoint_password
SIP_DOMAIN=127.0.0.1
SIP_REGISTRAR=127.0.0.1:5060
SIP_BIND_ADDRESS=127.0.0.1
```

Use the actual credentials from your PBX. `SIP_DOMAIN` supplies the host for bare extension routes; `SIP_REGISTRAR` is the registration server and defaults to the domain. `127.0.0.1` assumes the PBX is in the same network namespace. For a remote PBX, bind to a reachable local interface and restrict inbound SIP/RTP to trusted peers. Do not expose the gateway as a public SIP trunk.

A softphone needs **its own PBX extension and password**, not the gateway's credentials. Configure its server, port and transport to match the PBX. The gateway defaults to UDP `5062`, RTP/RTCP `4000-4100`, and PCMA/PCMU. Its SIP port is not a registrar for softphones.

### 3. Choose who can call

Edit `telegram.inbound_routes` in `config/config.yaml`. Replace the empty map, leaving the other Telegram settings intact:

```yaml
  inbound_routes:
    "123456789": "600"
    "@example_user": "101"
    "+12025550123": "sip:desk@pbx.example.org"
```

Keys are checked in this order: numeric user ID, username, phone number resolved to a user ID, then `"*"`. Prefer a numeric ID for access control. **`"*": "600"` lets every Telegram caller reach extension 600.** Use it only for an intentional catch-all, and never point it at an unrestricted outbound dial plan.

### 4. Build, check and sign in

```sh
docker compose build gateway
docker compose run --rm --no-deps gateway check
docker compose run --rm --no-deps gateway auth
```

`check` validates configuration and loads NTgCalls. It does not log in or test SIP registration. Run `auth` in an interactive terminal, without `-T`:

1. Enter the gateway account's phone number with the country code and `+`.
2. Enter the Telegram **two-step verification password**, or press Enter if disabled. Password input is hidden.
3. Enter the one-time login code when prompted. The code may be visible in the terminal. Never share the terminal transcript, code or password.

A successful login can return to the prompt without a success message. Check the exit status (`$LASTEXITCODE` in PowerShell, `$?` in a POSIX shell). The default session is `sessions/gateway.gotd.json`. Treat it like a password. Keep it out of Git, issue reports and container images. Do not share the same session between running instances.

The MTProto device model is `tg2sip` for both `auth` and `serve`. Telegram may show the registered application name separately. Rebuild and recreate the container after a code change; keep the session file. Do not sign in again just to change the device label.

### 5. Start and verify

```sh
docker compose up -d
docker compose ps
curl -fsS http://127.0.0.1:8080/readyz
```

`/healthz` checks the HTTP service. `/readyz` returns `200` when Telegram is authorized and SIP is registered, otherwise `503`. On Asterisk, `asterisk -rx 'pjsip show contacts'` should show a contact for the gateway. Stop with `docker compose down`; the bind-mounted session persists.

## Production deployment on Ubuntu 24.04 LTS

Use a dedicated **amd64 or arm64** server and root or a trusted sudo user with UID `1000` (the UID of both containers). Prefer a VPN to the phone's LAN. Example: the VPS owns `10.77.0.1` on WireGuard and the phone's router routes that address through the tunnel. Verify the VPN interface comes up before Docker after reboot. For direct public IPv4 access use **only** the `--direct` procedure below. Never bind to `0.0.0.0`. Docker published ports can bypass UFW; also restrict UDP 5060 and 10000-10011 at the provider firewall. Do not expose NATS or HTTP.

This is a standalone stack with Asterisk, NATS, the gateway and the admin bot. Do not start the default Compose file alongside it. No files from a previous installation are required.

### 1. Install Docker and clone the project

On a fresh Ubuntu 24.04 host, run as root (omit `sudo` if unavailable) or the sudo user above:

```bash
sudo apt update
sudo apt install -y ca-certificates curl git openssl
sudo install -m 0755 -d /etc/apt/keyrings
sudo curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
sudo chmod a+r /etc/apt/keyrings/docker.asc
sudo tee /etc/apt/sources.list.d/docker.sources >/dev/null <<'EOF'
Types: deb
URIs: https://download.docker.com/linux/ubuntu
Suites: noble
Components: stable
Signed-By: /etc/apt/keyrings/docker.asc
EOF
sudo apt update
sudo apt install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
sudo systemctl enable --now docker
sudo docker compose version
sudo install -d -m 700 -o "$USER" /opt/tg2sip-go
git clone https://github.com/Sharikfi/tg2sip-go.git /opt/tg2sip-go
cd /opt/tg2sip-go
git rev-parse HEAD
```

### 2. Generate private configuration once

Choose **one** installation mode. The installer fills `.env` from `.env.example` and generates matching SIP credentials for the gateway and Asterisk. Do not copy `.env.example` manually. Existing nonempty configuration files are never overwritten. The legacy `VPN_IP` variable is the server bind address in both modes.

**Direct IPv4 without a VPN** (root, dedicated Ubuntu host, static home WAN): first restrict inbound UDP 5060 and 10000-10011 at the provider to the home WAN `/32`. Keep SSH access separate. Replace the first example IP with the public IPv4 assigned to the VPS and the second with the phone network's public egress IPv4. This does not encrypt SIP or audio.

```bash
cd /opt/tg2sip-go
apt install -y iptables iproute2
bash deploy/init-ubuntu.sh --direct 203.0.113.10 198.51.100.20
iptables -t raw -S PREROUTING | grep tg2sip-wan
```

Check for `DROP` on UDP 5060 and 10000:10011 to the server with the **negated** home source. This runs before Docker DNAT, without changing SSH or granting access through other firewalls. `/usr/local/sbin/tg2sip-wan` reapplies the rule before Docker starts; if it fails, Docker cannot start. Verify again after firewall reloads. If the WAN changes, stop the PBX and update the provider rule, remove the old iptables rule using its exact `-D` equivalent, edit `home` in the guard and run it again before starting the PBX. Use the server public IP instead of the VPN example in all remaining steps.

**VPN alternative** (root or UID 1000): replace `10.77.0.1` with the VPS private VPN IPv4 address.

```bash
cd /opt/tg2sip-go
bash deploy/init-ubuntu.sh 10.77.0.1
```

If the installer reports an error, stop here. Otherwise, edit the generated files one at a time:

```bash
nano .env
```

```bash
nano config/config.yaml
```

Set `TG_API_ID` and `TG_API_HASH` from [Telegram API development tools](https://my.telegram.org/apps). Keep the generated gateway password. To accept incoming calls, replace `inbound_routes: {}` under `telegram:` with the following, using the allowed caller's real Telegram ID. Leave it empty for outbound only.

```yaml
  inbound_routes:
    "123456789": "101"
  outbound_routes: {}
```

### 3. Authenticate, start and verify

Run from `/opt/tg2sip-go`. Docker selects Linux amd64 or arm64 and pulls the gateway with NTgCalls from GHCR. No compiler is required. Starting with v1.0.1, [GitHub Releases](https://github.com/Sharikfi/tg2sip-go/releases) contain only the two binaries per architecture and SHA256SUMS, not Docker archives. For a non-Docker installation, `bash deploy/download.sh binary` verifies and installs `.local/tg2sip`; install NTgCalls 3.0.7 and its shared dependencies separately. Define `dc` again in each new shell. Never print the expanded Compose configuration or share login codes. Stop any old gateway using the same Telegram account before cutover.

```bash
cd /opt/tg2sip-go
dc() { sudo docker compose --env-file .env -f deploy/ubuntu.yaml "$@"; }
dc config --quiet
dc up -d --wait pbx nats
dc pull gateway
```

The Ubuntu installer generates `HTTP_TOKEN` because the control server listens on all interfaces inside Docker. Keep the host port bound to loopback. If an older installation reports `non-loopback listen requires a bearer token`, run this from the project root with `dc` defined. It fills only an empty token and preserves the Telegram session.

```bash
sed -i -E '/^HTTP_TOKEN=[[:space:]]*$/d' .env &&
{ grep -q '^HTTP_TOKEN=' .env || openssl rand -hex 32 | sed 's/^/HTTP_TOKEN=/' >> .env; }
dc up -d --no-deps --force-recreate gateway
curl -fsS --retry 5 --retry-all-errors --retry-delay 2 http://127.0.0.1:18080/readyz
```

#### Resume after downloading the image or a failed login

If `dc pull gateway` already succeeded, skip the download. In a new root SSH shell, first run:

```bash
cd /opt/tg2sip-go
dc() { docker compose --env-file .env -f deploy/ubuntu.yaml "$@"; }
```

`check` validates configuration and NTgCalls, not the Telegram login. For first login or a failed attempt, stop only the gateway and run the following in a private interactive terminal. Stop on any error.

```bash
dc stop gateway
dc run --rm --no-deps gateway check
```

```bash
dc run --rm --no-deps gateway auth
```

Enter the international phone number, the Telegram **two-step verification password** (Enter only if disabled), then the fresh login code. `invalid password` means the two-step password was rejected. For `AUTH_RESTART`, restart the login with the same `auth` command and use a new code. Do not loop on errors; respect any Telegram wait time. Never share the terminal transcript. A successful login may return silently; `echo $?` immediately afterwards should print `0`.

For optional `subscriber_sessions`, also run `dc run --rm --no-deps gateway auth -subscriber 102` for each configured phone before starting the gateway. Do not repeat authorization on ordinary restarts.

```bash
dc up -d gateway
dc ps
curl -fsS --retry 5 --retry-all-errors --retry-delay 2 http://127.0.0.1:18080/readyz
```

Expect `OK`. If not, inspect `dc logs --tail 20 gateway` privately. Start the admin bot in step 5.

### 4. Register the phone

On the ATCOM enable registration. For `--direct`, use the VPS public IPv4 or a DNS-only A record pointing to it. For VPN, use the server's VPN address. Set port `5060`, UDP, SIP user and authentication ID `101`, codecs PCMA/PCMU. Use **only** the password under `[phone-auth]` in `.local/pbx/pjsip.conf`, not the gateway password. Inspect it privately. Save and check that `dc exec pbx asterisk -rx 'pjsip show contacts'` lists both `101` and `tg2sip`. Dial `600` for echo, then save a real contact with `dc exec gateway tg2sip dial set 101 701 @example_user` and dial `701`. Test incoming calls, hangup and `8000` separately.

### 5. Docker admin bot

Create a bot with `@BotFather` (`/newbot`). Edit `.local/bot.env` privately. Set `BOT_TOKEN`, `BOT_ADMIN_ID` (your personal numeric Telegram ID) and `SIP_HOST` (the IPv4 address phones use). Only that user's private chat can issue commands. Use a dedicated bot without a webhook. No public HTTP port or Docker socket is needed.

For a fresh install with the gateway already authorized, run from `/opt/tg2sip-go` with `dc` defined above:

```bash
nano .local/bot.env
dc up -d --build
dc ps
```

This starts `pbx`, `nats`, `gateway` and `adminbot` with automatic restart. Only the small bot is compiled in a Docker build stage, not the gateway. To run without a bot, start only `dc up -d gateway`. After editing bot settings, run `dc up -d --force-recreate adminbot`.

#### Migrate from the old systemd bot

Run as root in a maintenance window. The first upgrade recreates Asterisk to attach its control socket volume. Wait for calls to end before proceeding. Keep the existing `.local/bot.env`, `.local/pbx/managed`, `sessions` and `.env`. Do not run the installer or authorize Telegram again.

```bash
cd /opt/tg2sip-go
git pull --ff-only
dc() { docker compose --env-file .env -f deploy/ubuntu.yaml "$@"; }
dc config --quiet
dc build adminbot
dc exec pbx asterisk -rx 'core show channels count'
```

Only after a successful build and zero active calls:

```bash
systemctl disable --now tg2sip-adminbot.service
mkdir -p sessions/speeddial
chown 1000 .local/bot.env .local/pbx/managed sessions/speeddial
chmod 600 .local/bot.env
dc up -d --wait pbx nats
dc up -d --force-recreate gateway adminbot
dc ps
curl -fsS --retry 5 --retry-all-errors --retry-delay 2 http://127.0.0.1:18080/readyz
dc exec pbx asterisk -rx 'pjsip show contacts'
```

Check the phone has re-registered. If the bot does not respond, inspect `dc logs --tail 20 adminbot` privately. Never run two polling processes with the same token. The bot runs as UID 1000 inside its container, without requiring a matching host login. It has privileged access to Asterisk via `pbx-run`, but only the speed dial subdirectory of `sessions` is mounted. Keep `bot-state` to preserve the language selection. Do not use `dc down -v` for routine updates.

#### SIP hangup behind Docker NAT

The Ubuntu installer sets the SIP address that phones use for in-dialog requests such as `BYE`. The PBX derives `local_net` from its connected Docker routes at startup so the gateway keeps using internal addresses. Phone endpoints use `rtp_timeout=8` as a fallback if a phone disappears without hanging up. Disable silence suppression on phones that stop sending RTP during quiet periods.

For an existing installation, back up `.local/pbx` first. Do not rerun the installer. In `.local/pbx/pjsip.conf`, add the following under `[udp]`, replacing the example address with the server IPv4 used by your phones. Replace any old static Docker `local_net` entry instead of duplicating it.

```ini
#include /run/asterisk/docker-net.conf
external_signaling_address=192.0.2.10
external_signaling_port=5060
```

Set `rtp_timeout=8` under each phone's `context=atcom` in that file and `.local/pbx/managed/*.conf`, not on the gateway. With no calls active, run `dc up -d --no-deps --force-recreate pbx` using the updated Compose file. Rebuild the bot with `dc up -d --no-deps --build adminbot` for future accounts. Check `dc exec pbx asterisk -rx 'pjsip show contacts'` and test hanging up from both ends.

#### Telegram menu

Send `/start` in the bot's private chat. Tap **Incoming calls** (Входящие звонки) to see the current route and choose one or two phones without selecting a language again. Opening the prompt does not change the route. Choose **Русский** or **English** to open the full menu in that language. Direct commands also work:

| Command | Result |
| --- | --- |
| `/new 102` | Choose a DND greeting language and create a SIP account (102-199). |
| `/dnd 102` | View or change the greeting: Russian, English or both. |
| `/inbound 101 102` | Ring both phones for the shared account's wildcard route. First answer wins. |
| `/inbound reset` | Restore the configured wildcard route. |
| `/set 101 701 @example_user` | Set shortcut 701 on phone 101. A known Telegram ID or +phone also works. |
| `/list 101` | Show the phone's saved shortcuts. |
| `/delete 101 701` | Remove the personal override. |

Delete messages containing SIP passwords after setup. Bot chats are not end-to-end encrypted. Creating a subscriber does not change the firewall or authorize a new Telegram session.

#### Choose which phone rings for incoming Telegram calls

Creating account `102` or using `/set` does not redirect incoming calls. `/set` controls outbound speed dial only.

With both the bot and gateway updated to support `/inbound`, open `/menu` → **Incoming calls** (Входящие звонки) and enter `102`, or send `/inbound 102` in the admin's private chat. Send `/inbound` to see the saved override (`config.yaml` means no override), `/inbound 101` to select 101, or `/inbound reset` to restore the YAML destination. The next matching call uses the new destination without a restart. The setting persists in `sessions/speeddial/.inbound`.

For parallel ringing, send `/inbound 101 102` or enter `101 102` in the **Incoming calls** prompt. This replaces the previous selection. Both registered phones ring together; the first answer cancels the other leg. If only one is registered, it rings alone. Both extensions can use `8000` to call back. Send `/inbound 102` to return to one phone. Use two distinct extensions (101-199) without personal session bindings. Upgrade the gateway, bot and `deploy/extensions.conf` together: the PBX reserves `9` followed by two three-digit extensions for the gateway only.

This changes only the shared Telegram account's existing `"*"` rule. It does not enable incoming calls, replace caller-specific routes or redirect personal sessions. Do not select an extension bound to a personal session. The extension must be registered to ring; check `dc exec pbx asterisk -rx 'pjsip show contacts'`.

**Gateway v1.0.1 and older bots:** the command is unavailable. To move an existing catch-all from 101 to 102, edit `config/config.yaml` under `telegram.inbound_routes`, changing only `"*": "101"` to `"*": "102"`. Do not add a wildcard to a restricted allowlist. When idle, run `dc restart gateway` and check `curl -fsS --retry 5 --retry-all-errors http://127.0.0.1:18080/readyz`. No new Telegram login is needed.

### Voicemail and message indicator

When a registered destination is busy, declines, returns SIP 480 or does not answer within 30 seconds, Asterisk plays the selected greeting. Phones may use the same response for DND and manual rejection. If two phones ring, the other phone can still answer. The first registered destination in the pair owns the mailbox. With neither phone registered, the call fails instead of recording.

After the beep, speak for up to two minutes. Hang up or press `#` to finish. Six seconds of silence also ends recording. The greeting language is independent of the bot interface. Use `/menu` → **DND language** or `/dnd 102` to change it. Existing accounts default to Russian followed by English.

Dial **8001** from the receiving SIP account. The unread count and message numbers use the same language as that phone's DND greeting (`/dnd 102` for extension 102). In bilingual mode the prompts play in Russian and English, but each recording plays only once. Unread messages play first, newest first. After that queue, you hear the remaining unread count (including zero), then messages already heard before this call. Press `#` to skip the current message in either queue. Skipped unread messages stay unread until played in full. Anyone with access to that SIP account can listen.

On the phone, enable MWI (Message Waiting Indicator) and set the voicemail key to `8001`. Asterisk sends unsolicited SIP NOTIFY with new and heard counts. The lamp clears after the last new message is heard. Some phones only show an envelope. The phone must be registered and accept unsolicited notifications.

Recordings and `.heard` markers live in the private `voicemail` Docker volume, not in Telegram. Older recordings without markers count as new. Back up this volume, monitor disk usage and do not run `dc down -v`. Messages are not automatically deleted.

**Upgrade:** Back up `.local/pbx` and the voicemail volume. In the endpoint section of each existing phone in `.local/pbx/pjsip.conf` and `.local/pbx/managed/*.conf`, add the following, replacing `102` with that phone's extension. Do not add these lines to the gateway or auth section.

```ini
mailboxes=102@tgvm
voicemail_extension=8001
```

Run `chmod +x deploy/voicemail.sh`. With the lines idle, run `dc up -d --no-deps --force-recreate pbx` and `dc up -d --no-deps --build adminbot`. Verify registrations with `dc exec pbx asterisk -rx 'pjsip show contacts'`. Leave a message, then dial `8001` from the recipient's phone and check the lamp before and after playback.

### Maintenance and rollback

Record the deployed Git SHA and image tag and securely back up `.env`, `.local`, `config` and `sessions` while stopped. Keep backups encrypted. For a new release, set `TG2SIP_VERSION=v1.0.1` in `.env` (replace with the published tag, without quotes). Compose and the download script use this version. In a maintenance window run `git pull --ff-only`, `dc config --quiet`, `dc pull gateway`, `dc run --rm --no-deps gateway check`, then `dc up -d --no-deps gateway`. Run `dc up -d --build adminbot` after bot changes. For a dial plan change, recreate the PBX and re-register the phones and gateway. Recheck readiness, contacts, echo and both call directions. To roll back, stop the services, switch a clean checkout to the recorded SHA with `git switch --detach <SHA>`, restore matching private files if needed, rebuild and repeat the start and verification steps. Never run two copies against one session.

## Moving an existing Asterisk lab to a Linux VPS

The public Compose file only starts the gateway and NATS. To move all three services, install Docker Engine with Compose v2 on the VPS and clone the repository. Transfer `.local/compose.yaml`, `.local/pbx/`, `.env` and `config/config.yaml` privately over SSH. Do not copy `sessions/` if you want a fresh login and empty personal directories. Clear any shared `outbound_routes` and remove custom dial plan exceptions you do not want. Keep the bot token separate in `.local/bot.env`.

Use a private VPN address reachable from the phone's router. Replace the old LAN address in the PBX port bindings, endpoint `media_address` settings and bot `SIP_HOST`. Keep SIP and RTP restricted to trusted VPN peers. Verify the PBX can read all mounted configuration files. Set `restart: unless-stopped` on each service. Stop the old gateway before switching over.

```sh
# From the project root on the VPS, with the private files in place:
sudo install -d -m 700 -o 1000 -g 1000 sessions
mkdir -p .local/pbx/managed
chmod 600 .env .local/bot.env
docker compose -f .local/compose.yaml config --quiet
docker compose -f .local/compose.yaml up -d --wait pbx nats
docker compose -f .local/compose.yaml build gateway
docker compose -f .local/compose.yaml run --rm --no-deps gateway check
docker compose -f .local/compose.yaml run --rm --no-deps gateway auth
docker compose -f .local/compose.yaml up -d gateway
curl -fsS http://127.0.0.1:18080/readyz
```

For personal sessions, run `auth -subscriber ACCOUNT` for each binding before starting the gateway. Register the phone on the VPN address, UDP 5060, with its own extension and password. Verify `docker compose -f .local/compose.yaml exec pbx asterisk -rx 'pjsip show contacts'` lists both endpoints. Test `600` before calling Telegram.

See [Docker admin bot](#5-docker-admin-bot) for the Ubuntu stack. A private lab Compose file must also define the adminbot service and shared volumes.

## Local echo test

Use a **second Telegram account** to call the gateway. No softphone is needed for this test. On the PBX, create a dedicated context for the gateway and add this extension to `extensions.conf`:

```ini
[local]
exten => 600,1,Answer()
 same => n,Playback(beep)
 same => n,Echo()
 same => n,Hangup()
```

Set the gateway's PJSIP endpoint to `context=local`, `direct_media=no`, allow `alaw,ulaw`, and configure password authentication and an AOR with `max_contacts=1`. Reload the PBX configuration and verify `dialplan show 600@local`. Map the second account to `600` in the gateway routes. Call the gateway, listen for the beep, then speak. Hearing your voice back tests both media directions. Hang up and call again to check that the slot is released.

**Private Docker Desktop lab:** if you already have a local `.local/compose.yaml` with `pbx`, `nats` and `gateway`, use that file instead of the default stack for every command. It is intentionally not distributed with the repository. The example below assumes a shared Docker network, an internal PBX at `pbx:5060` and gateway HTTP published only on `127.0.0.1:18080`.

```powershell
docker compose -f .local/compose.yaml up -d --wait pbx nats
docker compose -f .local/compose.yaml exec -T pbx asterisk -rx 'core waitfullybooted'
docker compose -f .local/compose.yaml exec -T pbx asterisk -rx 'dialplan show 600@local'
docker compose -f .local/compose.yaml build gateway
docker compose -f .local/compose.yaml run --rm --no-deps gateway check
# First login only; skip if already authorized.
docker compose -f .local/compose.yaml run --rm --no-deps gateway auth
docker compose -f .local/compose.yaml up -d gateway
curl.exe -fsS http://127.0.0.1:18080/readyz
docker compose -f .local/compose.yaml exec -T pbx asterisk -rx 'pjsip show contacts'
```

Do not run both stacks against the same session. A PBX with no published SIP/RTP ports is reachable only from its Docker network. A `tini` warning about PID 1 can occur when Compose adds `init: true` to an image that already starts `tini`; remove the extra Compose init setting.

## Dialing and caller identity

For SIP → Telegram, configure the PBX to send the dialed target in the SIP **To URI user**, not just the Request-URI. Restrict this route to authorized extensions.

For speed dial, add this map under the existing `telegram:` key in `config/config.yaml` and restart the gateway:

```yaml
  outbound_routes:
    "701": "123456789"
    "702": "@example_user"
    "703": "+12025550123"
```

When the map is present (even `{}`), unmapped 1-4 digit numbers are rejected instead of using `TG_FORWARD_USER_ID`. Longer IDs and direct usernames or phones still work, so restrict the PBX dial plan. For Asterisk, put this rule only in the authenticated desk phone's context, not the gateway's:

```ini
[atcom]
exten => _7XX,1,Goto(tg-out,${EXTEN},1)
exten => 8000,1,Goto(tg-out,8000,1)

[tg-out]
exten => _X.,1,Set(CALLERID(num)=${CHANNEL(endpoint)})
 same => n,Dial(PJSIP/${EXTEN}@tg2sip,65)
 same => n,Hangup()
```

Use numeric endpoint names and have the PBX set the SIP From user from the authenticated endpoint. Do not allow untrusted SIP traffic directly to the gateway. Per-account entries override shared YAML entries immediately and persist under `SESSION_DIR/speeddial`. Deleting an override restores the shared entry if present.

### Optional personal Telegram accounts

Under `telegram:` in `config/config.yaml`, map trusted SIP From users to unique session names, distinct from `session_name`:

```yaml
  subscriber_sessions:
    "102": desk102
```

Authorize each new session from a private terminal before restarting the gateway. For the local lab:

```sh
docker compose -f .local/compose.yaml run --rm --no-deps gateway auth -subscriber 102
docker compose -f .local/compose.yaml up -d --no-deps --force-recreate gateway
```

Use only a PBX that replaces the From user with the authenticated endpoint. Calls from 102, including `8000`, use `desk102`; unbound phones use the default session. The same inbound allowlist applies to all sessions, but personal calls always ring their owner. Default-session calls to a bound extension are rejected. All sessions must be authorized; losing a client stops the gateway rather than switching identities. The single-call limit remains shared.

### Per-account speed dial

Syntax: `tg2sip dial set ACCOUNT NUMBER TARGET`. For example, in the local Docker lab:

```sh
docker exec tg2sip-local-gateway-1 tg2sip dial set 101 701 123456789
```

| Argument | Example | Meaning |
| --- | --- | --- |
| `ACCOUNT` | `101` | The SIP account registered on the desk phone. This selects whose directory to edit. |
| `NUMBER` | `701` | The shortcut you dial on that phone. The example PBX routes `700`-`799` to the gateway. |
| `TARGET` | `123456789` | Replace this example with the recipient's known Telegram user ID, `@username` or `+phone`. |

`set` saves or replaces the entry without placing a call. Dial **701** from **101** to call the saved Telegram contact. Account **102** can assign **701** to a different person.

```sh
docker compose exec gateway tg2sip dial set 101 701 @example_user
docker compose exec gateway tg2sip dial list 101
docker compose exec gateway tg2sip dial delete 101 701
```

Dial `8000` to call the last Telegram user routed to this extension, including missed calls. The last routed caller's ID and available peer access hash are saved per extension next to the Telegram session and survive restarts. Keep these files private and remove them when switching accounts. No history means no call. Optional `sip.rtp_timeout_seconds` ends a bridged call after a gap in incoming audio packets (default `0`, disabled). Leave it disabled if your equipment suppresses silence or stops RTP on hold.

Reload the dial plan. Dial `701` to reach the first contact. For the reverse direction, route the allowed Telegram ID to `101` in `inbound_routes` and define `exten => 101,1,Dial(PJSIP/101,35)` in the gateway's PBX context.

| Dialed user | Telegram target |
| --- | --- |
| `+12025550123` | Phone number, 5-15 digits after `+` |
| `@example_user` | Username |
| `123456789` | Known numeric user ID, at least 5 digits |
| Other values | `TG_FORWARD_USER_ID`, or reject if unset |

A numeric ID alone may not provide the access hash needed to call a stranger. Try a username or phone number instead. The gateway checks existing contacts, tries a read-only phone lookup and, if needed, imports a temporary contact. It retains that contact through call setup and attempts cleanup after failure or hangup. An invalid peer triggers at most one retry. Existing contacts are not deleted based on their name. Telegram privacy settings still apply.

For Telegram → SIP, the INVITE includes `X-TG-ID` and, when available, `X-TG-FirstName`, `X-TG-LastName`, `X-TG-Username` (without `@`) and `X-TG-Phone` (without `+`). Treat these as personal data. Only trust headers received from your gateway. Set `behaviour.caller_id_in_tg_message: false` to disable the optional SIP caller notification sent to Telegram.

## Show Telegram caller names on a desk phone

In the gateway's Asterisk context, replace the simple `101` rule with this example. Only trust the headers on calls from the authenticated `tg2sip` endpoint. The phone shows the caller's name, then `@username` if the name is missing, otherwise `Telegram`. Returning a call via `8000` always reaches the most recent caller, not necessarily the selected call history entry.

```ini
[local]
exten => _1XX,1,GotoIf($["${CHANNEL(endpoint)}" != "tg2sip"]?prepare)
 same => n,Set(CALLERID(num)=8000)
 same => n,Set(CALLERID(name)=Telegram)
 same => n,Set(tg_name=${TRIM(${PJSIP_HEADER(read,X-TG-FirstName)} ${PJSIP_HEADER(read,X-TG-LastName)})})
 same => n,GotoIf(${LEN(${tg_name})}?named)
 same => n,Set(tg_nick=${PJSIP_HEADER(read,X-TG-Username)})
 same => n,GotoIf(${LEN(${tg_nick})}?nick:prepare)
 same => n(nick),Set(CALLERID(name)=@${tg_nick})
 same => n,Goto(prepare)
 same => n(named),Set(CALLERID(name)=${tg_name})
 same => n(prepare),Set(tries=0)
 same => n(check),GotoIf($["${PJSIP_DIAL_CONTACTS(${EXTEN})}" != ""]?ring)
 same => n,Wait(1)
 same => n,Set(tries=$[${tries}+1])
 same => n,GotoIf($[${tries}<10]?check)
 same => n,Hangup(20)
 same => n(ring),Dial(PJSIP/${EXTEN},30)
 same => n,Hangup()
```

## Control and events

The Fiber HTTP service listens on `127.0.0.1:8080` by default. Set a random `HTTP_TOKEN` to enable authenticated control. Without it, only the probes are usable. Use TLS through a trusted proxy if traffic leaves the host.

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/healthz` | Liveness |
| GET | `/readyz` | Telegram and SIP readiness |
| GET | `/v1/status` | Current state and active call ID; bearer token required |
| POST | `/v1/calls/{id}/hangup` | End exactly this call; bearer token required, empty body |

NATS carries **binary Protobuf**, never audio or video. See [control.proto](api/tg2sip/v1/control.proto). Subjects use `INSTANCE_ID` (default `gateway`):

- `tg2sip.v1.<instance>.commands.status` and `.commands.hangup`: request/reply with `CommandRequest` and `CommandResponse`. Set `request_id` and a future `deadline`; hangup also requires `call_id`.
- `tg2sip.v1.<instance>.events.call`: best-effort `CallEvent` notifications. Query status after reconnecting; events are not replayed.

The default Compose stack starts a local broker. A standalone process can omit `NATS_URL` to disable NATS. A configured broker must be reachable at startup. Use broker authentication, subject permissions and `NATS_CREDENTIALS` for shared deployments; the HTTP token does not protect NATS.

## Optional video

Set `VIDEO_SOURCE_URL` to an FFmpeg-readable source. Optional credentials go in `VIDEO_SOURCE_USER` and `VIDEO_SOURCE_PASS`. Use `VIDEO_INPUT_ARGS` for input options such as `-f mjpeg`. Configure even dimensions and FPS under `video` in YAML (default 640×480 at 15 fps).

Alternatively, `VIDEO_SOURCE_CMD` runs a **trusted administrator shell command** that must write raw YUV420p frames to stdout. Never populate it from caller input. Do not set both sources. Leave both empty for audio-only calls. Restrict inbound routes before enabling a camera.

## Development

Use Go 1.27.5 or newer. The default build supports tests and `auth`; **`serve` and `check` require the native build**. Install the NTgCalls 3.0.7 shared library for your architecture, make it available to the linker and runtime, and use a cgo-compatible compiler. The [Dockerfile](Dockerfile) downloads and verifies Linux amd64/arm64 artifacts. For VS Code, open [native.code-workspace](native.code-workspace) with GCC on `PATH`.

```sh
make test       # race detector; install nats-server for the broker integration test
make vet
make security   # gosec and govulncheck, default and native build tags
make native     # bin/tg2sip
make proto      # regenerate Go bindings; requires protoc
```

See [.env.example](.env.example) and [config.example.yaml](config.example.yaml) for configuration, and [LICENSE](LICENSE) and [NOTICE](NOTICE) for source and third-party licensing. Based on [foobar26/tg2sip](https://github.com/foobar26/tg2sip).
