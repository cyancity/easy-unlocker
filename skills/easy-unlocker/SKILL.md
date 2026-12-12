---
name: easy-unlocker
description: Request a credential (API key, private key, token) via the easyGet CLI — the user's phone approves with biometrics and the value goes only to a child process or a local file, never into the conversation. Use when you need an API key / OPENAI_API_KEY / credential / private key, hit a 401, see easyGet env / easyGet --exec, or the user says not to paste secrets into the chat.
user-invocable: false
---

# easy-unlocker (easyGet)

When the agent needs a credential, call `easyGet`. The phone approves. Plaintext never enters the conversation, logs, or memory.

**`easyGet --help` is the authoritative command reference.** This skill only covers how to choose and what not to do. Install and pairing: [`docs/AGENTS-SETUP.md`](https://github.com/cyancity/easy-unlocker/blob/main/docs/AGENTS-SETUP.md).

## Quick start

```bash
# preferred: the child receives the value; its temporary carrier is removed on exit
easyGet env OPENAI_API_KEY --exec 'python run.py' --for 'batch scoring job'

# multi-secret project: declare vars in .easyget and run with a single batch approval
easyGet run --for 'run test suite' -- pytest

# only when a file must stay on this machine (whole file)
easyGet env my-service-token --write-to /tmp/app.env --for 'service token for local dev'

# update a single KEY in an existing .env file atomically (preserves other lines; file delivery)
easyGet env webhook-secret --write-to /path/to/app/.env --write-env-key WEBHOOK_SECRET --for 'update webhook key'

# local memory lease management (when configured or requested via --lease)
easyGet lease ls
easyGet lease revoke --all

# push-join a new machine from the phone's join link (no copying 8-char codes)
easyGet join https://broker.example.com/j/<join_id>

# store one token already visible in an agent-owned Ego Lite page (metadata-only output)
easyGet capture OPENAI_API_KEY --origin https://platform.openai.com --selector '#api-key' \
  --space-id <ego-task-space-id> --for 'store openai token'
```

`--write-to` and `--exec` are mutually exclusive — exactly one is required. On success `easyGet` prints only `已完成` (with `--exec` you see the child's own output).

If `easyGet` is not on PATH, install the prebuilt binary:

```bash
os=$(uname -s | tr 'A-Z' 'a-z'); arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
curl -L -o /tmp/easyGet "https://github.com/cyancity/easy-unlocker/releases/latest/download/easyGet-${os}-${arch}"
install -m 755 /tmp/easyGet ~/.local/bin/easyGet && easyGet --help
```

On Windows use PowerShell, then open a new terminal so it sees the updated PATH:

```powershell
$installer = Join-Path $env:TEMP 'easy-unlocker-install.ps1'
Invoke-WebRequest 'https://raw.githubusercontent.com/cyancity/easy-unlocker/main/scripts/install.ps1' -OutFile $installer
powershell.exe -NoProfile -ExecutionPolicy Bypass -File $installer
& (Join-Path $env:LOCALAPPDATA 'Programs\easy-unlocker\easyGet.exe') --version
```

Windows binaries from `v2026.09.16` and earlier do not support native config or `--exec`; update first. Use `Get-Command easyGet -All` to find an older copy that still takes precedence. Do not relax the config ACL to work around an old binary.

## Choosing the release mode

| Situation | Use |
|---|---|
| Program needs several secrets for a project | declare `.easyget` (`ENV_VAR = vault-item [field=password|note]`) and use `easyGet run --for '...' -- <cmd>` (one batch approval) |
| Program reads the secret from env | `--exec`; rename with `--env-name NAME` |
| Program insists on a file path (oci `key_file`, `ssh -i`) | `--exec`, use `$EASYGET_SECRET_FD` inside the command |
| A file must stay on disk (whole-file overwrite) | `--write-to`, and accept that it persists |
| Update one key inside an existing `.env` file | `--write-to <path> --write-env-key <KEY>` (atomic temp+rename, private permissions, preserves other lines, file delivery — always requires phone approval, no `--lease`) |
| Private keys (PEM, key text) | prefer `--exec`; `--write-to` only if the user accepts disk |
| The value lives in the item's **note** field, not its password | add `--field note` |

Each item has two fields: **password** (short values — tokens, passwords) and **note** (long text — SSH private keys, whole `.env` files). Without `--field`, the approver picks: password if non-empty, otherwise note. When the value is in the note but the item also has a password, name it explicitly with `--field note` so the approver does not have to switch it by hand every time.

`--field` accepts `password` or `note`. It is only a suggestion — the approval screen still lets the user switch fields, and shows which field is being released.

`--exec` exposes to the child:

| Variable | Content |
|---|---|
| `EASYGET_SECRET` | the value itself (`--env-name` renames it) |
| `EASYGET_SECRET_FD` | Unix: `/dev/fd/3`, unlinked immediately. Windows: a private temporary file path, removed when the child exits |
| `EASYGET_ITEM` | the item name you asked for |

`--exec` propagates the child's exit code.

Windows `--exec` uses `cmd.exe` syntax (`%NAME%`), even when the outer terminal is PowerShell. For PowerShell code use `--exec 'powershell.exe -NoProfile -File job.ps1'`, then read `$env:EASYGET_SECRET` or `$env:EASYGET_SECRET_FD` inside that script. Pass native Windows paths directly to `--write-to`; WSL path conversion is unnecessary with an updated native binary. Windows keeps the temporary carrier on disk until the child exits; abnormal termination may leave it behind.

The phone's approval screen states the consequence up front ("will write to `<path>`" vs "never touches disk") — the user sees it before approving.


## Browser capture (web credential intake)

Use `easyGet capture` when a website shows a newly created token/key in the current browser page. The calling agent must first do the site-specific navigation in an agent-owned Ego Lite task space; then run the capture primitive with the exact page origin and one unique visible CSS selector:

```bash
easyGet capture <item> --origin <scheme://host[:port]> --selector <css> --space-id <id> --for '<reason>'
```

Rules:

- Never use page evaluate/copy/paste/temporary files to move the value yourself. `capture` sends it through the local one-shot bridge directly into the end-to-end encrypted `put` flow.
- The browser page must already be at the exact origin; `capture` does not log in, navigate, click download buttons, or submit forms. Site-specific clicks stay in the calling agent's skill. The current slice supports selector capture only; downloaded files are not supported yet.
- stdout is metadata only (status/item/byte count/field/action/vault revision). `overwrite` still requires phone biometric approval.
- Use `--filename` / `--content-type` for file-shaped text credentials, `--field note` for long JSON/PEM text, and `--category` / `--aliases` when needed.

## Workflow

1. This is the only way to fetch a credential: no password-manager CLI, no asking the user to paste, no plaintext in chat.
2. `command -v easyGet`; missing, or `easyGet ping` fails → stop and read `docs/AGENTS-SETUP.md` (build, write `~/.config/easy-unlocker/config` mode 0600). Never print the pairing token into the conversation.
3. Pick a release mode (table above) and run it. Longer waits: `--ttl` up to 3600.
4. Wait for the phone: biometric → if the name doesn't match, the user picks the item by hand → approve.
5. Denied / expired / failed = non-zero exit. Do not proceed as if you hold the credential. `easyGet` sends an idempotent `request_key` and automatically reconnects within the broker's 15s grace window if a proxy drops the long-poll connection (without creating duplicate phone prompts); pass `--no-proxy` (or `EASYGET_NO_PROXY=1`) if a proxy aggressively cuts idle tunnels.

Don't know the item name? `easyGet list` prints the names cached on this machine — free, offline. The cache is a signpost, not a ledger: a missing name does NOT mean the item doesn't exist — if the user names it, request it anyway. `easyGet list --refresh` pulls a fresh list and costs the user one phone approval; don't refresh before every fetch.

## Degradation (easyGet unusable)

`command -v easyGet` fails, `easyGet ping` fails, or the request is denied / times out:

- Do NOT fall back to a password-manager CLI, and don't retry in a loop.
- Tell the user which item, why, and the target path — let the USER handle it on their own terminal.
- Never accept, echo, or store plaintext the user pastes into the chat.

## Anti-patterns

WRONG: `easyGet env KEY --write-to /tmp/x.env` then `cat`/`echo` it to inspect the value.
RIGHT: let the child command read the file, or use `--exec` so no file exists; success = exit code + `已完成`.

WRONG: `--write-to` for a private key (e.g. `~/.oci/oci_api_key.pem`).
RIGHT: `--exec 'sh -c "…uses $EASYGET_SECRET_FD…"'` — the key never hits the filesystem.

WRONG: after an easyGet failure, asking the user to paste the key or switching to another secrets tool.
RIGHT: use the degradation path above.

## Checklist

- [ ] No pairing token / recovery code / plaintext secret in chat or logs
- [ ] `--for` present, and exactly one of `--write-to` / `--exec`
- [ ] `--exec` preferred for private keys

## See also

- `easyGet --help` — authoritative reference (modes, env vars, flags, examples, exit codes)
- [`docs/AGENTS-SETUP.md`](https://github.com/cyancity/easy-unlocker/blob/main/docs/AGENTS-SETUP.md) — install, config, phone app
- [`README.md`](https://github.com/cyancity/easy-unlocker) — what the product is
