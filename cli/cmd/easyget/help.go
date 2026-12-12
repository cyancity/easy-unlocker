package main

import (
	"fmt"
	"os"
)

// printHelp 是给 agent 和终端用户看的英文说明；CLI 的运行时状态消息仍是中文。
func printHelp() {
	fmt.Fprint(os.Stdout, `easyGet — fetch a credential from your phone, without reading it into the conversation.

HOW IT WORKS
  1. You ask for one item by name.
  2. Your phone shows who / what / why / how long, behind a fingerprint.
  3. On approval, the value is sealed to a one-time public key made by this
     process. The broker only forwards ciphertext. Nothing is printed to stdout.

USAGE
  easyGet run --for "<reason>" [--lease 30d] -- <cmd> [args...]
                                                            batch fetch via .easyget & run directly
  easyGet env <item> --write-to <path> [--write-env-key <KEY>] --for "<reason>"
                                                            release to a FILE (or update one .env KEY)
  easyGet env <item> --exec "<command>" [--mount-as <name>] [--lease 30d] --for "<reason>"
                                                            release to a PROCESS
  easyGet fill <item> --origin <url> --selector <css> --for "<reason>"
                                                            fill a trusted browser form directly
  easyGet mcp                                               run the metadata-safe MCP stdio server
  easyGet capture <item> --origin <url> --selector <css> --for "<reason>"
                                                            capture a visible browser credential into the vault
  easyGet put <item> (--from-file <path> | --stdin | --from-env <ENV>) --for "<reason>"
                                                            store one credential in the vault
  easyGet join <join-link> [--name <label>]                 request push-approved pairing
  easyGet lease ls | revoke <id> | revoke --all             inspect or revoke local revocable leases
  easyGet agent                                             run the legacy local AF_UNIX lease agent
  easyGet pair --code <code> --broker <url>                 pair this machine with a
                                                            one-time code from the app
  easyGet ssh <ca-item> --for "<reason>"                    short-lived SSH certificate
  easyGet import-env <.env> [--dry-run] [--on-conflict skip|overwrite|fail]
                                                            owner-only: merge a .env into the vault
                                                            (needs an approver token and the unlock
                                                            password; the .env is read, never changed)
  easyGet list [--refresh]                                  item names cached on this machine
                                                            (--refresh asks the phone: one approval)
  easyGet ping                                              check broker reachability
                                                            (also reports a newer release)
  easyGet version (or --version)                            print this binary's version
  easyGet --help                                            this text

ITEM NAMES
  Usually you already know the name because the user told you. When you do not,
  "easyGet list" prints the names this machine learned last time: no approval, no
  network, one item per line, aliases in parentheses.

  The cache is a SIGNPOST, NOT A LEDGER. The phone's vault is the only authority and
  may have gained, lost or renamed items since. So a name MISSING from the list does
  NOT mean the item does not exist — if the user names it, ask for it anyway, do not
  answer "there is no such item".

  For a fresh list run "easyGet list --refresh". That is a real request: it wakes the
  phone and costs the user one approval, so use it sparingly, not before every fetch.

  "#items" is reserved for this handshake and cannot be used as an item name.

MANIFEST (.easyget)
  "easyGet run -- <cmd> [args...]" searches upward for the first .easyget file:
    OPENAI_API_KEY
    CLOUDFLARE_API_TOKEN = cf-token
    DEPLOY_KEY = deploy-ssh  field=note
    GOOGLE_SERVICES_FILE = android-google-services field=note mount=google-services.json
  mount=<filename> writes that value inside a private 0700 temporary directory and puts
  the file path in the variable instead of the raw value; the directory is zeroed and
  removed when the child exits. Up to 16 items per command. Use --only A,B to filter or
  --items A=item,B to bypass .easyget.
  Use --lease 15m|2h|8h|7d|30d (or config key "lease = 30d") to keep approved ephemeral values
  as revocable 2-of-2 encrypted leases (revocable anytime from phone/desktop; fail-closed offline);
  --lease-scope here binds the lease to the manifest directory.

PUT (store a credential)
  easyGet put reads the value only in memory from exactly one source:
    --from-file <path>   a regular file (not a symlink/FIFO/directory)
    --stdin              standard input (interactive TTY is rejected)
    --from-env <ENV>     an environment variable
  There is intentionally no --value flag: never place a credential in argv.
  For high-assurance first use, compare the intake fingerprint shown on the
  approval device and pass --expect-intake-fingerprint "000 000"; a mismatch
  is rejected before the key is pinned or any ciphertext is submitted.

  The value is sealed on this machine to the vault write-intake public key. The
  broker forwards only ciphertext. The approval side returns a metadata-only
  receipt, so success prints no secret. The intake-key fingerprint is printed
  on stderr; verify it on the approval device in high-assurance use.

  New items are written without an extra approval when an online approval device
  supports put. Overwriting an existing item must be confirmed on the phone with
  biometrics. --on-conflict is fail by default; use skip or overwrite explicitly.

  File-like credentials such as google-services.json usually belong in note.
  The default --field auto routes multi-line values, valid JSON objects/arrays
  and values over 256 bytes to note, and short single-line values to password.
  For --from-file the basename is kept as metadata; override with --filename
  and --content-type when needed. Values must be UTF-8 text.

  --delete-source   only valid with --from-file; after a confirmed added/updated
                    receipt, keep the original handle open, verify file identity and
                    unchanged bytes, refuse hard-linked sources, then zero-overwrite,
                    fsync and unlink. A source changed while waiting is left untouched.
                    This is best-effort on CoW/SSD filesystems, not cryptographic erasure.
                    It never runs for a skipped write. Cleanup failure exits 2.
  easyGet put never creates a lease. Later reads use the normal approval path,
  where any lease requires the usual phone fingerprint approval.

PUT FLAGS
  --field <auto|password|note>
                       destination field; default auto routes structured/long values to note
  --category <login|totp|api|token|db|key>
                       vault category (default inferred from the item name)
  --aliases <a,b>      up to 8 aliases; omission preserves existing aliases on update
  --on-conflict <fail|skip|overwrite>
                       default fail; overwrite is the only mode that can modify
                       an existing item and requires phone biometric approval
  --expect-intake-fingerprint "000 000"
                       verify the intake key fingerprint before first pinning/use

CAPTURE (browser credential intake)
  easyGet capture is the reverse of fill: after the calling agent has already
  navigated an agent-owned Ego Lite page to the credential screen, capture reads
  exactly one visible selector value/text and submits it through the encrypted
  put flow. The plaintext never enters argv, stdout, stderr, logs, or the model
  context. The command only implements the secure primitive; site-specific
  clicks and navigation remain in the agent-side skill.

RELEASE MODES (choose exactly one)
  --write-to <path>   Writes the value to <path> (0600 on Unix; private ACL on
                      Windows), reports a disk-write audit event, and prints "已完成".
                      Add --write-env-key <KEY> to atomically update only KEY in
                      an existing .env file while preserving all other lines.
                      The file STAYS on this machine. Parent directory must exist.
                      Always requests phone approval (never uses local leases).
                      Use it only when something really needs a file on disk.

  --exec "<command>"  Runs <command> with the value in environment variables and
                      a temporary carrier, removed when the child exits. Unix
                      unlinks the carrier immediately; Windows keeps a private
                      file in the OS-controlled per-user temp root until exit.
                      TMPDIR/TMP/TEMP cannot redirect credential files. The
                      child's exit code is preserved (signals as 128+signal).
                      PREFER THIS for API keys and private keys. Add --mount-as
                      <filename> when a tool needs a real basename such as
                      google-services.json: the env var then carries the mounted
                      file path, not the raw value, and the private directory is
                      removed when the child exits.
                      Unix commands use sh syntax. Windows commands use cmd.exe
                      syntax (%NAME%); run a .ps1 with powershell.exe -File.

ENVIRONMENT GIVEN TO --exec
  EASYGET_SECRET       the value itself (rename with --env-name MY_VAR); with
                       --mount-as this variable is the mounted file path instead
  EASYGET_ITEM         the item name you asked for
  EASYGET_SECRET_FD    a readable stream holding the same bytes, for tools that
                       insist on a file path (oci key_file, ssh -i, ...); with
                       --mount-as this is the same mounted file
                       unix: /dev/fd/3 — an anonymous fd, unlinked immediately.
                       Windows: a private temp file in the OS-controlled per-user
                       temp root, deleted when the child exits.

FLAGS
  --for "<reason>"     required; shown on the phone so the user knows why
  --ttl <seconds>      how long the request stays approvable (default 300, max 3600)
  --write-to <path>    release to this file
  --write-env-key <KEY>
                       update only KEY inside the --write-to .env file (preserves other lines)
  --exec "<command>"   release to this command instead of a file
  --env-name <NAME>    env var name for the value in --exec (default EASYGET_SECRET)
  --mount-as <name>    mount value as <name> in the OS-controlled private temp
                       root (never redirected by TMPDIR/TMP/TEMP); the env var
                       receives that file path and the dir is removed on exit
  --lease <duration>   ephemeral-only lease duration (e.g. 15m, 2h, 8h, 7d, 30d, or 0)
  --field <password|note>
                        which field of the item to release. "password" is the short
                        value (token, password); "note" is the long text (SSH private
                        key, whole .env file). Use it when the value lives in the note
                        but the item also has a password. Omit it and the approver
                        decides: password if non-empty, otherwise note.
                        It is only a suggestion — the approval screen still lets the
                        user switch fields, and the chosen field is shown there.
  --requester <label>  who is asking (default user@host)
  --broker <url>       override the configured broker (https; plain http only for
                       127.0.0.1/localhost)
  --config <path>      override the config file location

EXAMPLES
  # API key for a one-off script: nothing left on disk
  easyGet env MY_API_KEY --exec 'python run.py' --for 'score the batch'

  # same, under the name the program expects
  easyGet env openai --env-name OPENAI_API_KEY --exec 'node job.js' --for 'nightly job'

  # a JSON key that a tool needs as a real file path
  easyGet env android-google-services --field note --env-name GOOGLE_SERVICES_FILE \
    --mount-as google-services.json --exec './gradlew assembleDebug' --for 'build android app'

  # the value lives in the item's note field
  easyGet env my-service-token --field note --write-to ~/.config/myapp/.env \
    --for 'service token for local dev'

  # store a downloaded JSON credential, then remove the local source
  easyGet put android-google-services --from-file ~/Downloads/google-services.json \
    --field note --category key --delete-source --for 'store firebase config'

  # store a token supplied through stdin without putting it in argv
  your-secret-command | easyGet put OPENAI_API_KEY --stdin --category api \
    --for 'store openai token'

MCP (Model Context Protocol)
  easyGet mcp speaks newline-delimited JSON-RPC 2.0 on stdio. stdout carries MCP
  messages only; diagnostics go to stderr. Tools: credentials_list (item names,
  aliases, cache freshness, active lease metadata), credentials_request
  (opaque single-use handles; lease-first, phone approval for the rest),
  credentials_exec (argv-only execution, no shell, minimal child env, output
  secret-redacted; approving exec with a credential approves that command's
  access to it — the refusal list and redaction only reduce accidental
  leakage, there is no sandbox),
  credentials_write_file (delivery=file, one phone approval, disk-write audit),
  credentials_put (file/env sources only, never a value argument), and
  credentials_fill (loopback-bridge fill into an agent-opened page). No tool
  returns a plaintext secret.

PAIRING
  New machines no longer need the global pairing token copied over.
  1. Phone app: Settings -> Devices -> Add device. It shows a one-time code
     valid for 10 minutes.
  2. Run:  easyGet pair --broker <url> --code <code>   ...and this machine gets its
     own device token (valid 180 days, renewable from the app) written to the
     config file.
  Devices can be listed and revoked from the phone app at any time. Deleting the
  config file logs this machine out.

EXIT CODES
  0     approved and released (with --exec: the child exited 0)
  N     with --exec: the child's exit code
  1     anything else — denied, expired, broker unreachable, missing item,
        or "easyGet list" with nothing cached yet
  2     put succeeded, but --delete-source cleanup failed and the source remains

NEVER
  Do not print, log, echo or cat a released or submitted value, and do not paste it into a
  chat. Read the exit status instead. Success output contains metadata only, never the value.

SSH CERTIFICATES
  easyGet ssh <ca-item> --for "<reason>"

  <ca-item> names the vault item holding your SSH CA private key (an OpenSSH
  ed25519 private key, usually in the item's note field). The phone signs a
  short-lived user certificate for an ephemeral identity — the CA key itself is
  never released.

  On approval two files land in ~/.ssh:
    easy-unlocker-<item>            ephemeral private key (mode 0600)
    easy-unlocker-<item>-cert.pub   the certificate (public)
  Then: ssh -i ~/.ssh/easy-unlocker-<item> <ssh-user>@<host>

  The target host needs your CA in TrustedUserCAKeys. The certificate is only
  checked at login: sessions already running keep working after it expires.

  --ssh-user <name>   principal to sign (default: local username)
  --cert-ttl <sec>    certificate lifetime (default 300, max 86400); this is the
                      login window — existing sessions are NOT cut when it ends
  --identity <path>   reuse an existing private key instead of generating one
  --cert-to <path>    where to write the certificate
  --identity-to <p>   where to write the generated identity
`)
}
